// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"overscan.gureet.ca/internal/artwork"
	"overscan.gureet.ca/internal/store"
)

// The TV guide of a playlist (D193): its channels one below the other, as
// TVs show them, each with its programmes along the hours. A click on a
// programme says what it is, and records it.

const (
	// guidePageRows is how many channels a page of the guide shows.
	guidePageRows = 50
	// The guide shows guideHalfHours half hours, from guideBefore before
	// the time that it is asked for, and its arrows move it by guideStep.
	guideHalfHours = 7
	guideBefore    = time.Hour
	guideStep      = 3 * time.Hour
	// guideDays is how many days it leads to, today's among them, as far as
	// the programmes go, and guideFar how far from now it can be moved.
	guideDays = 8
	guideFar  = 21 * 24 * time.Hour
	// guideTime writes the times in its addresses, in UTC.
	guideTime = "2006-01-02T15:04:05Z"
)

// tvView is the part of a playlist's guide that the page shows.
type tvView struct {
	lineupView
	At time.Time // the time that it shows, zero for now
	// Entry and Start name the programme that is open, by its channel and
	// when it starts; 0 for none.
	Entry int64
	Start time.Time
}

func parseTVView(v url.Values, now time.Time) tvView {
	gv := tvView{lineupView: parseLineupView(v)}
	gv.Show, gv.Query, gv.Add = "", "", ""
	if at, err := time.Parse(guideTime, v.Get("at")); err == nil && at.Sub(now).Abs() <= guideFar {
		gv.At = at
	}
	start, err := time.Parse(guideTime, v.Get("start"))
	if id, perr := strconv.ParseInt(v.Get("entry"), 10, 64); err == nil && perr == nil && id > 0 {
		gv.Entry, gv.Start = id, start
	}
	return gv
}

func (gv tvView) values() url.Values {
	v := gv.lineupView.values(0)
	if !gv.At.IsZero() {
		v.Set("at", gv.At.UTC().Format(guideTime))
	}
	if gv.Entry != 0 {
		v.Set("entry", strconv.FormatInt(gv.Entry, 10))
		v.Set("start", gv.Start.UTC().Format(guideTime))
	}
	return v
}

// Back is the view as a query, for the forms to send back.
func (gv tvView) Back() string { return gv.values().Encode() }

// address is a path with the view as its query.
func (gv tvView) address(path string) template.URL {
	if q := gv.Back(); q != "" {
		path += "?" + q
	}
	return template.URL(path)
}

// URL returns the page's address for the view.
func (gv tvView) URL() template.URL { return gv.address("/admin/lineup/guide") }

// PanelURL returns the address of what the page says of the programme that
// is open, for htmx to put into it.
func (gv tvView) PanelURL() template.URL { return gv.address("/admin/lineup/guide/programme") }

// closed is the view with no programme open.
func (gv tvView) closed() tvView {
	gv.Entry, gv.Start = 0, time.Time{}
	return gv
}

// CloseURL returns the page's address with no programme open.
func (gv tvView) CloseURL() template.URL { return gv.closed().URL() }

// open is the view with a programme open.
func (gv tvView) open(entry int64, start time.Time) tvView {
	gv.Entry, gv.Start = entry, start
	return gv
}

// at is the view at another time, with no programme open; the zero time is
// now.
func (gv tvView) at(t time.Time) tvView {
	gv = gv.closed()
	gv.At = t
	return gv
}

// onPage is the view of another page of the channels.
func (gv tvView) onPage(page int) tvView {
	gv = gv.closed()
	gv.Page = page
	return gv
}

// ChannelURL returns the address of a channel in the list of channels.
func (gv tvView) ChannelURL(id int64) template.URL {
	return lineupView{Lineup: gv.Lineup, Group: gv.Group, Page: 1}.EditURL(id)
}

// tvShow is a programme on the guide.
type tvShow struct {
	show
	View  tvView // the guide with this one open
	Ended bool
	Rec   *store.Recording // the recording of it, nil for none
	Open  bool
}

// RecText says of a programme's recording what the guide marks, or "".
func (s tvShow) RecText() string {
	if s.Rec == nil {
		return ""
	}
	switch s.Rec.State {
	case store.RecordingScheduled:
		return "Will be recorded"
	case store.RecordingRecording:
		return "Being recorded"
	}
	return ""
}

// tvRow is a channel of the guide.
type tvRow struct {
	E     store.LineupEntry
	Shows []tvShow
	Lacks bool // nothing gives it programmes
}

