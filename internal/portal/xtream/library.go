// SPDX-License-Identifier: AGPL-3.0-or-later

package xtream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"

	"overscan.gureet.ca/internal/artwork"
	"overscan.gureet.ca/internal/library"
	"overscan.gureet.ca/internal/portal/output"
	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
)

// Films and series: the library's lists, read when a player first asks for
// them as when a box does (D63), and a title's details when a player opens
// it. A Stalker portal gives its lists 14 titles at a time, so a player gets
// of it the categories that the administrator picked for players, which are
// read in the background, and what was read of them so far (D204). No call
// of a player's reads a page: one for every film would read them all at
// once, which looks like a crawl to a provider.

// defaultContainer is the extension of a file whose source gives none.
const defaultContainer = "mp4"

// shelves are the categories of films or of series that an account's
// players see: their IDs by name, and those of portals, each of which is a
// category of its own (D77), by their shelves.
type shelves struct {
	list   []category
	byName map[string]string
	portal map[int64]string
}

// of returns the IDs of a title's categories, none if it has none: one, or
// those of a portal's that list it. ok is false for a portal's title in no
// category that the players get.
func (s shelves) of(t store.TitleListing) (ids []string, ok bool) {
	if t.Portal {
		for _, c := range t.PortalCategories {
			if id, ok := s.portal[c]; ok {
				ids = append(ids, id)
			}
		}
		return ids, len(ids) > 0
	}
	if id := s.byName[t.Shelf]; id != "" {
		ids = append(ids, id)
	}
	return ids, true
}

// ready reads the library's state for a kind, starting the reads that are
// due and waiting a while for those of the account's sources, and the
// shelves that the account's players see. It returns false if there is
// nothing to list.
func (o *Output) ready(ctx context.Context, acct store.Account, kind string) (shelves, bool, error) {
	return o.shelves(ctx, acct, kind, func() (library.State, error) {
		return o.library.WantNew(ctx, kind, o.waits.list, func(src store.Source) bool { return acct.Sources.Uses(src.ID) })
	})
}

// shelves returns the shelves of a kind that the account's players see, once
// want finds something to browse.
func (o *Output) shelves(ctx context.Context, acct store.Account, kind string, want func() (library.State, error)) (shelves, bool, error) {
	out := shelves{list: []category{}, byName: map[string]string{}, portal: map[int64]string{}}
	if o.library == nil {
		return out, false, nil
	}
	state, err := want()
	if err != nil || !state.Ready() {
		return out, false, err
	}
	all, err := o.store.PlayerShelves(ctx, kind, acct.Sources)
	if err != nil {
		return out, false, err
	}
	for _, s := range all {
		if s.Locked && acct.PINHash != "" {
			continue // its titles are left out with the other locked ones
		}
		id := strconv.FormatInt(s.ID, 10)
		if s.Portal {
			out.portal[s.ID] = id
		} else {
			out.byName[s.Name] = id
		}
		out.list = append(out.list, category{ID: id, Name: s.Name})
	}
	return out, true, nil
}

// categories answers get_vod_categories and get_series_categories: the
// shelves of films or of series, as the box's Movies and Series show them.
func (o *Output) categories(w http.ResponseWriter, r *http.Request, acct store.Account, kind string) {
	s, _, err := o.ready(r.Context(), acct, kind)
	if err != nil {
		o.libraryFailed(w, r, "look at the library", err)
		return
	}
	writeJSON(w, s.list)
}

// libraryFailed answers a call whose read of the library failed. A player
// that went away needs no answer.
func (o *Output) libraryFailed(w http.ResponseWriter, r *http.Request, what string, err error) {
	if r.Context().Err() != nil {
		return
	}
	o.failed(w, what, err)
}

// details is what a title's details say, before what its list says, and the
// poster that the title is shown with everywhere (D179).
type details struct {
	plot, genre, cast, director, released, country, age string
	poster, backdrop                                    string // their own addresses, not Overscan's
	year, rating, runtime, duration                     int    // rating out of 100, runtime in minutes, duration in seconds
}

func detailsOf(t store.TitleRow, summary store.TitleSummary, d *store.TitleDetails) details {
	if d == nil {
		d = &store.TitleDetails{}
	}
	out := details{plot: first(d.Plot, summary.Plot), genre: first(d.Genre, summary.Genre),
		cast: first(d.Cast, summary.Cast), director: first(d.Director, summary.Director), released: d.Released,
		country: d.Country, age: d.AgeRating, poster: t.Poster,
		backdrop: first(d.Backdrop, summary.Backdrop), year: t.Year, rating: t.Rating, duration: d.Duration}
	if d.Year > 0 {
		out.year = d.Year
	}
	if d.Rating > 0 {
		out.rating = d.Rating
	}
	out.runtime = first(d.Runtime, summary.Runtime)
	if d.Duration > 0 {
		out.runtime = (d.Duration + 30) / 60
	}
	return out
}

