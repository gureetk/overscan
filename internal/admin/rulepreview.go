// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"overscan.gureet.ca/internal/rules"
	"overscan.gureet.ca/internal/store"
)

// What a rule would do (D196), beside its form on the Rules page and in the
// API: the channels that it fits, what would become of each, and the others
// that would change because of it.

// The most channels that the page's preview lists: those that the rule
// fits, and the others.
const (
	maxRuleRows   = 40
	maxRuleOthers = 20
)

// rulePreview is what the page shows beside a rule's form.
type rulePreview struct {
	ID    int64  // the rule's, 0 for a new one
	Pre   string // what the IDs of its form's fields start with
	Ready bool   // something was filled in
	Bad   string // why there is nothing to show, "" if there is

	Title       string
	Hint        string
	Rows        []rulePreviewRow
	More        int // channels that the rule fits and Rows leaves out
	OthersTitle string
	Others      []rulePreviewRow
	MoreOthers  int
}

// rulePreviewRow is a channel of the preview.
type rulePreviewRow struct {
	Name  string // as it is now
	Text  string // what becomes of it
	Stays bool   // it does not change
}

// URL is the address that answers with the preview.
func (p rulePreview) URL() string {
	if p.ID == 0 {
		return "/admin/lineup/rules/preview"
	}
	return fmt.Sprintf("/admin/lineup/rules/%d/preview", p.ID)
}

// rulePre is what the IDs of a rule's form start with.
func rulePre(id int64) string {
	if id == 0 {
		return "new"
	}
	return fmt.Sprintf("r%d", id)
}

// Pre is what the IDs of a rule's form start with.
func (rulesData) Pre(id int64) string { return rulePre(id) }

// PreviewOf is what shows beside a rule's form: what was sent for it, or
// nothing yet.
func (d rulesData) PreviewOf(id int64) rulePreview {
	if d.IsOpen(id) && d.Preview != nil {
		return *d.Preview
	}
	return rulePreview{ID: id, Pre: rulePre(id)}
}

// previewRule returns what a rule would do to a lineup, as the page shows
// it. What is still missing or wrong about the rule is part of it, not an
// error: it is what somebody is typing.
func (a *Admin) previewRule(ctx context.Context, lineup, id int64, rule rules.Rule) (rulePreview, error) {
	out := rulePreview{ID: id, Pre: rulePre(id), Ready: true}
	p, err := a.store.PreviewLineupRule(ctx, lineup, id, rule)
	var bad *rules.Error
	var lacks string
	if errors.As(err, &bad) && rule.Action != "" {
		// What to do is not said in full: show at least which channels it
		// is about.
		lacks, rule.Action = bad.Text, ""
		p, err = a.store.PreviewLineupRule(ctx, lineup, id, rule)
	}
	if errors.As(err, &bad) {
		out.Bad = bad.Text
		return out, nil
	}
	if err != nil {
		return out, err
	}

	what := "It would change "
	if id != 0 {
		what = "Saving it would change "
	}
	switch {
	case p.Matches == 0:
		out.Title, out.Hint = "It fits no channel now", "It waits for one that a source adds later."
	case rule.Action == "":
		out.Title = fmt.Sprintf("It fits %s %s", count(p.Matches), plural(p.Matches, "channel"))
		if out.Hint = lacks; lacks == "" {
			out.Hint = "Choose what to do with " + map[bool]string{true: "it", false: "them"}[p.Matches == 1] + "."
		}
	case rule.Off:
		out.Title = fmt.Sprintf("It fits %s %s", count(p.Matches), plural(p.Matches, "channel"))
		out.Hint = "It is off, so it changes none until it is on again."
	case p.Changed == 0:
		out.Title = what + "none of the " + count(p.Matches) + " channels that it fits"
		if p.Matches == 1 {
			out.Title = "It fits one channel, which would stay as it is"
		}
	case p.Matches == 1:
		out.Title = what + "the one channel that it fits"
	case p.Changed == p.Matches:
		out.Title = what + "all " + count(p.Matches) + " channels that it fits"
	default:
		out.Title = fmt.Sprintf("%s%s of the %s channels that it fits", what, count(p.Changed), count(p.Matches))
	}
	if out.Hint == "" {
		out.Hint = "Nothing changes until you " + map[bool]string{true: "add", false: "save"}[id == 0] + " it."
	}
	if p.Others > 0 {
		out.OthersTitle = fmt.Sprintf("%s other %s would change too", upperFirst(inWords(p.Others)), plural(p.Others, "channel"))
	}
	for _, c := range p.Changes {
		row := rulePreviewRow{Name: c.Before.Name, Text: becomesText(c, rule.Action), Stays: !c.Changes()}
		switch {
		case !c.Matched && len(out.Others) < maxRuleOthers:
			out.Others = append(out.Others, row)
		case !c.Matched:
			out.MoreOthers++
		case len(out.Rows) < maxRuleRows:
			out.Rows = append(out.Rows, row)
		default:
			out.More++
		}
	}
	return out, nil
}