// LogoPath is where the page gets the channel's logo.
func (r tvRow) LogoPath() string { return artwork.AdminLogoPath(r.E.ID, r.E.Logo) }

// GuideURL leads to where a guide is chosen for the channel.
func (r tvRow) GuideURL() string {
	return "/admin/guides/channels/" + strconv.FormatInt(r.E.ChannelID, 10)
}

// tvData is what the guide's page shows.
type tvData struct {
	Side        channelsSide
	View        tvView
	CSRF        string
	Now         time.Time
	Line        timeline
	Group       *store.LineupGroup // the category shown, nil for every channel
	Rows        []tvRow
	Total       int
	Pages       int
	Reach       time.Time // when the last programme of these channels starts
	Open        *programmeCard
	CanRecord   bool
	RecordingOn bool
}

// Heading names what the guide shows.
func (d tvData) Heading() string {
	switch {
	case d.View.IsGroup(0):
		return "In no category"
	case d.Group != nil:
		return d.Group.Name
	case d.View.Group != nil:
		return "No such category"
	}
	return "All channels"
}

// ShowsNow says that the guide shows what is on now.
func (d tvData) ShowsNow() bool { return !d.Now.Before(d.Line.Start) && d.Now.Before(d.Line.End()) }

// at is the time that the guide shows.
func (d tvData) at() time.Time {
	if d.View.At.IsZero() {
		return d.Now
	}
	return d.View.At
}

// Earlier leads to the hours before, and Later to those after.
func (d tvData) Earlier() template.URL { return d.View.at(d.at().Add(-guideStep)).URL() }

// Later: see Earlier.
func (d tvData) Later() template.URL { return d.View.at(d.at().Add(guideStep)).URL() }

// NowURL leads to what is on now.
func (d tvData) NowURL() template.URL { return d.View.at(time.Time{}).URL() }

// DayText names the day that the guide shows, for a page that shows none of
// the days that it leads to, and for a phone.
func (d tvData) DayText() string { return dayText(d.at(), d.Now) }

// HoursText says from when to when the guide shows.
func (d tvData) HoursText() string { return clockText(d.Line.Start) + " to " + clockText(d.Line.End()) }

// Days leads to today and the days after it, as far as the programmes go,
// each at the time of day that the guide shows.
func (d tvData) Days() []sideLink {
	at, now := d.at().Local(), d.Now.Local()
	shown := daysBetween(now, at)
	last := 0
	if !d.Reach.IsZero() {
		last = min(daysBetween(now, d.Reach.Local()), guideDays-1)
	}
	out := []sideLink{{Name: "Today", URL: d.NowURL(), Current: shown == 0}}
	for i := 1; i <= last; i++ {
		day := time.Date(now.Year(), now.Month(), now.Day()+i, at.Hour(), at.Minute(), 0, 0, now.Location())
		out = append(out, sideLink{Name: day.Format("Mon 2"), URL: d.View.at(day).URL(), Current: shown == i})
	}
	return out
}

// First and Last are the places of the first and the last channel shown.
func (d tvData) First() int { return (d.View.Page-1)*guidePageRows + 1 }

// Last: see First.
func (d tvData) Last() int { return d.First() + len(d.Rows) - 1 }

// PrevURL and NextURL lead to the pages before and after, or are "".
func (d tvData) PrevURL() template.URL {
	if d.View.Page <= 1 {
		return ""
	}
	return d.View.onPage(d.View.Page - 1).URL()
}

// NextURL: see PrevURL.
func (d tvData) NextURL() template.URL {
	if d.View.Page >= d.Pages {
		return ""
	}
	return d.View.onPage(d.View.Page + 1).URL()
}

// programmeCard is what the page says of the programme that is open.
type programmeCard struct {
	store.Programme
	View        tvView
	E           store.LineupEntry
	Now         time.Time
	Rec         *store.Recording // the recording of it, nil for none
	For         string           // who that one is for
	People      []store.Account  // those who can have it recorded
	Watchable   bool             // it is on now, and the page can play its channel (D201)
	CanRecord   bool             // this server records
	RecordingOn bool             // recordings have room
	Repeat      *cardRepeat      // the recording that repeats which takes it, nil for none
	ToRepeat    []repeatChoice   // how it can be recorded again and again
	CSRF        string
}

// cardRepeat is a recording that repeats, as the card of a programme that it
// takes says it.
type cardRepeat struct {
	store.RecordingRepeat
	For string
}

