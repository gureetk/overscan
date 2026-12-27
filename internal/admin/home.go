// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"overscan.gureet.ca/internal/artwork"
	"overscan.gureet.ca/internal/hub"
	"overscan.gureet.ca/internal/store"
)

// Home, the admin's first page (D189): what needs the administrator, what is
// on around the house along the hours, and what the sources bring.

const (
	// homeHalfHours is how much of the day Home's timeline shows, and
	// homeBefore how much of it is over at least.
	homeHalfHours = 7
	homeBefore    = 45 * time.Minute

	// shownWaiting is how many of the devices that wait to join have a row
	// each on Home; People lists them all.
	shownWaiting = 4
	// namedFailing is how many channels that do not start have a row each.
	namedFailing = 2

	// endsSoon is how long before a subscription ends Home says so (D189).
	endsSoon = 14 * 24 * time.Hour
	// recordingFailedFor is how long Home names a recording that failed.
	recordingFailedFor = 24 * time.Hour
)

// need is something that needs the administrator, as a row of Home.
type need struct {
	Title, Text string
	Bad         bool // something is broken or has ended
	Link, Open  string
	Main        bool // the link is the page's main button
	// Hide is what the row's second button hides until it plays again: a
	// channel, by its entry, or with HideAll every one that does not start.
	Hide     int64
	HideAll  bool
	HideBack string // the playlist that they are in, as a form names it
}

// homeData is what Home shows.
type homeData struct {
	Waiting  []deviceRow // the devices that wait to join, or ask to pair again
	Accounts []store.Account
	Needs    []need
	Line     timeline
	On       []onRow
	Sources  []homeSource
	Now      time.Time
}

// Count is how many things need the administrator.
func (d homeData) Count() int { return len(d.Waiting) + len(d.Needs) }

// Heading says how many things need the administrator.
func (d homeData) Heading() string {
	switch n := d.Count(); n {
	case 0:
		return "Nothing needs you"
	case 1:
		return "One thing needs you"
	default:
		return upperFirst(inWords(n)) + " things need you"
	}
}

// homeSource is a source as Home names it.
type homeSource struct {
	sourceRow
	Streams int // how many it runs now
}

// BringsText says when the source was read and what it brings.
func (s homeSource) BringsText() string {
	if !s.Enabled {
		return "Off"
	}
	if s.RefreshedAt.IsZero() {
		return "Not read yet"
	}
	var parts []string
	if !s.LibraryOnly() {
		parts = append(parts, count(s.Channels)+" "+plural(s.Channels, "channel"))
	}
	if n := s.Films.Titles; n > 0 {
		parts = append(parts, count(n)+" "+plural(n, "film"))
	}
	if n := s.Series.Titles; n > 0 {
		parts = append(parts, count(n)+" series")
	}
	text := "Read " + whenText(s.RefreshedAt, s.Now)
	if len(parts) > 0 {
		text += ", brings " + andList(parts)
	}
	return text
}

// StreamsText says how many streams the source runs now, of those that it
// may.
func (s homeSource) StreamsText() string {
	limit := s.StreamLimit()
	switch {
	case !s.Enabled:
		return ""
	case limit > 0:
		return fmt.Sprintf("%d of %d %s in use", s.Streams, limit, plural(limit, "stream"))
	case s.Streams > 0:
		return fmt.Sprintf("%d %s in use", s.Streams, plural(s.Streams, "stream"))
	}
	return ""
}

// Trouble reports whether the source is on but cannot be read as it is: its
// address cannot be read, there is none, or the last read failed.
func (s homeSource) Trouble() bool {
	return s.Enabled && (s.AddressLocked() || s.AddressMissing() || s.RefreshError != "")
}

// TroubleText says what is wrong with the source in a few words, "" if
// nothing is.
func (s homeSource) TroubleText() string {
	switch {
	case !s.Trouble():
		return ""
	case s.AddressLocked() || s.AddressMissing():
		return "Needs its address"
	case s.LibraryOnly():
		return "Its last check failed"
	}
	return "Its last read failed"
}

