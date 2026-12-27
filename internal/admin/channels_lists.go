// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"overscan.gureet.ca/internal/logopack"
	"overscan.gureet.ca/internal/store"
)

// The lists of what to sort out (D188): the channels that do not start, to
// hide until they play; those with no guide and with no logo, each with what
// its name comes close to, to take one by one or all at once; and, for every
// list, what each channel shows now and the one word that says what is the
// matter with it.

// rowState is what a row says of its channel in a word.
type rowState struct {
	Text string
	Why  string // the same at length, "" if the word says it all
	Bad  bool   // it says that something is wrong
}

// State is the first of what is the matter with the channel, or special
// about it; no text for a channel that is as it should be. The panel has the
// rest.
func (r entryRow) State() rowState {
	e := r.E
	switch {
	case e.LeftOut:
		return rowState{Text: "Left out", Why: "Its source no longer brings its category. Overscan keeps it, with what you changed, for a week in case you tick the category again."}
	case e.Missing:
		return rowState{Text: "Gone", Why: "Its source no longer lists it. Overscan keeps it, with what you changed, for a week in case it comes back."}
	case e.Health.Held:
		return rowState{Text: "Not starting", Why: r.FailedText() + ". Hidden until it plays again.", Bad: true}
	case !e.Hidden && e.Health.Failing():
		return rowState{Text: "Not starting", Why: r.FailedText(), Bad: true}
	case e.Hidden && e.Visibility == store.AsGroup && e.MergedInto != "":
		return rowState{Text: "Copy", Why: "A copy of " + e.MergedInto + ", which plays it when its own stream does not start."}
	case e.Hidden && e.Visibility == store.AsGroup && !e.RuleHidden:
		return rowState{Text: "Hidden", Why: "Hidden with its category."}
	case e.Hidden:
		return rowState{Text: "Hidden"}
	case e.Number == 0:
		return rowState{Text: "No number"}
	case e.Locked || e.GroupLocked: // before the next two, which have lists of their own
		return rowState{Text: "Locked", Why: "It needs the PIN to play."}
	case r.Lacks.Guide:
		return rowState{Text: "No guide"}
	case r.Lacks.Logo:
		return rowState{Text: "No logo"}
	case e.Radio:
		return rowState{Text: "Radio", Why: "TVs play it on their Radio screen."}
	}
	return rowState{}
}

// Until says when what the channel shows now ends.
func (r entryRow) Until() string { return clockText(r.OnNow.Stop) }

// Played is how much of what the channel shows now is over, in hundredths.
func (r entryRow) Played() int {
	return playedPart(r.OnNow, r.Now)
}

func playedPart(p store.Programme, now time.Time) int {
	length := p.Stop.Sub(p.Start)
	if length <= 0 {
		return 0
	}
	return max(0, min(100, int(now.Sub(p.Start)*100/length)))
}

// NowText says what is on now, and NextText what comes after it, for the
// panel; "" if nothing is.
func (r entryRow) NowText() string {
	if len(r.Programmes) == 0 || r.Programmes[0].Start.After(r.Now) {
		return ""
	}
	return r.Programmes[0].Title + ", until " + clockText(r.Programmes[0].Stop)
}

// NextText: see NowText.
func (r entryRow) NextText() string {
	for _, p := range r.Programmes {
		if p.Start.After(r.Now) {
			return p.Title + " " + whenText(p.Start, r.Now)
		}
	}
	return ""
}

// whenText says when a programme starts, such as "at 21:00" today, or
// "tomorrow at 06:00".
func whenText(t, now time.Time) string {
	switch day := dayText(t, now); day {
	case "Today", "Tonight":
		return "at " + clockText(t)
	case "Tomorrow", "Yesterday":
		return strings.ToLower(day) + " at " + clockText(t)
	default:
		return "on " + day + " at " + clockText(t)
	}
}