// Text says what it records, and for whom.
func (r cardRepeat) Text() string {
	text := fmt.Sprintf("Recorded every %s", r.Weekday)
	if r.Kind == store.RepeatSeries {
		text = "The whole series is recorded"
	}
	if r.For != "" {
		text += ", for " + r.For
	}
	return text + "."
}

// repeatChoice is a way to record a programme again and again.
type repeatChoice struct{ Kind, Text string }

// When says when it is on, and on which channel's number.
func (c programmeCard) When() string {
	text := clockText(c.Start) + " to " + clockText(c.Stop)
	if daysBetween(c.Now.Local(), c.Start.Local()) != 0 {
		text = dayText(c.Start, c.Now) + ", " + text
	}
	return text
}

// Length says how long it is.
func (c programmeCard) Length() string { return lengthText(c.Stop.Sub(c.Start)) }

// On says that it is on now, and Ended that it is over.
func (c programmeCard) On() bool { return !c.Start.After(c.Now) && c.Stop.After(c.Now) }

// Ended: see On.
func (c programmeCard) Ended() bool { return !c.Stop.After(c.Now) }

// ToCome says that a recording of it is to come or under way, which can be
// called off.
func (c programmeCard) ToCome() bool {
	return c.Rec != nil && (c.Rec.State == store.RecordingScheduled || c.Rec.State == store.RecordingRecording)
}

// Begun says that it is being recorded.
func (c programmeCard) Begun() bool { return c.Rec != nil && c.Rec.State == store.RecordingRecording }

// RecText says what became of its recording, or "".
func (c programmeCard) RecText() string {
	if c.Rec == nil {
		return ""
	}
	who := ""
	if c.For != "" {
		who = ", for " + c.For
	}
	switch c.Rec.State {
	case store.RecordingScheduled:
		return "Will be recorded" + who + "."
	case store.RecordingRecording:
		return "Being recorded" + who + "."
	case store.RecordingDone:
		return "Recorded" + who + "."
	case store.RecordingFailed:
		if c.Rec.File == "" {
			return "Nothing recorded: " + c.Rec.Error + "."
		}
		return "Recorded in part: " + c.Rec.Error + "."
	}
	return ""
}

// Recordable says that it can be recorded: it has not ended, and is not
// recorded already.
func (c programmeCard) Recordable() bool {
	if c.Ended() || c.ToCome() {
		return false
	}
	return c.Rec == nil || c.Rec.State != store.RecordingDone || c.On()
}