// Ended reports whether the source's subscription has ended, as its server
// said: it has expired, or the server has turned it off.
func (r sourceRow) Ended() bool {
	a := r.Account
	return a.Status != "" && !strings.EqualFold(a.Status, "active") || !a.ExpiresAt.IsZero() && !a.ExpiresAt.After(r.Now)
}

// EndsText says when the source's subscription ends, once that is near, or
// that it has; "" otherwise.
func (r sourceRow) EndsText() string {
	a := r.Account
	switch {
	case !r.Enabled:
		return ""
	case r.Ended() && (a.Status == "" || strings.EqualFold(a.Status, "active") || strings.EqualFold(a.Status, "expired")):
		return "The subscription has ended"
	case r.Ended():
		return "The server says that the subscription is " + strings.ToLower(a.Status)
	case a.ExpiresAt.IsZero() || a.ExpiresAt.Sub(r.Now) > endsSoon:
		return ""
	}
	switch n := daysBetween(r.Now.Local(), a.ExpiresAt.Local()); n {
	case 0:
		return "The subscription ends today"
	case 1:
		return "The subscription ends tomorrow"
	default:
		return fmt.Sprintf("The subscription ends in %d days", n)
	}
}

func (a *Admin) homeData(ctx context.Context) (homeData, error) {
	d := homeData{Now: a.now()}
	d.Line = newTimeline(d.Now.Add(-homeBefore), d.Now, homeHalfHours)
	devices, err := a.store.Devices(ctx)
	if err != nil {
		return d, err
	}
	for _, dev := range devices {
		if dev.State == store.DevicePending || dev.PairingCode != "" {
			d.Waiting = append(d.Waiting, deviceRow{Device: dev, Now: d.Now})
		}
	}
	if d.Accounts, err = a.store.Accounts(ctx); err != nil {
		return d, err
	}
	if d.Sources, err = a.homeSources(ctx, d.Now); err != nil {
		return d, err
	}
	if d.Needs, err = a.needs(ctx, d); err != nil {
		return d, err
	}
	// Those that wait longest come last, and the rest are on People.
	slices.SortStableFunc(d.Waiting, func(a, b deviceRow) int { return b.LastSeen.Compare(a.LastSeen) })
	if n := len(d.Waiting) - shownWaiting; n > 0 {
		d.Waiting = d.Waiting[:shownWaiting]
		d.Needs = append([]need{{Title: fmt.Sprintf("%s more %s to join", upperFirst(inWords(n)), map[bool]string{true: "device wants", false: "devices want"}[n == 1]),
			Text: "They have waited longer.", Link: peopleView{Page: pageAdd}.URL(), Open: "See them"}}, d.Needs...)
	}
	d.On, err = a.onNow(ctx, d.Line, devices, d.Accounts)
	return d, err
}

func (a *Admin) homeSources(ctx context.Context, now time.Time) ([]homeSource, error) {
	srcs, err := a.store.Sources(ctx)
	if err != nil {
		return nil, err
	}
	reads, err := a.libraryReads(ctx)
	if err != nil {
		return nil, err
	}
	var streams map[int64]int
	if a.streams != nil {
		streams = a.streams.Connections()
	}
	out := make([]homeSource, 0, len(srcs))
	for _, src := range srcs {
		out = append(out, homeSource{sourceRow: sourceRow{Source: src, Now: now, Films: reads[src.ID][store.KindMovie],
			Series: reads[src.ID][store.KindSeries]}, Streams: streams[src.ID]})
	}
	return out, nil
}