// PlayedText says when the channel's stream last played.
func (r entryRow) PlayedText() string {
	if r.E.Health.PlayedAt.IsZero() {
		return "Not seen playing"
	}
	return "Last played " + ago(r.E.Health.PlayedAt, r.Now)
}

// matchRow is a channel that lacks a guide or a logo, with what it could
// take.
type matchRow struct {
	Row   entryRow
	Name  string // the likely match, "" if nothing comes close
	Where string // where it is from, and what makes it likely
	Shows string // what it would show, of a guide
	Logo  string // where the page finds the picture, of a logo
	Pick  string // the match as the form names it: the entry, "=" and the choice
	// ChooseURL is the page that chooses another by hand.
	ChooseURL string
}

// MatchCount counts the channels on the page that have a likely match.
func (d lineupData) MatchCount() int {
	n := 0
	for _, m := range d.Matches {
		if m.Pick != "" {
			n++
		}
	}
	return n
}

// findMatches looks for what the channels on the page could take, if the
// page lists those with no guide or with no logo.
func (a *Admin) findMatches(ctx context.Context, d *lineupData) error {
	switch d.View.Show {
	case store.EntriesNoGuide:
		return a.findGuides(ctx, d)
	case store.EntriesNoLogo:
		return a.findLogos(ctx, d)
	}
	return nil
}

func (a *Admin) findGuides(ctx context.Context, d *lineupData) error {
	d.CanMatch = a.guides != nil
	gs := make([]store.ChannelGuide, len(d.Entries))
	var err error
	for i, e := range d.Entries {
		if gs[i], err = a.store.ChannelGuideOf(ctx, e.ChannelID); err != nil {
			return err
		}
	}
	close, err := a.suggestions(ctx, gs, 1)
	if err != nil {
		return err
	}
	for i, e := range d.Entries {
		m := matchRow{Row: d.Row(e)}
		m.ChooseURL = "/admin/guides/channels/" + strconv.FormatInt(e.ChannelID, 10) + "?" + d.View.backQuery()
		if found := close[gs[i].ChannelID]; len(found) > 0 {
			o := optionRow{Option: found[0]}
			m.Name, m.Where = o.Name(), o.Where()+", by its name"
			if o.ChannelID != 0 {
				m.Where = o.Source + "'s own guide, by its name"
			}
			m.Pick = strconv.FormatInt(e.ID, 10) + "=" + o.Value()
			if o.Programmes, err = a.optionNowNext(ctx, found[0], d.Now); err != nil {
				return err
			}
			m.Shows = wouldShow(o, d.Now)
		}
		d.Matches = append(d.Matches, m)
	}
	return nil
}

// wouldShow says what a channel would show with a guide's option.
func wouldShow(o optionRow, now time.Time) string {
	switch {
	case o.Waits():
		return "Its programmes, once Overscan has read them"
	case len(o.Programmes) == 0:
		return "Nothing in the next hours"
	case o.Programmes[0].Start.After(now):
		text := whenText(o.Programmes[0].Start, now)
		return strings.ToUpper(text[:1]) + text[1:] + ": " + o.Programmes[0].Title
	}
	return "Now: " + o.Programmes[0].Title
}

func (a *Admin) findLogos(ctx context.Context, d *lineupData) error {
	var err error
	if d.CanMatch, err = a.packsOn(ctx); err != nil {
		return err
	}
	cs := make([]store.LogoChannel, len(d.Entries))
	for i, e := range d.Entries {
		if cs[i], err = a.store.LogoChannel(ctx, e.ID); err != nil {
			return err
		}
	}
	close := map[int64][]logopack.Choice{}
	if d.CanMatch {
		if close, err = a.closeLogos(ctx, cs, 1); err != nil {
			return err
		}
	}
	for i, e := range d.Entries {
		m := matchRow{Row: d.Row(e)}
		if d.CanMatch {
			m.ChooseURL = logoChannelRow{C: cs[i]}.ChooseURL() + "?" + d.View.backQuery()
		}
		if rows := logoRows(close[e.ChannelID], ""); len(rows) > 0 {
			m.Name, m.Where, m.Logo = rows[0].Name(), rows[0].Where(), rows[0].PictureURL()
			m.Pick = strconv.FormatInt(e.ID, 10) + "=" + rows[0].Address()
		}
		d.Matches = append(d.Matches, m)
	}
	return nil
}