// first returns the first of its arguments that is not the zero value.
func first[T comparable](v ...T) T {
	var zero T
	for _, x := range v {
		if x != zero {
			return x
		}
	}
	return zero
}

// rating10 is a rating out of 100 as one out of 10, such as "7.4", or ""
// for none; rating5 the same out of 5, as a number.
func rating10(r int) string {
	if r <= 0 {
		return ""
	}
	return strconv.Itoa(r/10) + "." + strconv.Itoa(r%10)
}

func rating5(r int) float64 { return float64(r/2) / 10 }

// year is a year as a string, "" if not known.
func year(n int) string {
	if n <= 0 {
		return ""
	}
	return strconv.Itoa(n)
}

// unix is a time in Unix seconds as a string, "" if not known.
func unix(t store.TitleRow) string {
	if t.AddedAt.IsZero() {
		return ""
	}
	return strconv.FormatInt(t.AddedAt.Unix(), 10)
}

// picture is the address on Overscan of a title's or an episode's picture,
// "" if it has none.
func picture(base string, kind artwork.Kind, id int64, address string) string {
	if path := artwork.TitlePath(kind, id, address); path != "" {
		return base + path
	}
	return ""
}

// pictures is a list of the address of a picture, empty for none.
func pictures(address string) []string {
	if address == "" {
		return []string{}
	}
	return []string{address}
}

// hhmmss is a duration in seconds as HH:MM:SS, "" if not known.
func hhmmss(seconds int) string {
	if seconds <= 0 {
		return ""
	}
	return fmt.Sprintf("%02d:%02d:%02d", seconds/3600, seconds/60%60, seconds%60)
}

// categoryOf is a title's category_id and category_ids.
func categoryOf(ids []string) (*string, []int64) {
	out := []int64{}
	for _, id := range ids {
		n, _ := strconv.ParseInt(id, 10, 64)
		out = append(out, n)
	}
	if len(ids) == 0 {
		return nil, out
	}
	return &ids[0], out
}

// film is a film as get_vod_streams lists it (notes, section 7).
type film struct {
	Num                int     `json:"num"`
	Name               string  `json:"name"`
	Title              string  `json:"title"`
	Year               string  `json:"year"`
	StreamType         string  `json:"stream_type"`
	StreamID           int64   `json:"stream_id"`
	StreamIcon         string  `json:"stream_icon"`
	Rating             string  `json:"rating"`
	Rating5            float64 `json:"rating_5based"`
	Added              string  `json:"added"`
	CategoryID         *string `json:"category_id"`
	CategoryIDs        []int64 `json:"category_ids"`
	ContainerExtension string  `json:"container_extension"`
	CustomSID          string  `json:"custom_sid"`
	DirectSource       string  `json:"direct_source"`
	Plot               string  `json:"plot"`
	Genre              string  `json:"genre"`
	Cast               string  `json:"cast"`
	Director           string  `json:"director"`
	ReleaseDate        string  `json:"release_date"`
	EpisodeRunTime     string  `json:"episode_run_time"`
}

// series is a series as get_series lists it, and as get_series_info
// describes it (notes, section 7).
type series struct {
	Num            int      `json:"num"`
	Name           string   `json:"name"`
	Title          string   `json:"title"`
	Year           string   `json:"year"`
	StreamType     string   `json:"stream_type"`
	SeriesID       int64    `json:"series_id"`
	Cover          string   `json:"cover"`
	Plot           string   `json:"plot"`
	Cast           string   `json:"cast"`
	Director       string   `json:"director"`
	Genre          string   `json:"genre"`
	ReleaseDateCC  string   `json:"releaseDate"`
	ReleaseDate    string   `json:"release_date"`
	LastModified   string   `json:"last_modified"`
	Rating         string   `json:"rating"`
	Rating5        float64  `json:"rating_5based"`
	BackdropPath   []string `json:"backdrop_path"`
	YouTubeTrailer string   `json:"youtube_trailer"`
	EpisodeRunTime string   `json:"episode_run_time"`
	CategoryID     *string  `json:"category_id"`
	CategoryIDs    []int64  `json:"category_ids"`
}

