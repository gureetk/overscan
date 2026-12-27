// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
)

// The Sources tab (D191): a page for each source, for each guide of the
// household's own and for each logo pack, a page for every channel's guide
// and one for every channel's logo, and the list at the side that leads to
// them all.

// The addresses of the tab's pages.
const (
	newSourcePath = "/admin/sources/new"
	newGuidePath  = "/admin/guides/new"
	newPackPath   = "/admin/logos/new"
	allGuidesPath = "/admin/guides"
	allLogosPath  = "/admin/logos"
)

func sourcePath(id int64) string   { return "/admin/sources/" + strconv.FormatInt(id, 10) }
func guidePath(id int64) string    { return "/admin/guides/" + strconv.FormatInt(id, 10) }
func logoPackPath(id int64) string { return "/admin/logos/packs/" + strconv.FormatInt(id, 10) }

// sourceLink is a source, a guide or a pack in the list at the side: its name,
// and a few words on what it does or what is wrong with it.
type sourceLink struct {
	Name, Text string
	Full       string // its name where the list's heading is not beside it, "" for Name
	Bad        bool
	URL        string
	Current    bool
}

// sourcesSide is the list at the side of the tab's pages.
type sourcesSide struct {
	At      string // the address of the page that is open
	Sources []sourceLink
	// Guides and Logos are the household's own guides and its logo packs,
	// each with the page about every channel last, once there are channels.
	Guides, Logos []sourceLink
}

// Adding reports whether the page that is open adds something.
func (s sourcesSide) Adding() bool {
	return s.At == newSourcePath || s.At == newGuidePath || s.At == newPackPath
}

// kindWords name the kinds of source in one word.
var kindWords = map[string]string{
	source.TypeM3U: "Playlist", source.TypeXtream: "Xtream", source.TypeStalker: "Portal",
	source.TypeJellyfin: "Jellyfin", source.TypePlex: "Plex", source.TypeFolder: "Folder",
}

// side is the source in the list at the side: what is wrong with it, else
// how much of it is in use, else what it brings.
func (s homeSource) side() sourceLink {
	out := sourceLink{Name: s.Name, URL: sourcePath(s.ID)}
	_, ends, _ := strings.Cut(s.EndsText(), "subscription ")
	text := ""
	switch {
	case !s.Enabled:
		text = "off"
	case s.Ended():
		text, out.Bad = ends, true
	case s.AddressLocked() || s.AddressMissing():
		text, out.Bad = "needs its address", true
	case s.RefreshError != "" && s.LibraryOnly():
		text, out.Bad = "last check failed", true
	case s.RefreshError != "":
		text, out.Bad = "last read failed", true
	case ends != "":
		text, out.Bad = ends, true
	case s.Streams > 0:
		text = s.StreamsText()
	default:
		text = s.holds()
	}
	out.Text = kindWords[s.Type] + ", " + text
	return out
}

// holds says in a few words what the source brings.
func (s homeSource) holds() string {
	if s.LibraryOnly() {
		var parts []string
		if n := s.Films.Titles; n > 0 {
			parts = append(parts, count(n)+" "+plural(n, "film"))
		}
		if n := s.Series.Titles; n > 0 {
			parts = append(parts, count(n)+" series")
		}
		switch {
		case len(parts) > 0:
			return andList(parts)
		case !s.Films.ReadAt.IsZero() || !s.Series.ReadAt.IsZero():
			return "nothing in it yet"
		}
		return "not read yet"
	}
	if s.RefreshedAt.IsZero() {
		return "not read yet"
	}
	return count(s.Channels) + " " + plural(s.Channels, "channel")
}

// side is the guide in the list at the side.
func (r guideRow) side() sourceLink {
	out := sourceLink{Name: r.Name, URL: guidePath(r.ID)}
	switch {
	case !r.Enabled:
		out.Text = "Off"
	case r.AddressLocked():
		out.Text, out.Bad = "Needs its address", true
	case r.ReadError != "":
		out.Text, out.Bad = "Last read failed", true
	case r.Unread():
		out.Text = "Not read yet"
	case r.Matched == 0:
		out.Text = "Fills no channel"
	default:
		out.Text = fmt.Sprintf("Fills %s %s", count(r.Matched), plural(r.Matched, "channel"))
	}
	return out
}