// matchesForm gives channels the guides, or the logos, that they were
// matched with: one, or all of those on the page.
func (a *Admin) matchesForm(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	ctx := r.Context()
	if err := r.ParseForm(); err != nil || len(r.PostForm["pick"]) == 0 || len(r.PostForm["pick"]) > pageEntries {
		a.lineupDone(w, r, s, badEdit(http.StatusBadRequest, "bad_form", "Choose a match to use."), "", 0)
		return
	}
	lineup, err := a.lineupID(ctx)
	if err != nil {
		a.lineupDone(w, r, s, err, "", 0)
		return
	}
	var done string
	for _, pick := range r.PostForm["pick"] {
		if done, err = a.useMatch(ctx, lineup, pick); err != nil {
			break
		}
	}
	if n := len(r.PostForm["pick"]); n > 1 {
		done = fmt.Sprintf("Used %d matches.", n)
	}
	a.lineupDone(w, r, s, err, done, 0)
}

// useMatch gives a channel of the lineup the guide or the logo that a pick
// of matchesForm names, and says what that did.
func (a *Admin) useMatch(ctx context.Context, lineup int64, pick string) (string, error) {
	entry, choice, ok := strings.Cut(pick, "=")
	id, err := strconv.ParseInt(entry, 10, 64)
	if !ok || err != nil {
		return "", badEdit(http.StatusBadRequest, "bad_form", "Choose a match to use.")
	}
	e, err := a.store.LineupEntry(ctx, lineup, id)
	if err != nil {
		return "", lineupStoreError(err, "channel")
	}
	if store.IsPackPicture(choice) {
		logo, done, err := a.chosenLogo(ctx, choice)
		if err != nil {
			return "", err
		}
		if err := a.store.SetEntryLogo(ctx, lineup, id, logo); err != nil {
			return "", err
		}
		a.log.Info("a channel's logo chosen in the admin", "channel", e.ChannelName, "source", e.Source, "choice", strings.TrimSpace(done))
		return e.Name + done, nil
	}
	c, auto, ok := parseChoice(e.ChannelID, choice)
	if !ok || auto {
		return "", badEdit(http.StatusBadRequest, "bad_choice", "Choose a guide for the channel.")
	}
	if err := a.chooseGuide(ctx, c); err != nil {
		return "", err
	}
	return choiceDoneText(ctx, a, e.Name, c), nil
}

// Holdable counts the channels on the list of those that do not start that
// can be hidden until they play again.
func (d lineupData) Holdable() int { return d.Counts.Failing - d.Counts.Held }

// failingForm hides every channel that is on the list of those that do not
// start until it plays again, or shows them again.
func (a *Admin) failingForm(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	ctx := r.Context()
	held := r.PostFormValue("held") == "1"
	lv := parseLineupView(backValues(r))
	lineup, err := a.lineupID(ctx)
	var ids []int64
	if err == nil {
		var es []store.LineupEntry
		es, _, err = a.store.LineupEntries(ctx, lineup, store.EntryQuery{Group: lv.Group, List: store.EntriesFailing, Limit: maxFailing})
		for _, e := range es {
			if e.Health.Held != held {
				ids = append(ids, e.ChannelID)
			}
		}
	}
	if err == nil && len(ids) > 0 {
		if err = a.store.SetChannelsHeld(ctx, ids, held); errors.Is(err, store.ErrNotFound) {
			err = badEdit(http.StatusNotFound, "not_found", "There is no such channel.")
		}
	}
	n := len(ids)
	notice := fmt.Sprintf("Showed %d %s again.", n, plural(n, "channel"))
	if held {
		notice = fmt.Sprintf("Hid %d %s until %s again.", n, plural(n, "channel"), map[bool]string{true: "it plays", false: "they play"}[n == 1])
	}
	if err == nil && n > 0 {
		a.log.Info("channels that failed "+map[bool]string{true: "hidden until they play", false: "shown again"}[held]+" in the admin", "channels", n)
	}
	if fromHome(r) {
		a.homeDone(w, r, s, err, notice)
		return
	}
	a.lineupDone(w, r, s, err, notice, 0)
}