// becomesText says what would become of a channel, such as "becomes Harbour
// News and moves from UK to News", or why it stays as it is. action is the
// rule's, "" while none is chosen.
func becomesText(c store.RuleChange, action string) string {
	b, a := c.Before, c.After
	if !c.Changes() {
		return staysText(c, action)
	}
	var out []string
	add := func(changed bool, text string) {
		if changed {
			out = append(out, text)
		}
	}
	add(b.Name != a.Name, "becomes "+a.Name)
	switch {
	case b.Group == a.Group:
	case a.Group == "":
		add(true, "leaves "+b.Group)
	case b.Group == "":
		add(true, "moves to "+a.Group)
	default:
		add(true, "moves from "+b.Group+" to "+a.Group)
	}
	switch {
	case b.MergedInto != a.MergedInto && a.MergedInto != "":
		add(true, "is merged into "+a.MergedInto)
	case b.MergedInto != a.MergedInto && a.Hidden == b.Hidden:
		add(true, "is no longer merged into "+b.MergedInto)
	case b.Hidden != a.Hidden && a.Hidden:
		add(true, "is hidden")
	case b.Hidden != a.Hidden:
		add(true, "shows")
	}
	switch {
	case b.Copies == a.Copies:
	case a.Copies == 0:
		add(true, "has no copy to fall back on")
	default:
		add(true, fmt.Sprintf("has %s %s to fall back on", count(a.Copies), copiesWord(a.Copies)))
	}
	switch {
	case b.Number == a.Number:
	case b.Number == 0:
		add(true, fmt.Sprintf("gets number %d", a.Number))
	case a.Number == 0:
		add(true, fmt.Sprintf("loses number %d", b.Number))
	default:
		add(true, fmt.Sprintf("goes from number %d to %d", b.Number, a.Number))
	}
	switch {
	case b.Logo == a.Logo:
	case a.Logo == "":
		add(true, "loses its logo")
	case b.Logo == "":
		add(true, "gets a logo")
	default:
		add(true, "gets another logo")
	}
	switch {
	case b.Guide == a.Guide:
	case a.Guide == "":
		add(true, "shows its own guide")
	default:
		add(true, "shows the guide of "+a.Guide)
	}
	switch {
	case b.Shift == a.Shift:
	case a.Shift == 0:
		add(true, "shows its guide at the times it says")
	default:
		add(true, "shows its guide "+shiftText(int(a.Shift/time.Minute)))
	}
	return andList(out)
}

// staysText says why a channel that a rule fits stays as it is.
func staysText(c store.RuleChange, action string) string {
	s := c.Before
	in := "in no category"
	if s.Group != "" {
		in = "in " + s.Group
	}
	switch action {
	case "":
		return in
	case rules.Rename:
		if c.ByHand {
			return "keeps the name that you gave it"
		}
		return "keeps its name"
	case rules.Regroup:
		if c.ByHand {
			return "stays " + in + ", where you put it"
		}
		return "is " + in + " already"
	case rules.Include, rules.Exclude:
		how := "shows"
		if s.Hidden {
			how = "is hidden"
		}
		if c.ByHand {
			return how + ", as you set it"
		}
		return how + " already"
	case rules.Renumber:
		if s.Number == 0 {
			return "stays without a number"
		}
		if c.ByHand {
			return fmt.Sprintf("keeps number %d, which you gave it", s.Number)
		}
		return fmt.Sprintf("keeps number %d", s.Number)
	case rules.Logo:
		if c.ByHand {
			return "keeps the logo that you gave it"
		}
	case rules.Guide:
		if c.ByHand {
			return "keeps the guide that you gave it"
		}
		if s.Guide == "" {
			return "keeps its own guide: no other channel has that name"
		}
	case rules.Merge:
		switch {
		case s.MergedInto != "":
			return "is merged into " + s.MergedInto + " already"
		case s.Copies > 0:
			return fmt.Sprintf("has %s %s to fall back on already", count(s.Copies), copiesWord(s.Copies))
		}
		return "has no copy"
	}
	return "stays as it is"
}

