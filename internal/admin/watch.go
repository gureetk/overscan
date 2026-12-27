// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"overscan.gureet.ca/internal/hub"
	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
)

// Watch here (D201): a channel, a film or an episode in the admin's page, in
// the browser's own player. It starts when the administrator asks for it and
// never by itself, as it takes one of the source's streams while it plays.
//
// The page puts the player where the button's form says, and asks again for
// what has stopped, or for another place in a film, with the form that comes
// with the player. Without a script, the player gets a page of its own.

// Watching is what plays in the admin's page; *hub.Hub is one.
type Watching interface {
	// Viewer returns the ID under which a browser watches.
	Viewer(address, agent string) int64
	WatchChannel(ctx context.Context, viewer int64, entry store.PlayableEntry) (hub.Watched, error)
	WatchTitle(ctx context.Context, viewer int64, item store.PlayableItem, from float64, can hub.CanPlay) (hub.Watched, error)
	ServeWatched(w http.ResponseWriter, r *http.Request, key, name string)
	StopWatching(key string) bool
}

// UseWatching gives the admin what plays in its page. Without it, no page
// offers to.
func (a *Admin) UseWatching(w Watching) { a.watching = w }

// watchData is the player in the page, or what is said in its place.
type watchData struct {
	hub.Watched
	Name    string // the channel, the film, or the episode with its series
	Place   string // the ID of the part of the page that it goes into
	Again   string // where the page asks for it again
	Episode int64  // the episode of the series that Again names, 0 for none
	Source  store.Source
	Trouble string
	AtLimit bool // the trouble is one that stopping something on Home ends
	Back    string
	CSRF    string
}

// Src is what the browser plays. A title's own file starts where the browser
// is told to in the address.
func (d watchData) Src() template.URL {
	src := "/admin/watch/" + url.PathEscape(d.Key) + "/" + url.PathEscape(d.File)
	if !d.List && d.From > 0 {
		src += "#t=" + strconv.FormatFloat(d.From, 'f', -1, 64)
	}
	return template.URL(src) // which holds a key that the hub signed, and a name that it chose
}

// Moves reports whether the page offers a title's places by itself, as the
// browser knows of the title only what is made of it.
func (d watchData) Moves() bool { return d.List && d.Duration > 0 }

// FromText and LengthText are the place that a title plays at, and how long
// it is.
func (d watchData) FromText() string { return placeText(d.From) }

// LengthText: see FromText.
func (d watchData) LengthText() string { return placeText(d.Duration) }

// placeText writes a place in a film as a player does, such as 1:02:09.
func placeText(seconds float64) string {
	n := int(seconds)
	if n >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", n/3600, n/60%60, n%60)
	}
	return fmt.Sprintf("%d:%02d", n/60, n%60)
}

// UsesText says what it takes of its source.
func (d watchData) UsesText() string {
	limit := d.Source.StreamLimit()
	switch {
	case d.Source.Type == source.TypeOwn:
		return "Made here, so it uses no source's stream"
	case d.Shared:
		return "It plays on a TV too, and uses no other stream from " + d.Source.Name
	case limit == 1:
		return "Using the only stream from " + d.Source.Name
	case limit > 1:
		return fmt.Sprintf("Using 1 of %d streams from %s", limit, d.Source.Name)
	}
	return "From " + d.Source.Name
}

// ConvertText says what this server converts for the browser, or what the
// browser may not play, "" for nothing.
func (d watchData) ConvertText() string {
	var out []string
	switch {
	case d.Sound && d.Picture:
		out = append(out, "Its picture and sound are converted for the browser.")
	case d.Picture:
		out = append(out, "Its picture is converted for the browser.")
	case d.Sound:
		out = append(out, "Its sound is converted for the browser.")
	}
	if d.Unplayed != "" {
		out = append(out, "Its picture is "+d.Unplayed+", which not every browser plays.")
	}
	if d.Unheard != "" {
		out = append(out, "Its sound is "+d.Unheard+", which not every browser plays.")
	}
	return strings.Join(out, " ")
}

// Unconverted reports whether it plays as it comes though a browser may not
// play that.
func (d watchData) Unconverted() bool { return d.Unplayed != "" || d.Unheard != "" }

// watchable reports whether the pages offer Watch here.
func (a *Admin) watchable() bool { return a.watching != nil }

