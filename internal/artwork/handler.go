// SPDX-License-Identifier: AGPL-3.0-or-later

package artwork

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"time"

	"overscan.gureet.ca/internal/adapters/folder"
	"overscan.gureet.ca/internal/adapters/plex"
	"overscan.gureet.ca/internal/routes"
	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
)

// ServeFile answers with a picture that a Cache keeps in a file, whose path
// changes with the picture, so it may be kept for good.
func ServeFile(w http.ResponseWriter, r *http.Request, file, contentType string) {
	serveFile(w, r, file, contentType, "public")
}

// serveFile is ServeFile; shared is "public" for a picture that any cache on
// the way may keep, or "private" for one that needs a session.
func serveFile(w http.ResponseWriter, r *http.Request, file, contentType, shared string) {
	f, err := os.Open(file)
	if err != nil {
		none(w, http.StatusServiceUnavailable)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		none(w, http.StatusServiceUnavailable)
		return
	}
	h := w.Header()
	h.Set("Content-Type", contentType)
	h.Set("Cache-Control", shared+", max-age=31536000, immutable")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	http.ServeContent(w, r, "", info.ModTime(), f)
}

// Handler serves GET /artwork/logo/{entry}/{key}: the logo of a lineup
// entry that devices see, while key is still its logo's (LogoPath); and
// /artwork/poster/{title}/{key}, /artwork/thumb/{title}/{key} (a poster,
// small), /artwork/backdrop/{title}/{key} and /artwork/still/{episode}/{key},
// the pictures of films, series and episodes that devices see (TitlePath),
// and /artwork/poster-large/ and /artwork/backdrop-large/, larger ones for
// players.
// Pictures are no secret, and boxes and Stalker clients load them as plain
// images, so this needs no session. A picture that cannot be had is
// answered with a status that says whether to ask again (answer).
func Handler(st *store.Store, c *Cache, log *slog.Logger) http.Handler {
	mux := routes.NewMux()
	serve := server(st, c, log, "public")
	mux.HandleFunc("GET /artwork/logo/{id}/{key}", func(w http.ResponseWriter, r *http.Request) {
		serve(w, r, LogoKind, func(id int64) ([]string, store.ArtSource, error) {
			logo, src, err := st.EntryLogo(r.Context(), id)
			return []string{logo}, store.ArtSource{UserAgent: src.UserAgent, PublicOnly: src.PublicOnly}, err
		})
	})
	titleArt := func(r *http.Request, backdrop bool) func(id int64) ([]string, store.ArtSource, error) {
		return func(id int64) ([]string, store.ArtSource, error) {
			posters, backdrops, src, err := st.TitleArt(r.Context(), id)
			if backdrop {
				return backdrops, src, err
			}
			return posters, src, err
		}
	}
	for _, kind := range []Kind{PosterKind, ThumbKind, LargePosterKind, BackdropKind, LargeBackdropKind} {
		backdrop := kind == BackdropKind || kind == LargeBackdropKind
		mux.HandleFunc("GET /artwork/"+kind.Name+"/{id}/{key}", func(w http.ResponseWriter, r *http.Request) {
			serve(w, r, kind, titleArt(r, backdrop))
		})
	}
	mux.HandleFunc("GET /artwork/still/{id}/{key}", func(w http.ResponseWriter, r *http.Request) {
		serve(w, r, StillKind, func(id int64) ([]string, store.ArtSource, error) {
			picture, src, err := st.EpisodeArt(r.Context(), id)
			return []string{picture}, src, err
		})
	})
	mux.HandleFunc("/artwork/", http.NotFound)
	return mux
}

// ChannelLogos serves the logo of a lineup entry at a path that ends in
// {id}/{key}, whether or not devices see the entry: for the admin's pages,
// which ask for a session first (D188).
func ChannelLogos(st *store.Store, c *Cache, log *slog.Logger) http.HandlerFunc {
	serve := server(st, c, log, "private")
	return func(w http.ResponseWriter, r *http.Request) {
		serve(w, r, LogoKind, func(id int64) ([]string, store.ArtSource, error) {
			logo, src, err := st.AnyEntryLogo(r.Context(), id)
			return []string{logo}, store.ArtSource{UserAgent: src.UserAgent, PublicOnly: src.PublicOnly}, err
		})
	}
}