// recordingOf picks the recording of a programme among those of its
// channel: one that covers half of it, or that lies in it by half; the
// latest if there are more, as a programme's rest is recorded after a part
// of it was. One that was called off is none.
func recordingOf(p store.Programme, recs []store.Recording) *store.Recording {
	var out *store.Recording
	for i, rec := range recs {
		if rec.State == store.RecordingCancelled && rec.File == "" {
			continue
		}
		from, to := later(p.Start, rec.Start), sooner(p.Stop, rec.Stop)
		both := to.Sub(from)
		if both <= 0 || 2*both < min(p.Stop.Sub(p.Start), rec.Stop.Sub(rec.Start)) {
			continue
		}
		out = &recs[i]
	}
	return out
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func sooner(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// tvData reads what the guide's page shows.
func (a *Admin) tvData(ctx context.Context, gv tvView, csrf string) (tvData, error) {
	d := tvData{View: gv, CSRF: csrf, Now: a.now()}
	lineup, err := a.lineupID(ctx)
	if err != nil {
		return d, err
	}
	if d.Side, err = a.channelsSide(ctx, sideGuide, gv.lineupView, csrf); err != nil {
		return d, err
	}
	for i, g := range d.Side.Groups {
		if gv.IsGroup(g.ID) {
			d.Group = &d.Side.Groups[i]
		}
	}
	d.Line = newTimeline(d.at().Add(-guideBefore), d.Now, guideHalfHours)
	d.View.Page = max(1, gv.Page)
	q := store.EntryQuery{Group: gv.Group, List: store.EntriesShown, Limit: guidePageRows}
	if gv.Entry != 0 && d.View.Page == 1 {
		// Its channel may be further down, as when the search leads here.
		if n, err := a.store.EntryPlace(ctx, lineup, q, gv.Entry); err == nil {
			d.View.Page = n/guidePageRows + 1
		} else if !errors.Is(err, store.ErrNotFound) {
			return d, err
		}
	}
	q.Offset = (d.View.Page - 1) * guidePageRows
	entries, total, err := a.store.LineupEntries(ctx, lineup, q)
	if err != nil {
		return d, err
	}
	d.Total, d.Pages = total, max(1, (total+guidePageRows-1)/guidePageRows)
	if d.View.Page > d.Pages {
		d.View.Page = d.Pages
		q.Offset = (d.Pages - 1) * guidePageRows
		if entries, _, err = a.store.LineupEntries(ctx, lineup, q); err != nil {
			return d, err
		}
	}
	if len(entries) == 0 {
		return d, nil
	}
	ids := make([]int64, len(entries))
	for i, e := range entries {
		ids[i] = e.ID
	}
	programmes, err := a.store.LineupProgrammes(ctx, lineup, d.Line.Start, d.Line.End(), ids...)
	if err != nil {
		return d, err
	}
	lacks, err := a.store.EntriesLacking(ctx, lineup, ids)
	if err != nil {
		return d, err
	}
	if d.Reach, err = a.store.GuideReach(ctx, lineup, ids...); err != nil {
		return d, err
	}
	recorded, err := a.store.RecordingsOf(ctx, d.Line.Start, d.Line.End(), ids...)
	if err != nil {
		return d, err
	}
	recs := map[int64][]store.Recording{}
	for _, rec := range recorded {
		recs[rec.EntryID] = append(recs[rec.EntryID], rec)
	}
	for _, e := range entries {
		row, end := tvRow{E: e, Lacks: lacks[e.ID].Guide}, 0
		for _, p := range programmes[e.ID] {
			s, ok := d.Line.place(p.Start, p.Stop, p.Title)
			if ok {
				ok = s.after(&end)
			}
			if !ok {
				continue
			}
			row.Shows = append(row.Shows, tvShow{show: s, View: d.View.open(e.ID, p.Start), Ended: !p.Stop.After(d.Now),
				Rec: recordingOf(p, recs[e.ID]), Open: gv.Entry == e.ID && gv.Start.Equal(p.Start)})
		}
		d.Rows = append(d.Rows, row)
	}
	return d, nil
}

// programmeCard reads what the page says of the programme that a view has
// open. It returns ErrNotFound if the guide has none there.
func (a *Admin) programmeCard(ctx context.Context, gv tvView, csrf string) (programmeCard, error) {
	c := programmeCard{View: gv, Now: a.now(), CanRecord: a.recorder != nil, CSRF: csrf}
	lineup, err := a.lineupID(ctx)
	if err != nil {
		return c, err
	}
	if c.E, err = a.store.LineupEntry(ctx, lineup, gv.Entry); err != nil {
		return c, err
	}
	if c.Programme, err = a.store.ProgrammeAt(ctx, lineup, gv.Entry, gv.Start); err != nil {
		return c, err
	}
	c.Watchable = a.watchable() && !c.E.Radio && !c.Start.After(c.Now) && c.Stop.After(c.Now)
	recs, err := a.store.RecordingsOf(ctx, c.Start, c.Stop, gv.Entry)
	if err != nil {
		return c, err
	}
	room, err := a.store.RecordingsCap(ctx)
	if err != nil {
		return c, err
	}
	c.RecordingOn = room > 0
	if c.Rec = recordingOf(c.Programme, recs); c.Rec != nil {
		names, err := a.deviceNames(ctx)
		if err != nil {
			return c, err
		}
		if c.For = names[c.Rec.DeviceID]; c.For == "" {
			if acct, err := a.store.Account(ctx, c.Rec.AccountID); err == nil {
				c.For = acct.Name
			} else if !errors.Is(err, store.ErrNotFound) {
				return c, err
			}
		}
	}
	if !c.CanRecord || !c.RecordingOn {
		return c, nil
	}
	entry, err := a.store.PlayableEntry(ctx, gv.Entry)
	if err != nil {
		return c, err
	}
	if c.People, err = a.recordersOf(ctx, entry); err != nil {
		return c, err
	}
	return c, a.cardRepeats(ctx, &c, lineup)
}

// cardRepeats reads which recording that repeats takes the programme of a
// card, or else how it can be recorded again and again.
func (a *Admin) cardRepeats(ctx context.Context, c *programmeCard, lineup int64) error {
	repeats, err := a.store.RecordingRepeats(ctx, c.E.ID)
	if err != nil {
		return err
	}
	for _, r := range repeats {
		if !r.Takes(c.Programme, time.Local) {
			continue
		}
		c.Repeat = &cardRepeat{RecordingRepeat: r}
		acct, err := a.store.Account(ctx, r.AccountID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		c.Repeat.For = acct.Name
		return nil
	}
	ps, err := a.store.EntryProgrammes(ctx, lineup, c.E.ID, c.Now, c.Now.Add(seriesAhead))
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	series := "The whole series"
	if n := len(repeatOf(store.RepeatSeries, c.E.ID, "", c.Programme, c.Now).Showings(ps, nil, c.Now, time.Local)); n > 1 {
		series += fmt.Sprintf(" (%d in the guide)", n)
	}
	c.ToRepeat = []repeatChoice{{store.RepeatWeekly, "Every " + c.Start.Local().Weekday().String()}, {store.RepeatSeries, series}}
	return nil
}

// seriesAhead is how far ahead in the guide a series is counted, as far as
// the recorder looks.
const seriesAhead = 14 * 24 * time.Hour

// tvPage shows the TV guide of a playlist.
func (a *Admin) tvPage(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	a.showTVGuide(w, r, s, http.StatusOK, parseTVView(r.URL.Query(), a.now()), view{})
}

func (a *Admin) showTVGuide(w http.ResponseWriter, r *http.Request, s store.AdminSession, status int, gv tvView, v view) {
	d, err := a.tvData(r.Context(), gv, s.CSRFToken)
	if err == nil && gv.Entry != 0 {
		var c programmeCard
		switch c, err = a.programmeCard(r.Context(), gv, s.CSRFToken); {
		case err == nil:
			d.Open = &c
		case errors.Is(err, store.ErrNotFound):
			// The guide was read again since, and has another programme there.
			d.View, err = d.View.closed(), nil
			if v.Error == "" {
				v.Error = "That programme is no longer in the guide."
			}
		}
	}
	if err != nil {
		a.log.Error("cannot show the TV guide", "error", err)
		a.message(w, r, http.StatusInternalServerError, "Something went wrong", "The server's log says what.", &s)
		return
	}
	v.Title, v.Section, v.Session, v.Data = "TV guide · Channels", "channels", &s, d
	if d.Heading() != "All channels" {
		v.Title = d.Heading() + " · " + v.Title
	}
	a.render(w, r, status, "tvguide", v)
}

// programmePanel serves what the page says of a programme, for htmx to put
// into it.
func (a *Admin) programmePanel(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	gv := parseTVView(r.URL.Query(), a.now())
	c, err := a.programmeCard(r.Context(), gv, s.CSRFToken)
	if errors.Is(err, store.ErrNotFound) {
		a.notFound(w, r)
		return
	}
	if err != nil {
		a.log.Error("cannot show a programme", "error", err)
		http.Error(w, "Something went wrong; the server's log says what.", http.StatusInternalServerError)
		return
	}
	a.fragment(w, r, http.StatusOK, "tvguide", "programme-fragment", view{Session: &s, Data: &c})
}

// tvAction records the programme that is open in the guide, by itself or
// again and again, or calls that off.
func (a *Admin) tvAction(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	ctx, gv := r.Context(), parseTVView(backValues(r), a.now())
	var err error
	switch r.PathValue("action") {
	case "record":
		account, _, ok := formInt(r, "account")
		if !ok {
			err = errNoRecorder
			break
		}
		if kind := r.PostFormValue("repeat"); kind != "" {
			_, err = a.repeat(ctx, account, gv.Entry, gv.Start, kind)
		} else {
			_, err = a.schedule(ctx, account, gv.Entry, gv.Start)
		}
	case "norepeat":
		_, _, err = a.stopRepeat(ctx, r.PostFormValue("repeat"))
	case "calloff":
		_, err = a.cancelRecording(ctx, r.PostFormValue("recording"))
	default:
		http.NotFound(w, r)
		return
	}
	var bad *editError
	switch {
	case errors.As(err, &bad):
		a.showTVGuide(w, r, s, bad.status, gv, view{Error: bad.text})
	case err != nil:
		a.log.Error("cannot change a recording from the TV guide", "error", err)
		a.showTVGuide(w, r, s, http.StatusInternalServerError, gv, view{Error: "Something went wrong; the server's log says what."})
	case r.Header.Get("HX-Request") == "true":
		a.showTVGuide(w, r, s, http.StatusOK, gv, view{})
	default:
		http.Redirect(w, r, string(gv.URL()), http.StatusSeeOther)
	}
}