// entryOfChannel returns the entry of a channel in the lineup chosen, 0 if
// it has none.
func (a *Admin) entryOfChannel(ctx context.Context, channel int64) (int64, error) {
	lineup, err := a.lineupID(ctx)
	if err != nil {
		return 0, err
	}
	id, err := a.store.EntryOfChannel(ctx, lineup, channel)
	if errors.Is(err, store.ErrNotFound) {
		return 0, nil
	}
	return id, err
}

// watchChannelForm plays a channel of a playlist in the page.
func (a *Admin) watchChannelForm(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	id, ok := a.watchID(w, r)
	if !ok {
		return
	}
	d := watchData{Place: watchPlace("channels", id), Again: r.URL.Path}
	entry, err := a.store.WatchableEntry(r.Context(), id)
	if err != nil {
		a.noWatch(w, r, s, d, "This channel is not there any more, or its source is off.", err)
		return
	}
	d.Name = entry.Name
	if d.Source, err = a.watchSource(r.Context(), entry.SourceID); err != nil {
		a.noWatch(w, r, s, d, "", err)
		return
	}
	viewer, _, can := a.watchAsked(r)
	if !can.HLS {
		err = hub.ErrNoHLS
	} else {
		d.Watched, err = a.watching.WatchChannel(r.Context(), viewer, entry)
	}
	a.watchAnswer(w, r, s, d, err)
}

// watchTitleForm plays a film, or an episode of a series, in the page.
func (a *Admin) watchTitleForm(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	id, ok := a.watchID(w, r)
	if !ok {
		return
	}
	d := watchData{Place: watchPlace("titles", id), Again: r.URL.Path}
	d.Episode, _ = strconv.ParseInt(r.PostFormValue("episode"), 10, 64)
	gone := "This film is not there any more, or its source is off."
	item, err := store.PlayableItem{}, error(nil)
	if d.Episode != 0 {
		gone = "This episode is not there any more, or its source is off."
		if item, err = a.store.WatchableEpisode(r.Context(), d.Episode); err == nil && item.TitleID != id {
			err = store.ErrNotFound
		}
	} else {
		item, err = a.store.WatchableMovie(r.Context(), id)
	}
	if err != nil {
		a.noWatch(w, r, s, d, gone, err)
		return
	}
	d.Name = item.Name
	if d.Source, err = a.watchSource(r.Context(), item.SourceID); err != nil {
		a.noWatch(w, r, s, d, "", err)
		return
	}
	viewer, from, can := a.watchAsked(r)
	d.Watched, err = a.watching.WatchTitle(r.Context(), viewer, item, from, can)
	a.watchAnswer(w, r, s, d, err)
}

// watchSource returns the source that something plays from. The store keeps
// the built-in one, of the household's own channels, to itself.
func (a *Admin) watchSource(ctx context.Context, id int64) (store.Source, error) {
	src, err := a.store.Source(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return store.Source{ID: id, Name: "Overscan", Type: source.TypeOwn}, nil
	}
	return src, err
}

// watchID reads which channel or title a form asks for, and answers the
// request if the admin plays nothing.
func (a *Admin) watchID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || a.watching == nil {
		a.notFound(w, r)
		return 0, false
	}
	return id, true
}

// watchPlace is the ID of the part of a page that a channel's or a title's
// player goes into, as watch-parts.html writes it.
func watchPlace(what string, id int64) string {
	return "watch-" + what + "-" + strconv.FormatInt(id, 10)
}

// watchAsked reads who asks to watch, from where in a title, and what the
// browser plays by itself, which the page's script finds out. Without the
// script, it is taken to play HLS. What the page played until now stops
// first, as it may hold the source's last stream.
func (a *Admin) watchAsked(r *http.Request) (viewer int64, from float64, can hub.CanPlay) {
	if key := r.PostFormValue("stop"); key != "" {
		a.watching.StopWatching(key)
	}
	from, err := strconv.ParseFloat(r.PostFormValue("from"), 64)
	if err != nil || math.IsNaN(from) || math.IsInf(from, 0) || from < 0 {
		from = 0
	}
	plays := strings.Fields(r.PostFormValue("can"))
	can.HLS = len(plays) == 0
	for _, p := range plays {
		can.HLS = can.HLS || p == "hls"
		can.Matroska = can.Matroska || p == "matroska"
	}
	return a.watching.Viewer(clientAddress(r), r.UserAgent()), from, can
}

// noWatch answers that what a page asks to watch cannot be looked up: it is
// gone, which gone says, or the store failed.
func (a *Admin) noWatch(w http.ResponseWriter, r *http.Request, s store.AdminSession, d watchData, gone string, err error) {
	status := http.StatusNotFound
	if d.Trouble = gone; !errors.Is(err, store.ErrNotFound) {
		a.log.Error("cannot look up what to watch in the admin's page", "error", err)
		status, d.Trouble = http.StatusInternalServerError, "Something went wrong; the server's log says what."
	}
	a.showWatch(w, r, s, status, d)
}