// needs lists what needs the administrator, but for the devices that wait to
// join: what stops people watching first.
func (a *Admin) needs(ctx context.Context, d homeData) ([]need, error) {
	var out []need
	if len(d.Sources) == 0 {
		out = append(out, need{Title: "Add a source", Text: "A playlist or an Xtream server: Overscan has no channels until it reads one.",
			Link: newSourcePath, Open: "Add a source", Main: true})
	}
	for _, acct := range d.Accounts {
		if acct.ID == householdAccount && acct.Ended(d.Now) {
			out = append(out, need{Title: "The household's account has ended", Bad: true,
				Text: "Its end date was " + lastDay(acct.ExpiresAt, time.Local).Format("2 January 2006") +
					". Its boxes play nothing, and its TV apps are refused, until it has a later end date or none.",
				Link: accountPath(householdAccount), Open: "Change its end"})
		}
	}
	for _, s := range d.Sources {
		if n, ok := s.need(); ok {
			out = append(out, n)
		}
	}
	failing, err := a.failingNeeds(ctx, d.Now)
	if err != nil {
		return nil, err
	}
	out = append(out, failing...)
	recordings, err := a.recordingNeeds(ctx, d.Now)
	if err != nil {
		return nil, err
	}
	out = append(out, recordings...)
	out = append(out, a.backupNeeds(d.Now)...)
	guides, err := a.guideNeed(ctx, d.Now)
	if err != nil {
		return nil, err
	}
	out = append(out, guides...)
	set, err := a.settingNeeds(ctx)
	return append(out, set...), err
}

// need is the row of a source that cannot be read as it is, or whose
// subscription ends; ok is false for one with neither.
func (s homeSource) need() (n need, ok bool) {
	n = need{Bad: true, Link: sourcePath(s.ID), Open: "See the source"}
	switch {
	case s.Trouble() && s.AddressLocked():
		n.Title, n.Text = "Enter the address of "+s.Name+" again", "It was saved with another key file, so Overscan cannot read it."
	case s.Trouble() && s.AddressMissing():
		n.Title, n.Text = s.Name+" has no address", "Overscan reads it once it has one."
	case s.EndsText() != "" && (s.RefreshError == "" || s.Ended()):
		n.Title = s.Name + ": " + strings.ToLower(s.EndsText()[:1]) + s.EndsText()[1:]
		n.Text = "Its " + strings.TrimPrefix(s.What(), "its ") + " stop with it."
		if at := s.Account.ExpiresAt; at.After(s.Now) {
			n.Text = "On " + at.Local().Format("2 January 2006") + ", as its server says. " + n.Text
		}
	case s.Trouble() && s.LibraryOnly():
		n.Title, n.Text = "The last check of "+s.Name+" failed", s.RefreshError+". TVs may not reach its films and series until it can be read again."
	case s.Trouble():
		n.Title, n.Text = "The last read of "+s.Name+" failed", s.RefreshError+". TVs still see the channels from the read before."
	default:
		return n, false
	}
	return n, true
}

// failingNeeds names the channels that do not start, in the household's
// playlist or else the first that has some, but for those hidden until they
// play again (D138): one by one while they are few.
func (a *Admin) failingNeeds(ctx context.Context, now time.Time) ([]need, error) {
	lineups, err := a.store.Lineups(ctx)
	if err != nil {
		return nil, err
	}
	home, err := a.lineupID(ctx)
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(lineups, func(a, b store.LineupInfo) int {
		return map[bool]int{true: 1}[b.ID == home] - map[bool]int{true: 1}[a.ID == home]
	})
	for _, l := range lineups {
		found, _, err := a.store.LineupEntries(ctx, l.ID, store.EntryQuery{List: store.EntriesFailing, Limit: maxFailing})
		if err != nil {
			return nil, err
		}
		found = slices.DeleteFunc(found, func(e store.LineupEntry) bool { return e.Health.Held })
		if len(found) == 0 {
			continue
		}
		lv := lineupView{Lineup: l.ID, Show: store.EntriesFailing, Page: 1}
		link := string(lv.URL(0))
		back := "lineup=" + strconv.FormatInt(l.ID, 10)
		if len(found) > namedFailing {
			var names []string
			for _, e := range found {
				names = append(names, e.Name)
			}
			return []need{{Title: upperFirst(inWords(len(found))) + " channels do not start", Bad: true, Text: shortList(names, 3) + ".",
				Link: link, Open: "Look at them", HideAll: true, HideBack: back}}, nil
		}
		var out []need
		for _, e := range found {
			row := entryRow{E: e, Now: now}
			text := row.FailedText() + "."
			if !e.Health.PlayedAt.IsZero() {
				text += " " + row.PlayedText() + "."
			}
			out = append(out, need{Title: e.Name + " does not start", Bad: true, Text: text, Link: link, Open: "Look at it", Hide: e.ID, HideBack: back})
		}
		return out, nil
	}
	return nil, nil
}