// filmOf turns a film in a list into its Xtream shape.
func filmOf(base string, t store.TitleListing, categories []string) film {
	d := detailsOf(t.TitleRow, t.Summary, t.Details)
	f := film{Name: t.Name, Title: t.Name, Year: year(d.year), StreamType: "movie", StreamID: t.ID,
		StreamIcon: picture(base, artwork.LargePosterKind, t.ID, d.poster), Rating: rating10(d.rating),
		Rating5: rating5(d.rating), Added: unix(t.TitleRow), ContainerExtension: first(t.Container, defaultContainer),
		Plot: d.plot, Genre: d.genre, Cast: d.cast, Director: d.director, ReleaseDate: d.released}
	if d.runtime > 0 {
		f.EpisodeRunTime = strconv.Itoa(d.runtime)
	}
	f.CategoryID, f.CategoryIDs = categoryOf(categories)
	return f
}

// seriesOf turns a series into its Xtream shape.
func seriesOf(base string, t store.TitleListing, categories []string) series {
	d := detailsOf(t.TitleRow, t.Summary, t.Details)
	s := series{Name: t.Name, Title: t.Name, Year: year(d.year), StreamType: "series", SeriesID: t.ID,
		Cover: picture(base, artwork.LargePosterKind, t.ID, d.poster), Plot: d.plot, Cast: d.cast, Director: d.director,
		Genre: d.genre, ReleaseDateCC: d.released, ReleaseDate: d.released, LastModified: unix(t.TitleRow),
		Rating: rating10(d.rating), Rating5: rating5(d.rating),
		BackdropPath: pictures(picture(base, artwork.LargeBackdropKind, t.ID, d.backdrop))}
	if d.runtime > 0 {
		s.EpisodeRunTime = strconv.Itoa(d.runtime)
	}
	s.CategoryID, s.CategoryIDs = categoryOf(categories)
	return s
}

// films answers get_vod_streams, of every film or of one category's.
func (o *Output) films(w http.ResponseWriter, r *http.Request, acct store.Account) {
	o.titles(w, r, acct, store.KindMovie, func(base string, t store.TitleListing, num int, categories []string) any {
		f := filmOf(base, t, categories)
		f.Num = num
		return f
	})
}

// seriesList answers get_series, of every series or of one category's.
func (o *Output) seriesList(w http.ResponseWriter, r *http.Request, acct store.Account) {
	o.titles(w, r, acct, store.KindSeries, func(base string, t store.TitleListing, num int, categories []string) any {
		s := seriesOf(base, t, categories)
		s.Num = num
		return s
	})
}

// titles answers a list of films or of series, the latest added first, as
// the box's lists show them, written as they are read. With a
// category_id, only that category's; without the locked ones once the
// account has a parental PIN, since a player cannot ask for it (D85).
func (o *Output) titles(w http.ResponseWriter, r *http.Request, acct store.Account, kind string,
	shape func(base string, t store.TitleListing, num int, categories []string) any) {
	ctx := r.Context()
	s, ok, err := o.ready(ctx, acct, kind)
	if err != nil {
		o.libraryFailed(w, r, "look at the library", err)
		return
	}
	var shelfID int64
	if only := r.Form.Get("category_id"); only != "" && only != "*" && only != "0" {
		found := false
		for _, c := range s.list {
			if c.ID == only {
				found = true
			}
		}
		if !found {
			writeJSON(w, []any{})
			return
		}
		shelfID, _ = strconv.ParseInt(only, 10, 64)
	}
	if !ok {
		writeJSON(w, []any{})
		return
	}
	base := output.Base(r)
	enc := json.NewEncoder(w)
	num, begun := 0, false
	begin := func() {
		begun = true
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte("["))
	}
	gone := errors.New("the player has gone")
	err = o.store.EachTitle(ctx, kind, shelfID, acct.PINHash != "", acct.Sources, func(t store.TitleListing) error {
		if !begun {
			begin()
		}
		ids, ok := s.of(t)
		if !ok {
			return nil
		}
		// The category asked for is the one that it is in, first of all.
		if i := slices.Index(ids, r.Form.Get("category_id")); i > 0 {
			ids[0], ids[i] = ids[i], ids[0]
		}
		if num > 0 {
			_, _ = w.Write([]byte(","))
		}
		num++
		if enc.Encode(shape(base, t, num, ids)) != nil {
			return gone
		}
		return nil
	})
	switch {
	case err == nil:
		if !begun {
			begin()
		}
		_, _ = w.Write([]byte("]"))
	case errors.Is(err, store.ErrNotFound):
		writeJSON(w, []any{})
	case !begun:
		o.libraryFailed(w, r, "list the library", err)
	case !errors.Is(err, gone) && ctx.Err() == nil:
		// The answer has begun: all that can be done is to stop it.
		o.log.Warn("the Xtream output's list stopped part way", "kind", kind, "error", err)
	}
}