// side is the pack in the list at the side.
func (r packRow) side() sourceLink {
	out := sourceLink{Name: r.Name, URL: logoPackPath(r.ID)}
	switch {
	case !r.Enabled:
		out.Text = "Off"
	case r.Gone:
		out.Text, out.Bad = "Needs its file", true
	case r.Shown == 0:
		out.Text = "On no channel"
	default:
		out.Text = fmt.Sprintf("On %s %s", count(r.Shown), plural(r.Shown, "channel"))
	}
	return out
}

// without says how many channels are left without something, for the page
// about every channel.
func without(n int) string {
	if n == 0 {
		return "None is without"
	}
	return count(n) + " without"
}

// sourcesSide reads the list at the side of the page at an address.
func (a *Admin) sourcesSide(ctx context.Context, at string) (sourcesSide, error) {
	side := sourcesSide{At: at}
	now := a.now()
	srcs, err := a.homeSources(ctx, now)
	if err != nil {
		return side, err
	}
	channels := false
	for _, s := range srcs {
		side.Sources = append(side.Sources, s.side())
		channels = channels || !s.LibraryOnly()
	}
	guides, err := a.guideRows(ctx)
	if err != nil {
		return side, err
	}
	for _, g := range guides {
		side.Guides = append(side.Guides, g.side())
	}
	packs, use, err := a.packRows(ctx)
	if err != nil {
		return side, err
	}
	for _, p := range packs {
		side.Logos = append(side.Logos, p.side())
	}
	if channels {
		n, err := a.store.ChannelsWithoutGuide(ctx)
		if err != nil {
			return side, err
		}
		side.Guides = append(side.Guides, sourceLink{Name: "Every channel", Full: "Every channel's guide", Text: without(n), URL: allGuidesPath})
		side.Logos = append(side.Logos, sourceLink{Name: "Every channel", Full: "Every channel's logo", Text: without(use.From[store.LogoFromNothing]), URL: allLogosPath})
	}
	for _, list := range [][]sourceLink{side.Sources, side.Guides, side.Logos} {
		for i := range list {
			list[i].Current = list[i].URL == at
		}
	}
	return side, nil
}

// showInSources renders a page of the tab with the list at its side; at is
// the address of the page, or of the one that it belongs to.
func (a *Admin) showInSources(w http.ResponseWriter, r *http.Request, s store.AdminSession, status int, page, at string, v view) {
	side, err := a.sourcesSide(r.Context(), at)
	if err != nil {
		a.sourcesFailed(w, r, s, err)
		return
	}
	v.Section, v.Session, v.Side = "sources", &s, side
	a.render(w, r, status, page, v)
}

// sourcesFailed answers that a page of the tab cannot be shown.
func (a *Admin) sourcesFailed(w http.ResponseWriter, r *http.Request, s store.AdminSession, err error) {
	a.log.Error("cannot show the sources", "error", err)
	a.message(w, r, http.StatusInternalServerError, "Something went wrong", "The server's log says what.", &s)
}

// movedOn says, to htmx, that the answer is the page at another address than
// the form's: one that the browser goes back from.
func movedOn(w http.ResponseWriter, r *http.Request, to string) {
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Push-Url", to)
	}
}

// firstSource is the source whose page the tab opens, 0 before there is one.
func (a *Admin) firstSource(ctx context.Context) (int64, error) {
	srcs, err := a.store.Sources(ctx)
	if err != nil || len(srcs) == 0 {
		return 0, err
	}
	return srcs[0].ID, nil
}

// sourcesPage leads to the page of the first source, or to the one that adds
// it.
func (a *Admin) sourcesPage(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	id, err := a.firstSource(r.Context())
	switch {
	case err != nil:
		a.sourcesFailed(w, r, s, err)
	case id == 0:
		http.Redirect(w, r, newSourcePath, http.StatusFound)
	default:
		http.Redirect(w, r, sourcePath(id), http.StatusFound)
	}
}