// recordingNeeds names the recordings that failed in the last day, and says
// when recordings have no room left.
func (a *Admin) recordingNeeds(ctx context.Context, now time.Time) ([]need, error) {
	limit, err := a.store.RecordingsCap(ctx)
	if err != nil || limit == 0 || a.recorder == nil {
		return nil, err
	}
	var out []need
	stuck, err := a.recordingsStuck(ctx, limit, a.recorder.Used(), now)
	if err != nil {
		return nil, err
	}
	if stuck {
		out = append(out, need{Title: "The recordings take all their room", Text: "Delete some, or give them more, before the next one starts.",
			Link: "/admin/recordings", Open: "See the recordings"})
	}
	recs, err := a.store.RecentRecordings(ctx, shownRecordings)
	if err != nil {
		return nil, err
	}
	for _, rec := range recs {
		if rec.State != store.RecordingFailed || now.Sub(rec.Stop) > recordingFailedFor {
			continue
		}
		row := recordingRow{Recording: rec, now: now}
		title := "The recording of " + rec.Title + " failed"
		if rec.File != "" {
			title = "The recording of " + rec.Title + " was cut short"
		}
		out = append(out, need{Title: title, Text: row.Day() + " " + row.From() + " on " + rec.Channel + ": " + strings.TrimSuffix(rec.Error, ".") + ".",
			Link: "/admin/recordings", Open: "See the recordings"})
	}
	return out, nil
}

// guideHint is how many channels of a playlist have no guide but a likely
// match, as last worked out: matching every one of them is too much work for
// a page that asks again every 15 seconds.
type guideHint struct {
	lineup           int64
	without, matches int
	at               time.Time
}

const (
	guideHintFor = 10 * time.Minute
	guideHintMax = 200 // channels looked at
)

// guideNeed says that channels have no guide while a guide has a likely
// match for them. Those without one are listed on Channels only, since
// nothing can be done for them here.
func (a *Admin) guideNeed(ctx context.Context, now time.Time) ([]need, error) {
	if a.guides == nil {
		return nil, nil
	}
	lineup, err := a.lineupID(ctx)
	if err != nil {
		return nil, err
	}
	entries, without, err := a.store.LineupEntries(ctx, lineup, store.EntryQuery{List: store.EntriesNoGuide, Limit: guideHintMax})
	if err != nil || without == 0 {
		return nil, err
	}
	a.hintMu.Lock()
	h := a.hint
	a.hintMu.Unlock()
	if h.lineup != lineup || h.without != without || now.Sub(h.at) > guideHintFor || now.Before(h.at) {
		gs := make([]store.ChannelGuide, len(entries))
		for i, e := range entries {
			if gs[i], err = a.store.ChannelGuideOf(ctx, e.ChannelID); err != nil {
				return nil, err
			}
		}
		found, err := a.suggestions(ctx, gs, 1)
		if err != nil {
			return nil, err
		}
		h = guideHint{lineup: lineup, without: without, at: now}
		for _, options := range found {
			if len(options) > 0 {
				h.matches++
			}
		}
		a.hintMu.Lock()
		a.hint = h
		a.hintMu.Unlock()
	}
	if h.matches == 0 {
		return nil, nil
	}
	n := need{Title: upperFirst(inWords(without)) + " channels have no guide",
		Text: upperFirst(inWords(h.matches)) + " of them have a likely match in a guide that you have.",
		Link: string(lineupView{Lineup: lineup, Page: 1}.ListURL(store.EntriesNoGuide)), Open: "Look at the matches"}
	switch {
	case without == 1:
		n.Title, n.Text = entries[0].Name+" has no guide", "It has a likely match in a guide that you have."
	case h.matches == 1:
		n.Text = "One of them has a likely match in a guide that you have."
	}
	return []need{n}, nil
}