// open returns a title that a player opened, of a kind, with its details,
// and a series with its episodes, read from its source if Overscan has none
// or they are old, as when a box opens it (D63), or what Overscan has if
// the source takes too long. It returns store.ErrNotFound for
// a title that is not of the kind, that players do not see, that is locked
// once the account has a PIN, or whose source the account does not use
// (D114), without reading anything of it.
func (o *Output) open(ctx context.Context, acct store.Account, idText, kind string) (library.Opened, error) {
	id, err := strconv.ParseInt(idText, 10, 64)
	if err != nil || id <= 0 || o.library == nil {
		return library.Opened{}, store.ErrNotFound
	}
	t, err := o.store.Title(ctx, id)
	if err != nil {
		return library.Opened{}, err
	}
	if t.Kind != kind || t.Locked && acct.PINHash != "" || !acct.Sources.Uses(t.SourceID) {
		return library.Opened{}, store.ErrNotFound
	}
	wait := o.waits.open
	if t.Details == nil {
		wait = o.waits.first
	}
	readCtx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	opened, err := o.library.Open(readCtx, id)
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		opened = library.Opened{Title: t}
		if kind == store.KindSeries {
			opened.Episodes, err = o.store.Episodes(ctx, id)
		} else {
			err = nil
		}
	}
	if err == nil && opened.Kind != kind {
		err = store.ErrNotFound
	}
	return opened, err
}

// categoriesOf returns the IDs of an opened title's categories, none if it
// has none or is on no shelf that the account's players see.
func (o *Output) categoriesOf(ctx context.Context, acct store.Account, t store.Title) []string {
	s, _, err := o.shelves(ctx, acct, t.Kind, func() (library.State, error) { return o.library.Want(ctx, t.Kind, 0) })
	if err != nil {
		return nil
	}
	l := store.TitleListing{Shelf: t.Shelf, CategoryID: t.CategoryID, Portal: t.SourceType == source.TypeStalker}
	if l.Portal {
		if l.PortalCategories, err = o.store.PortalCategoriesOf(ctx, t.ID); err != nil {
			return nil
		}
	}
	ids, _ := s.of(l)
	return ids
}

// filmInfo answers get_vod_info: a film's details, read from its source as
// when a box opens it, and what plays it.
func (o *Output) filmInfo(w http.ResponseWriter, r *http.Request, acct store.Account) {
	ctx := r.Context()
	opened, err := o.open(ctx, acct, r.Form.Get("vod_id"), store.KindMovie)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, map[string]any{"info": []any{}, "movie_data": []any{}})
		return
	}
	if err != nil {
		o.libraryFailed(w, r, "open a film", err)
		return
	}
	base := output.Base(r)
	t := opened.Title
	d := detailsOf(t.TitleRow, t.Summary, t.Details)
	poster := picture(base, artwork.LargePosterKind, t.ID, d.poster)
	duration := d.duration
	if duration == 0 && d.runtime > 0 {
		duration = d.runtime * 60
	}
	category := ""
	if ids := o.categoriesOf(ctx, acct, t); len(ids) > 0 {
		category = ids[0]
	}
	writeJSON(w, map[string]any{
		"info": map[string]any{
			"name":          t.Name,
			"o_name":        t.Name,
			"cover_big":     poster,
			"movie_image":   poster,
			"releasedate":   d.released,
			"director":      d.director,
			"actors":        d.cast,
			"cast":          d.cast,
			"description":   d.plot,
			"plot":          d.plot,
			"age":           d.age,
			"country":       d.country,
			"genre":         d.genre,
			"backdrop_path": pictures(picture(base, artwork.LargeBackdropKind, t.ID, d.backdrop)),
			"duration_secs": duration,
			"duration":      hhmmss(duration),
			"rating":        rating10(d.rating),
		},
		"movie_data": map[string]any{
			"stream_id":           t.ID,
			"name":                t.Name,
			"added":               unix(t.TitleRow),
			"category_id":         category,
			"container_extension": first(t.Container, defaultContainer),
			"custom_sid":          "",
			"direct_source":       "",
		},
	})
}