// maxFailing caps how many channels failingForm changes at once.
const maxFailing = 5000

// The lines of a channel's panel.

// LogoShort says in a few words where the entry's logo comes from.
func (r entryRow) LogoShort() string {
	l := r.Logo
	if l == nil {
		return ""
	}
	switch l.From {
	case store.LogoFromHand:
		if store.IsPackPicture(l.Address) {
			return "From " + l.Pack
		}
		return "From an address"
	case store.LogoFromNone:
		return "None, as you chose"
	case store.LogoFromRule:
		return "From a rule"
	case store.LogoFromSource:
		return "From " + r.E.Source
	case store.LogoFromGuide:
		return "From " + l.Guide
	case store.LogoFromSourceGuide:
		return "From " + r.E.Source + "'s guide"
	case store.LogoFromPack:
		return "From " + l.Pack
	}
	return "None"
}

// GuideShort says in a few words where the entry's programmes come from.
func (r entryRow) GuideShort() string {
	g := r.Guide
	switch {
	case g == nil:
		return ""
	case r.E.RuleGuide != "" && !g.Chosen:
		return "The guide of " + r.E.RuleGuide + ", by a rule"
	}
	switch g.From() {
	case "none":
		return "None, as you chose"
	case "channel":
		return g.UseName + ", from " + g.UseSource
	case "guide":
		name := g.GuideXMLTVID
		if len(g.GuideNames) > 0 && g.GuideNames[0] != "" {
			name = g.GuideNames[0]
		}
		return name + ", from " + g.Guide
	case "own":
		return "From " + r.E.Source + "'s guide"
	}
	return "None"
}

// BackupText names what plays when the entry's stream does not start.
func (r entryRow) BackupText() string {
	all := append(append([]store.EntryBackup{}, r.Backups...), r.RuleBackups...)
	if len(all) == 0 {
		return "Nothing plays instead"
	}
	text := all[0].Name + " on " + all[0].Source
	if n := len(all) - 1; n > 0 {
		text += fmt.Sprintf(", then %d more", n)
	}
	return text
}

// PictureShort says what the entry's stream held when it last played, and
// whether it is sent as it is.
func (r entryRow) PictureShort() string {
	var words []string
	if s := r.E.Health.Details.Summary(); s != "" {
		words = append(words, s)
	}
	if r.E.Repair && r.CanRepair {
		words = append(words, "repaired")
	}
	switch t := r.E.Transcode; {
	case t.Profile != "":
		words = append(words, "converted to "+t.Profile)
	case t.Never:
		words = append(words, "sent as it is")
	}
	return strings.Join(words, ", ")
}

// ShowAction is what the button that shows a hidden entry does: "group"
// where it then shows with its category, "show" where only its own setting
// can show it, and "" for an entry that is not hidden by a setting.
func (r entryRow) ShowAction() string {
	e := r.E
	if !e.Hidden || e.Missing || e.Health.Held {
		return ""
	}
	for _, g := range r.Groups {
		if g.ID == e.GroupID && g.Hidden {
			return "show"
		}
	}
	if e.Visibility == store.Hidden && !e.RuleHidden && !e.AdultHidden {
		return "group"
	}
	return "show"
}