// TitlePosters serves the poster of a film or a series at a path that ends
// in {id}/{key}, whether or not devices see the title: for the admin's
// pages, as ChannelLogos does (D192).
func TitlePosters(st *store.Store, c *Cache, log *slog.Logger) http.HandlerFunc {
	serve := server(st, c, log, "private")
	return func(w http.ResponseWriter, r *http.Request) {
		serve(w, r, PosterKind, func(id int64) ([]string, store.ArtSource, error) {
			posters, _, src, err := st.AdminTitleArt(r.Context(), id)
			return posters, src, err
		})
	}
}

// server returns what answers a request for a picture of a kind: lookup
// gives the addresses that the request's id has now, one of which its key
// names. shared is as in serveFile.
func server(st *store.Store, c *Cache, log *slog.Logger, shared string) func(w http.ResponseWriter, r *http.Request, kind Kind, lookup func(id int64) ([]string, store.ArtSource, error)) {
	return func(w http.ResponseWriter, r *http.Request, kind Kind, lookup func(id int64) ([]string, store.ArtSource, error)) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			http.NotFound(w, r)
			return
		}
		addresses, src, err := lookup(id)
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			log.Error("cannot look up a picture", "kind", kind.Name, "id", id, "error", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		address := ""
		for _, a := range addresses {
			if a != "" && Key(a) == r.PathValue("key") {
				address = a
				break
			}
		}
		if address == "" {
			http.NotFound(w, r)
			return
		}
		var file, contentType string
		switch {
		case plex.IsPicture(address):
			if src.Type != source.TypePlex {
				err = ErrUnusable
				break
			}
			// A Plex server's picture needs the token, which only the
			// source's sealed settings hold: the address kept has none
			// (D72).
			file, contentType, err = c.GetWith(r.Context(), kind, address, func() ([]byte, error) {
				settings, err := st.SourceSettings(context.Background(), src.ID)
				if err != nil {
					return nil, err
				}
				fetch := plex.New(settings, nil, "").PictureFor(address)
				if fetch == "" {
					return nil, ErrUnusable
				}
				return c.get(fetch, src.UserAgent, src.PublicOnly)
			})
		case !folder.IsPicture(address):
			file, contentType, err = c.GetWith(r.Context(), kind, address, func() ([]byte, error) {
				return c.get(address, src.UserAgent, src.PublicOnly)
			})
		case src.Type == source.TypeFolder:
			// A picture in a folder of films is read from the folder, which
			// it cannot leave (D67).
			file, contentType, err = c.GetWith(r.Context(), kind, address, func() ([]byte, error) {
				settings, err := st.SourceSettings(context.Background(), src.ID)
				if err != nil {
					return nil, err
				}
				return folder.ReadPicture(settings.URL, address)
			})
		default:
			err = ErrUnusable
		}
		if err != nil {
			if (kind == PosterKind || kind == ThumbKind || kind == LargePosterKind) && Settled(err) && ProviderPictures(src.Type) {
				// A provider's poster that does not load gives way to
				// another (D143, D179).
				if err := st.PictureFailed(context.WithoutCancel(r.Context()), src.ID, address, time.Now()); err != nil {
					log.Error("cannot record a picture that does not load", "kind", kind.Name, "id", id, "error", err)
				}
			}
			none(w, answer(err))
			return
		}
		serveFile(w, r, file, contentType, shared)
	}
}

// none answers a request for a picture that cannot be had.
func none(w http.ResponseWriter, status int) {
	text := "no picture"
	if status == http.StatusServiceUnavailable {
		w.Header().Set("Retry-After", strconv.Itoa(int(retrySoon/time.Second)))
		text = "no picture yet"
	}
	http.Error(w, text, status)
}

// ProviderPictures reports whether the posters that a source of a type gives
// give way to others when they do not load: those of an Xtream server or a
// Stalker portal (D143).
func ProviderPictures(sourceType string) bool {
	return sourceType == source.TypeXtream || sourceType == source.TypeStalker
}