// backupNeeds says that the last scheduled backup failed, or that a backup
// was not put back (D198).
func (a *Admin) backupNeeds(now time.Time) []need {
	if a.copies == nil {
		return nil
	}
	var out []need
	if at, err := a.copies.Failed(); err != nil {
		out = append(out, need{Title: "Overscan could not back itself up", Bad: true, Text: whenText(at, now) + ": " + backupTrouble(err),
			Link: backupsPath, Open: "See the backups"})
	}
	if res := a.copies.Restored(); res != nil && res.Err != nil {
		out = append(out, need{Title: "The backup was not put back", Bad: true, Text: "It could not be opened, so everything is as it was before.",
			Link: backupsPath, Open: "See the backups"})
	}
	return out
}

// settingNeeds says which settings do nothing as things are: locks without a
// PIN, and repairs without ffmpeg.
func (a *Admin) settingNeeds(ctx context.Context) ([]need, error) {
	var out []need
	locks, err := a.lockCount(ctx)
	if err != nil {
		return nil, err
	}
	set, err := a.pinSet(ctx)
	if err != nil {
		return nil, err
	}
	if locks > 0 && !set {
		title := "The locks do nothing yet"
		if locks == 1 {
			title = "The lock does nothing yet"
		}
		out = append(out, need{Title: title, Text: "There is no PIN, so TVs play locked channels without one.", Link: "/admin/settings/parental", Open: "Set a PIN"})
	}
	repair, err := a.store.RepairDefault(ctx)
	if err != nil {
		return nil, err
	}
	if repair && !a.canRepair() {
		out = append(out, need{Title: "Every channel is to be repaired, but there is no ffmpeg",
			Text: "Streams play as they are until ffmpeg is installed on the server and Overscan restarts.", Link: "/admin/settings/playback", Open: "See Playback"})
	}
	return out, nil
}

// nothingOn stands for the programme of a channel whose guide has none.
const nothingOn = "Nothing in its guide"

// onRow is something that plays or records, or is about to, as Home shows
// it.
type onRow struct {
	Who, For string // the TV or the player, and whose it is
	Number   int    // the channel's number, 0 for none
	Name     string // the channel, the film or the episode
	Film     bool   // it is a film or an episode
	Logo     string // where the page finds the channel's logo
	How      string // where it comes from, and what is done to it
	Warn     string // what is wrong with how it plays
	Waits    bool   // no player takes it at the moment
	Facts    []string
	Shows    []show
	On       string // what is on, for the narrow screens that show no timeline
	Until    string
	Part     int // how much of it is over, in hundredths; -1 if not known
	Stream   string
	Device   int64     // the device that plays it, 0 for none
	Player   bool      // a TV app plays it, with a login or links
	Account  int64     // whose it is
	Since    time.Time // when it began to play
	Changed  string    // what this server does to it: "converted"
	Record   int64     // the recording, 0 for a stream
	Begun    bool      // the recording has
}

// Key names the row, for what the page keeps open.
func (r onRow) Key() string {
	if r.Record != 0 {
		return "recording-" + strconv.FormatInt(r.Record, 10)
	}
	return "stream-" + r.Stream
}

// Playing names what plays, for a list of devices: the programme, or the film
// or channel.
func (r onRow) Playing() string {
	if r.Film || r.On == "" || r.On == nothingOn {
		return r.Name
	}
	return r.On
}

// PlayingNote says where it plays, since when, and what is done to it.
func (r onRow) PlayingNote() string {
	text := "Since " + clockText(r.Since)
	if r.Playing() != r.Name {
		text = r.Name + ", since " + clockText(r.Since)
	}
	if r.Changed != "" {
		text += ", " + r.Changed
	}
	return text
}

// Current sets what the row says is on now, from its shows.
func (r *onRow) current(now time.Time, start, stop time.Time, title string) {
	r.On, r.Until, r.Part = title, clockText(stop), playedPart(store.Programme{Start: start, Stop: stop}, now)
}