// watchAnswer answers with the player, or says why it does not play.
func (a *Admin) watchAnswer(w http.ResponseWriter, r *http.Request, s store.AdminSession, d watchData, err error) {
	if err == nil {
		if d.SourceID != d.Source.ID {
			// One of its backups plays in its place.
			if src, err := a.watchSource(r.Context(), d.SourceID); err == nil {
				d.Source = src
			}
		}
		a.showWatch(w, r, s, http.StatusOK, d)
		return
	}
	if r.Context().Err() != nil {
		return // nobody waits for it any more
	}
	status := http.StatusBadGateway
	from := d.Source.Name
	answered := (*hub.AnswerError)(nil)
	switch {
	case errors.Is(err, hub.ErrLimit):
		status, d.AtLimit = http.StatusServiceUnavailable, true
		if n := d.Source.StreamLimit(); n == 1 {
			d.Trouble = from + " sends one stream at a time, and it is in use."
		} else {
			d.Trouble = fmt.Sprintf("%s sends %d streams at a time, and they are all in use.", from, n)
		}
	case errors.Is(err, hub.ErrBusy):
		status, d.AtLimit = http.StatusServiceUnavailable, true
		d.Trouble = "It has to be converted for the browser, and this server converts as many streams as it may at once."
	case errors.Is(err, hub.ErrNoHLS):
		status = http.StatusNotAcceptable
		d.Trouble = "This browser does not play it by itself. Safari does, and so do Chrome and Edge that are up to date."
	case errors.Is(err, hub.ErrCannotWatch):
		status = http.StatusNotAcceptable
		d.Trouble = "It cannot play in a browser."
	case errors.As(err, &answered) && answered.Status == 0:
		d.Trouble = from + " cannot be reached."
	case errors.As(err, &answered):
		d.Trouble = strings.TrimSpace(fmt.Sprintf("%s refused it: %d %s", from, answered.Status, http.StatusText(answered.Status))) + "."
	case errors.Is(err, hub.ErrNoLink):
		d.Trouble = from + " gave no address for it."
	case errors.Is(err, hub.ErrSilent):
		d.Trouble = from + " sent nothing that plays."
	default:
		d.Trouble = "It did not start. The server's log says why."
	}
	a.log.Warn("something does not play in the admin's page", "name", d.Name, "source", from, "reason", err.Error())
	a.showWatch(w, r, s, status, d)
}

// showWatch answers with d: as the part of the page that asked, or, without
// a script, as a page of its own.
func (a *Admin) showWatch(w http.ResponseWriter, r *http.Request, s store.AdminSession, status int, d watchData) {
	d.CSRF, d.Back = s.CSRFToken, watchBack(r)
	section := "channels"
	if strings.HasPrefix(d.Again, "/admin/watch/titles/") {
		section = "library"
	}
	v := view{Title: d.Name, Section: section, Session: &s, Data: d}
	if v.Title == "" {
		v.Title = "Watch here"
	}
	if r.Header.Get("HX-Request") == "true" {
		a.fragment(w, r, status, "watch", "watch-fragment", v)
		return
	}
	a.render(w, r, status, "watch", v)
}

// watchBack returns the page that a form that watches was on, "" if not
// known.
func watchBack(r *http.Request) string {
	if back := safeBack(r.PostFormValue("back")); back != "" {
		return back
	}
	u, err := url.Parse(r.Referer())
	if err != nil || u.Host != r.Host || strings.HasPrefix(u.Path, "/admin/watch/") {
		return ""
	}
	return safeBack(u.RequestURI())
}

// stopWatchForm ends what plays in the page.
func (a *Admin) stopWatchForm(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	if a.watching == nil {
		a.notFound(w, r)
		return
	}
	a.watching.StopWatching(r.PostFormValue("stop"))
	if r.Header.Get("HX-Request") == "true" {
		w.WriteHeader(http.StatusOK) // the player goes, and nothing takes its place
		return
	}
	back := watchBack(r)
	if back == "" {
		back = "/admin/"
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// serveWatched serves the browser's player what it asks for.
func (a *Admin) serveWatched(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	if a.watching == nil {
		http.NotFound(w, r)
		return
	}
	a.watching.ServeWatched(w, r, r.PathValue("key"), r.PathValue("name"))
}