// season is a season of a series as get_series_info gives it.
type season struct {
	Number   int    `json:"season_number"`
	Name     string `json:"name"`
	Overview string `json:"overview"`
	Cover    string `json:"cover"`
	CoverBig string `json:"cover_big"`
	Episodes int    `json:"episode_count"`
}

// episode is an episode as get_series_info gives it.
type episode struct {
	ID                 string      `json:"id"`
	Num                int         `json:"episode_num"`
	Title              string      `json:"title"`
	ContainerExtension string      `json:"container_extension"`
	Season             int         `json:"season"`
	Added              string      `json:"added"`
	CustomSID          string      `json:"custom_sid"`
	DirectSource       string      `json:"direct_source"`
	Info               episodeInfo `json:"info"`
}

type episodeInfo struct {
	Plot         string `json:"plot"`
	MovieImage   string `json:"movie_image"`
	DurationSecs int    `json:"duration_secs"`
	Duration     string `json:"duration"`
}

// seriesInfo answers get_series_info: a series' details and its episodes
// by season, read from its source as when a box opens it.
func (o *Output) seriesInfo(w http.ResponseWriter, r *http.Request, acct store.Account) {
	ctx := r.Context()
	opened, err := o.open(ctx, acct, r.Form.Get("series_id"), store.KindSeries)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, map[string]any{"seasons": []any{}, "info": []any{}, "episodes": []any{}})
		return
	}
	if err != nil {
		o.libraryFailed(w, r, "open a series", err)
		return
	}
	base := output.Base(r)
	t := opened.Title
	listing := store.TitleListing{TitleRow: t.TitleRow, Shelf: t.Shelf, CategoryID: t.CategoryID, Summary: t.Summary,
		Details: t.Details}
	info := seriesOf(base, listing, o.categoriesOf(ctx, acct, t))
	described := map[int]store.SeasonDetails{}
	if t.Details != nil {
		for _, s := range t.Details.Seasons {
			described[s.Number] = s
		}
	}
	seasons := []season{}
	episodes := map[string][]episode{}
	for _, s := range numbered(opened.Episodes) {
		key := strconv.Itoa(s.number)
		seasons = append(seasons, season{Number: s.number, Name: seasonName(s.number, described[s.number].Name),
			Overview: described[s.number].Plot, Cover: info.Cover, CoverBig: info.Cover, Episodes: len(s.episodes)})
		list := make([]episode, 0, len(s.episodes))
		for i, e := range s.episodes {
			list = append(list, episode{ID: strconv.FormatInt(e.ID, 10), Num: s.numbers[i],
				Title: first(e.Name, "Episode "+strconv.Itoa(s.numbers[i])), Season: s.number,
				ContainerExtension: first(e.Container, defaultContainer), Added: info.LastModified,
				Info: episodeInfo{Plot: e.Plot, MovieImage: picture(base, artwork.StillKind, e.ID, e.Picture),
					DurationSecs: e.Duration, Duration: hhmmss(e.Duration)}})
		}
		episodes[key] = list
	}
	writeJSON(w, map[string]any{"seasons": seasons, "info": info, "episodes": episodes})
}

// numberedSeason is a season's episodes, and the number each goes by.
type numberedSeason struct {
	number   int
	episodes []store.Episode
	numbers  []int
}

// numbered groups a series' episodes, which come by season and number,
// into seasons. An episode goes by its own number, unless its season has
// an episode without one or two with the same one: the season's episodes
// then go by their places in it, from 1, as for Stalker clients.
func numbered(episodes []store.Episode) []numberedSeason {
	var out []numberedSeason
	for _, e := range episodes {
		if len(out) == 0 || out[len(out)-1].number != e.Season {
			out = append(out, numberedSeason{number: e.Season})
		}
		s := &out[len(out)-1]
		s.episodes = append(s.episodes, e)
	}
	for i := range out {
		s := &out[i]
		seen := map[int]bool{}
		own := true
		for _, e := range s.episodes {
			if e.Number <= 0 || seen[e.Number] {
				own = false
				break
			}
			seen[e.Number] = true
		}
		s.numbers = make([]int, len(s.episodes))
		for j, e := range s.episodes {
			s.numbers[j] = j + 1
			if own {
				s.numbers[j] = e.Number
			}
		}
	}
	return out
}

// seasonName is a season's name: its source's, or else "Season N", and
// "Specials" for season 0.
func seasonName(number int, name string) string {
	switch {
	case name != "":
		return name
	case number == 0:
		return "Specials"
	}
	return "Season " + strconv.Itoa(number)
}