// onNow lists what plays, oldest first, then the recordings under way and
// those that start within the timeline.
func (a *Admin) onNow(ctx context.Context, line timeline, devices []store.Device, accounts []store.Account) ([]onRow, error) {
	lineupOf := map[int64]int64{}
	names := map[int64]string{}
	for _, acct := range accounts {
		lineupOf[acct.ID], names[acct.ID] = acct.LineupID, acct.Name
	}
	home := lineupOf[householdAccount]
	streams, err := a.streamRowsOf(ctx, devices, home)
	if err != nil {
		return nil, err
	}
	profileOf := map[int64]int64{}
	for _, dev := range devices {
		profileOf[dev.ID] = dev.ProfileID
	}
	recs, err := a.store.Recordings(ctx, shownRecordings, store.RecordingScheduled, store.RecordingRecording)
	if err != nil {
		return nil, err
	}
	var out []onRow
	for _, s := range streams {
		if s.DeviceID < 0 && slices.ContainsFunc(recs, func(r store.Recording) bool { return r.ID == -s.DeviceID }) {
			continue // the recording's own row says it
		}
		row := onRow{Who: upperFirst(s.Device), For: s.Account, Number: s.Number, Name: s.Channel, Part: -1, How: s.howText(), Warn: s.warnText(),
			Waits: !s.Playing, Facts: s.facts(), Stream: s.ID, Account: s.AccountID, Player: s.Player != "", Since: s.Started}
		if s.DeviceID > 0 && !row.Player {
			row.Device = s.DeviceID
		}
		if s.Transcoded || s.Converted {
			row.Changed = "converted"
		}
		if row.For == "" {
			row.For = s.Model
		}
		if s.DeviceID < 0 {
			row.Stream = "" // which stops with its recording
		}
		switch s.Kind {
		case hub.PlaysMovie, hub.PlaysEpisode:
			row.Film = true
			if err := a.filmRow(ctx, &row, line, s, profileOf[s.DeviceID]); err != nil {
				return nil, err
			}
		default:
			in, ok := lineupOf[s.AccountID]
			if !ok {
				in = home
			}
			if err := a.channelRow(ctx, &row, line, s, in); err != nil {
				return nil, err
			}
		}
		out = append(out, row)
	}
	label := map[int64]string{}
	for _, dev := range devices {
		if label[dev.ID] = dev.Label; dev.Label == "" {
			label[dev.ID] = dev.MAC
		}
	}
	for _, rec := range recs {
		r := recordingRow{Recording: rec, now: line.Now}
		s, ok := line.place(rec.Start, rec.Stop, rec.Title)
		if !ok && !r.Now() {
			continue
		}
		row := onRow{Who: "Recording", For: names[rec.AccountID], Name: rec.Channel, How: r.Soon(), Part: -1, Record: rec.ID, Begun: r.Now()}
		if l := label[rec.DeviceID]; l != "" {
			row.For = "For " + l
		}
		if s.On = r.Now(); s.On {
			row.current(line.Now, rec.Start, rec.Stop, rec.Title)
		} else {
			row.On, row.Until = rec.Title, clockText(rec.Start)
			s.When = clockText(rec.Start) + " to " + clockText(rec.Stop)
		}
		if ok {
			row.Shows = []show{s}
		}
		in, ok := lineupOf[rec.AccountID]
		if !ok {
			in = home
		}
		if err := a.entryInfo(ctx, &row, in, rec.EntryID); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, nil
}

// entryInfo fills in the number and the logo of the channel that a row
// shows, if its lineup still has it.
func (a *Admin) entryInfo(ctx context.Context, row *onRow, lineup, entry int64) error {
	e, err := a.store.LineupEntry(ctx, lineup, entry)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	row.Number, row.Logo = e.Number, artwork.AdminLogoPath(e.ID, e.Logo)
	return nil
}

// channelRow fills in the row of a channel: what its guide has on along the
// timeline, or the past programme that plays.
func (a *Admin) channelRow(ctx context.Context, row *onRow, line timeline, s streamRow, lineup int64) error {
	if err := a.entryInfo(ctx, row, lineup, s.EntryID); err != nil {
		return err
	}
	from, to := line.Start, line.End()
	if s.Kind == hub.PlaysArchive {
		from, to = s.Aired, s.Aired.Add(time.Minute)
	}
	ps, err := a.store.EntryProgrammes(ctx, lineup, s.EntryID, from, to)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if s.Kind == hub.PlaysArchive {
		title := s.Programme
		if title == "" {
			title = "A past programme"
		}
		stop := s.Started
		if len(ps) > 0 {
			stop = s.Started.Add(ps[0].Stop.Sub(ps[0].Start))
		}
		row.since(line, s.Started, stop, title)
		return nil
	}
	row.Shows = line.programmes(ps)
	for _, p := range ps {
		if !p.Start.After(line.Now) && p.Stop.After(line.Now) {
			row.current(line.Now, p.Start, p.Stop, p.Title)
			return nil
		}
	}
	title := nothingOn
	if s.Programme != "" {
		title = s.Programme // what a channel of the household's own plays
	}
	row.On = title
	if len(row.Shows) == 0 {
		row.since(line, s.Started, s.Started, title)
	}
	return nil
}

// since shows something that began to play at start and ends at stop, or at
// a time that is not known if stop is over.
func (row *onRow) since(line timeline, start, stop time.Time, title string) {
	if stop.After(line.Now) {
		if s, ok := line.place(start, stop, title); ok {
			s.When = lengthText(stop.Sub(line.Now)) + " left"
			row.Shows = []show{s}
		}
		row.current(line.Now, start, stop, title)
		return
	}
	row.On = title
	s, ok := line.place(start, line.Now, title)
	if !ok {
		s = show{At: line.NowAt(), For: 1, Title: title}
	}
	s.On, s.Open, s.When = true, true, "since "+clockText(start)
	row.Shows = []show{s}
}

// filmRow fills in the row of a film or an episode: how much of it is left,
// from how far the box said that it was.
func (a *Admin) filmRow(ctx context.Context, row *onRow, line timeline, s streamRow, profile int64) error {
	kind := store.KindMovie
	if s.Kind == hub.PlaysEpisode {
		kind = store.KindEpisode
	}
	w, err := a.store.ItemProgressOf(ctx, profile, kind, s.ItemID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	// It is as far as the box last said, and on from then; or from where it
	// was left before this stream began.
	from := s.Started
	if w.At.After(from) {
		from = w.At
	}
	start := from.Add(-time.Duration(w.Position) * time.Second)
	stop := start.Add(time.Duration(w.Duration) * time.Second)
	if !stop.After(line.Now) {
		start, stop = s.Started, s.Started // how long it is is not known
	}
	row.since(line, start, stop, s.Channel)
	return nil
}

// howText says where a stream comes from and what this server does to it, in
// a few words.
func (r streamRow) howText() string {
	var text string
	switch {
	case r.Kind == hub.PlaysMovie:
		text = "Film, from " + r.Source
	case r.Kind == hub.PlaysEpisode:
		text = "Episode, from " + r.Source
	case r.Kind == hub.PlaysArchive:
		text = "From " + r.Source + "'s archive, on " + dayText(r.Aired, r.Now) + " at " + clockText(r.Aired)
	case r.Own:
		text = "Made here"
	default:
		text = "From " + r.Source
	}
	switch {
	case r.Transcoded || r.Converted:
		text += ", converted"
	case r.Repaired:
		text += ", repaired"
	}
	return text
}

// warnText says what is wrong with how a stream plays, or "".
func (r streamRow) warnText() string {
	switch {
	case r.Behind:
		return "It is converted too slowly, and stutters"
	case !r.Playing:
		return "Waiting for the player to come back"
	}
	return ""
}

// facts says what else is known of a stream.
func (r streamRow) facts() []string {
	var out []string
	if r.Account != "" && r.Model != "" {
		out = append(out, r.Model)
	}
	if r.Details != "" {
		out = append(out, r.Details)
	}
	switch {
	case r.Transcoded && r.TranscodedBy == hub.TranscodedBySource:
		out = append(out, "Its source's server converts the picture, which the box cannot play")
	case r.Transcoded && r.Profile != "":
		text := "Converted with " + r.Profile
		if r.Graphics {
			text += " on this server's graphics"
		}
		if s := r.SpeedText(); s != "" {
			text += ", at " + s + " the speed it plays at"
		}
		out = append(out, text)
		if r.Behind {
			out = append(out, "A profile with a smaller size or fewer pictures a second would help")
		}
	case r.Transcoded:
		out = append(out, "This server converts the picture, which the box cannot play")
	case r.Converted:
		out = append(out, "This server converts what the box cannot play")
	}
	if r.Repaired {
		out = append(out, "Repaired: this server rebuilds its timestamps")
	}
	if r.HLS {
		out = append(out, "Its source sends it as HLS")
	}
	if r.Cut {
		out = append(out, "The player gets it as HLS, which this server cuts from the channel's one stream")
	}
	if r.Shared {
		out = append(out, "Every screen on this channel shares one connection to its source")
	}
	if r.Timeshift {
		out = append(out, "It plays through a buffer on this server, so that the box can pause it")
	}
	return append(out, "Started "+r.Since()+", "+r.Received()+" sent")
}

// inWords writes a small number as a word, and any other in figures.
func inWords(n int) string {
	words := []string{"no", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten"}
	if n >= 0 && n < len(words) {
		return words[n]
	}
	return count(n)
}

// upperFirst writes a text's first letter as a capital.
func upperFirst(s string) string {
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// home is the admin's first page.
func (a *Admin) home(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	a.showHome(w, r, s, http.StatusOK, view{})
}

// showHome renders Home with v's alerts.
// On a new server, the first steps are there instead (D200).
func (a *Admin) showHome(w http.ResponseWriter, r *http.Request, s store.AdminSession, status int, v view) {
	if shown, err := a.showFirstSteps(w, r, s, status, nil, v); err != nil {
		a.homeFailed(w, r, s, err)
		return
	} else if shown {
		return
	}
	// Whatever playlist a form was about, Home is about the household's.
	d, err := a.homeData(context.WithValue(r.Context(), lineupKey{}, int64(0)))
	if err != nil {
		a.homeFailed(w, r, s, err)
		return
	}
	v.Title, v.Section, v.Session, v.Data = "Home", "home", &s, d
	a.render(w, r, status, "home", v)
}

func (a *Admin) homeFailed(w http.ResponseWriter, r *http.Request, s store.AdminSession, err error) {
	a.log.Error("cannot show the admin's first page", "error", err)
	a.message(w, r, http.StatusInternalServerError, "Something went wrong", "The server's log says what.", &s)
}

// fromHome reports whether a form is one of Home's, which answers with Home.
func fromHome(r *http.Request) bool { return r.PostFormValue("from") == "home" }

// homeDone answers an action taken on Home, such as letting a box in: Home
// again with what happened, or for a plain form, a move back to it.
func (a *Admin) homeDone(w http.ResponseWriter, r *http.Request, s store.AdminSession, err error, notice string) {
	var badDevice *deviceError
	var bad *editError
	switch {
	case errors.As(err, &badDevice):
		a.showHome(w, r, s, badDevice.status, view{Error: pageText(badDevice)})
	case errors.As(err, &bad):
		a.showHome(w, r, s, bad.status, view{Error: bad.text})
	case err != nil:
		a.log.Error("cannot do what Home asked for", "error", err)
		a.showHome(w, r, s, http.StatusInternalServerError, view{Error: "Something went wrong; the server's log says what."})
	case r.Header.Get("HX-Request") == "true":
		a.showHome(w, r, s, http.StatusOK, view{Notice: notice})
	default:
		http.Redirect(w, r, "/admin/", http.StatusSeeOther)
	}
}