// rulePreviewForm answers a rule's form with what the rule would do: the
// part of the page beside the form, or, without the script, the page.
func (a *Admin) rulePreviewForm(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	ctx := r.Context()
	lineup, err := a.lineupID(ctx)
	var id int64
	if err == nil && r.PathValue("id") != "" {
		if id, err = pathID(r); err != nil {
			a.notFound(w, r)
			return
		}
	}
	rule := ruleForm(r)
	var p rulePreview
	if err == nil {
		p, err = a.previewRule(ctx, lineup, id, rule)
	}
	switch {
	case ctx.Err() != nil: // something else was typed
	case errors.Is(err, store.ErrNotFound):
		a.notFound(w, r)
	case errors.Is(err, store.ErrTooManyRules):
		p.Bad = ruleError(err).Error()
		a.fragment(w, r, http.StatusOK, "rules", "rule-preview", view{Session: &s, Data: p})
	case err != nil:
		a.log.Error("cannot preview a lineup's rule", "error", err)
		http.Error(w, "Something went wrong; the server's log says what.", http.StatusInternalServerError)
	case r.Header.Get("HX-Request") == "true":
		a.fragment(w, r, http.StatusOK, "rules", "rule-preview", view{Session: &s, Data: p})
	default:
		a.showRules(w, r, s, http.StatusOK, parseLineupView(backValues(r)).In(), view{}, &rule, id)
	}
}

// maxAPIChanges caps the channels that the API's preview of a rule lists.
const maxAPIChanges = 1000

// apiEntryState is what rules can change of a channel.
type apiEntryState struct {
	Number     *int    `json:"number"`
	Name       string  `json:"name"`
	Group      *string `json:"group"`
	Hidden     bool    `json:"hidden"`
	Logo       string  `json:"logo"`
	Guide      *string `json:"guide"`
	Minutes    int     `json:"minutes"`
	MergedInto *string `json:"merged_into"`
	Copies     int     `json:"copies"`
}

func entryState(s store.EntryState) apiEntryState {
	out := apiEntryState{Name: s.Name, Hidden: s.Hidden, Logo: s.Logo, Minutes: int(s.Shift / time.Minute), Copies: s.Copies}
	if s.Number != 0 {
		out.Number = &s.Number
	}
	text := func(s string) *string {
		if s == "" {
			return nil
		}
		return &s
	}
	out.Group, out.Guide, out.MergedInto = text(s.Group), text(s.Guide), text(s.MergedInto)
	return out
}

// apiRuleChange is a channel of a rule's preview.
type apiRuleChange struct {
	ID          int64         `json:"id"`
	SourceID    int64         `json:"source_id"`
	ChannelName string        `json:"channel_name"`
	Matched     bool          `json:"matched"`
	Changed     bool          `json:"changed"`
	ByHand      bool          `json:"by_hand"`
	Before      apiEntryState `json:"before"`
	After       apiEntryState `json:"after"`
}

// apiPreviewRule shows what a rule that is not saved would do: a new one,
// or one in place of the rule whose ID the address has.
func (a *Admin) apiPreviewRule(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	var id int64
	var err error
	if r.PathValue("id") != "" {
		if id, err = pathID(r); a.editAnswer(w, err) {
			return
		}
	}
	var body apiRuleBody
	if !readJSON(w, r, &body) {
		return
	}
	lineup, err := a.lineupID(r.Context())
	if a.editAnswer(w, err) {
		return
	}
	p, err := a.store.PreviewLineupRule(r.Context(), lineup, id, body.rule())
	if a.editAnswer(w, ruleError(err)) {
		return
	}
	out := struct {
		Matches  int             `json:"matches"`
		Changed  int             `json:"changed"`
		Others   int             `json:"others"`
		Channels []apiRuleChange `json:"channels"`
	}{p.Matches, p.Changed, p.Others, []apiRuleChange{}}
	for _, c := range p.Changes[:min(len(p.Changes), maxAPIChanges)] {
		out.Channels = append(out.Channels, apiRuleChange{ID: c.EntryID, SourceID: c.SourceID, ChannelName: c.ChannelName, Matched: c.Matched,
			Changed: c.Changes(), ByHand: c.ByHand, Before: entryState(c.Before), After: entryState(c.After)})
	}
	writeJSON(w, http.StatusOK, out)
}
