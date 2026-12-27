// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"overscan.gureet.ca/internal/artwork"
	"overscan.gureet.ca/internal/rules"
	"overscan.gureet.ca/internal/store"
)

// The lineup (D47): its groups, which the administrator renames, hides,
// merges and numbers, and its channels, which they rename, regroup, hide or
// show, and number. The admin edits the household account's lineup, or
// another that a request names (D106).

// Limits on what the administrator types.
const (
	maxGroupName   = 100 // characters
	maxChannelName = 200 // characters
	maxPageEntries = 1000
	pageEntries    = 100
)

// editError is a mistake in a request to change the lineup, which its sender
// can put right.
type editError struct {
	status int
	code   string
	text   string
}

func (e *editError) Error() string { return e.text }

func badEdit(status int, code, format string, args ...any) error {
	return &editError{status, code, fmt.Sprintf(format, args...)}
}

// checkName returns the name, trimmed, or why it cannot be one.
func checkName(name, what string, limit int) (string, error) {
	name = strings.TrimSpace(name)
	switch {
	case name == "":
		return "", badEdit(http.StatusBadRequest, "bad_name", "A %s needs a name.", what)
	case !utf8.ValidString(name):
		return "", badEdit(http.StatusBadRequest, "bad_name", "A %s's name must be text.", what)
	case utf8.RuneCountInString(name) > limit:
		return "", badEdit(http.StatusBadRequest, "bad_name", "A %s's name can have at most %d characters.", what, limit)
	case strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }):
		return "", badEdit(http.StatusBadRequest, "bad_name", "A %s's name cannot contain control characters.", what)
	}
	return name, nil
}

// lineupStoreError turns the store's errors about the lineup into mistakes
// that the request can put right.
func lineupStoreError(err error, what string) error {
	switch {
	case errors.Is(err, store.ErrNotFound):
		return badEdit(http.StatusNotFound, "not_found", "There is no such %s.", what)
	case errors.Is(err, store.ErrGroupExists):
		return badEdit(http.StatusConflict, "name_taken", "Another category has that name; to put their channels together, merge the two.")
	case errors.Is(err, store.ErrGroupNotEmpty):
		return badEdit(http.StatusConflict, "group_not_empty", "Only an empty category can be deleted; merge it into another instead.")
	case errors.Is(err, store.ErrBadNumber):
		return badEdit(http.StatusBadRequest, "bad_number", "A number runs from 1 to %d.", store.MaxNumber)
	}
	return err
}

// Groups.

func (a *Admin) createGroup(ctx context.Context, name string) (int64, error) {
	name, err := checkName(name, "category", maxGroupName)
	if err != nil {
		return 0, err
	}
	lineup, err := a.lineupID(ctx)
	if err != nil {
		return 0, err
	}
	id, err := a.store.CreateLineupGroup(ctx, lineup, name)
	if err != nil {
		return 0, lineupStoreError(err, "category")
	}
	a.log.Info("lineup group made", "group", id)
	return id, nil
}

func (a *Admin) renameGroup(ctx context.Context, id int64, name string) error {
	name, err := checkName(name, "category", maxGroupName)
	if err != nil {
		return err
	}
	lineup, err := a.lineupID(ctx)
	if err != nil {
		return err
	}
	return lineupStoreError(a.store.RenameLineupGroup(ctx, lineup, id, name), "category")
}

func (a *Admin) hideGroup(ctx context.Context, id int64, hidden bool) error {
	lineup, err := a.lineupID(ctx)
	if err != nil {
		return err
	}
	return lineupStoreError(a.store.SetLineupGroupHidden(ctx, lineup, id, hidden), "category")
}

func (a *Admin) lockGroup(ctx context.Context, id int64, locked bool) error {
	lineup, err := a.lineupID(ctx)
	if err != nil {
		return err
	}
	return lineupStoreError(a.store.SetLineupGroupLocked(ctx, lineup, id, locked), "category")
}

func (a *Admin) mergeGroup(ctx context.Context, from, into int64) error {
	lineup, err := a.lineupID(ctx)
	if err != nil {
		return err
	}
	if err := a.store.MergeLineupGroup(ctx, lineup, from, into); err != nil {
		return lineupStoreError(err, "category")
	}
	a.log.Info("lineup groups merged", "group", from, "into", into)
	return nil
}

func (a *Admin) deleteGroup(ctx context.Context, id int64) error {
	lineup, err := a.lineupID(ctx)
	if err != nil {
		return err
	}
	return lineupStoreError(a.store.DeleteLineupGroup(ctx, lineup, id), "category")
}

func (a *Admin) numberGroup(ctx context.Context, id int64, from int) (int, error) {
	lineup, err := a.lineupID(ctx)
	if err != nil {
		return 0, err
	}
	n, err := a.store.NumberGroupFrom(ctx, lineup, id, from)
	if err != nil {
		return 0, lineupStoreError(err, "category")
	}
	a.log.Info("lineup group numbered", "group", id, "from", from, "channels", n)
	return n, nil
}

func (a *Admin) moveCategory(ctx context.Context, category, group int64) error {
	lineup, err := a.lineupID(ctx)
	if err != nil {
		return err
	}
	return lineupStoreError(a.store.MoveCategory(ctx, lineup, category, group), "category")
}

// Channels.

// entryChange is a change to one or more lineup entries. A nil field changes
// nothing.
type entryChange struct {
	Name       *string // "" gives the channel its source's name again
	Group      *int64  // 0 puts it back in its category's group
	Visibility *store.Visibility
	Number     *int  // 0 returns it to automatic numbering
	Locked     *bool // needs the parental PIN (D55)
	// Repair is its channel's own repair switch (D57), when RepairSet:
	// repaired or not, or, nil, as the default (D58).
	Repair    *bool
	RepairSet bool
	// Logo is its logo set by hand (D141), when LogoSet: an address, ""
	// for no logo at all, or, nil, as its rules, its source, its guide and
	// the packs give it.
	Logo    *string
	LogoSet bool
	// Transcode is what is transcoded of its channel (D147), when
	// TranscodeSet.
	Transcode    store.Transcode
	TranscodeSet bool
}

// maxLogo bounds a logo's address, as a rule's.
const maxLogo = 2048

// checkLogo checks a logo's address set by hand: one of the web, or that of
// a logo in a pack, which must have it (D185).
func (a *Admin) checkLogo(ctx context.Context, logo string) error {
	if store.IsPackPicture(logo) {
		_, err := a.packLogo(ctx, logo)
		return err
	}
	u, err := url.Parse(logo)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || len(logo) > maxLogo {
		return badEdit(http.StatusBadRequest, "bad_logo", "A logo's address starts with http:// or https://.")
	}
	return nil
}

// changeEntries applies a change to entries, checking it all before changing
// anything. Name and number apply to one entry only.
func (a *Admin) changeEntries(ctx context.Context, ids []int64, ch entryChange) error {
	lineup, err := a.lineupID(ctx)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return badEdit(http.StatusBadRequest, "no_channels", "Choose at least one channel.")
	}
	if len(ids) > 1 && (ch.Name != nil || ch.Number != nil || ch.LogoSet) {
		return badEdit(http.StatusBadRequest, "one_at_a_time", "Names, numbers and logos are set one channel at a time.")
	}
	if ch.LogoSet && ch.Logo != nil && *ch.Logo != "" {
		logo := strings.TrimSpace(*ch.Logo)
		if err := a.checkLogo(ctx, logo); err != nil {
			return err
		}
		ch.Logo = &logo
	}
	if ch.Name != nil && *ch.Name != "" {
		name, err := checkName(*ch.Name, "channel", maxChannelName)
		if err != nil {
			return err
		}
		ch.Name = &name
	}
	if ch.Number != nil && (*ch.Number < 0 || *ch.Number > store.MaxNumber) {
		return lineupStoreError(store.ErrBadNumber, "")
	}
	for _, id := range ids {
		if _, err := a.store.LineupEntry(ctx, lineup, id); err != nil {
			return lineupStoreError(err, "channel")
		}
	}
	if ch.Name != nil {
		if err := a.store.RenameEntry(ctx, lineup, ids[0], *ch.Name); err != nil {
			return lineupStoreError(err, "channel")
		}
	}
	if ch.LogoSet {
		if err := a.store.SetEntryLogo(ctx, lineup, ids[0], ch.Logo); err != nil {
			return lineupStoreError(err, "channel")
		}
	}
	if ch.Group != nil {
		if err := a.store.SetEntriesGroup(ctx, lineup, ids, *ch.Group); err != nil {
			return lineupStoreError(err, "category")
		}
	}
	if ch.Visibility != nil {
		if err := a.store.SetEntriesVisibility(ctx, lineup, ids, *ch.Visibility); err != nil {
			return lineupStoreError(err, "channel")
		}
	}
	if ch.Locked != nil {
		if err := a.store.SetEntriesLocked(ctx, lineup, ids, *ch.Locked); err != nil {
			return lineupStoreError(err, "channel")
		}
	}
	if ch.TranscodeSet {
		if err := a.setEntriesTranscode(ctx, lineup, ids, ch.Transcode); err != nil {
			return err
		}
	}
	if ch.RepairSet {
		if err := a.store.SetEntriesRepair(ctx, lineup, ids, ch.Repair); err != nil {
			return lineupStoreError(err, "channel")
		}
	}
	if ch.Number != nil {
		if *ch.Number == 0 {
			err = a.store.ResetEntryNumber(ctx, lineup, ids[0])
		} else {
			err = a.store.PinEntryNumber(ctx, lineup, ids[0], *ch.Number)
		}
		if err != nil {
			return lineupStoreError(err, "channel")
		}
	}
	return nil
}

// visibilityNames are the visibilities as the API and the pages name them.
var visibilityNames = map[store.Visibility]string{store.AsGroup: "group", store.Shown: "shown", store.Hidden: "hidden"}

func parseVisibility(s string) (store.Visibility, error) {
	for v, name := range visibilityNames {
		if name == s {
			return v, nil
		}
	}
	return 0, badEdit(http.StatusBadRequest, "bad_visibility", `Visibility is "group", "shown" or "hidden".`)
}

// The API.

type apiGroupCategory struct {
	ID       *int64 `json:"id"`
	SourceID int64  `json:"source_id"`
	Source   string `json:"source"`
	Name     string `json:"name"`
	Gone     bool   `json:"gone"`
}

type apiGroup struct {
	ID          int64              `json:"id"`
	Name        string             `json:"name"`
	Hidden      bool               `json:"hidden"`
	Locked      bool               `json:"locked"`
	Edited      bool               `json:"edited"`
	Channels    int                `json:"channels"`
	Shown       int                `json:"shown"`
	FirstNumber *int               `json:"first_number"`
	NumbersFrom *int               `json:"numbers_from"`
	Transcode   apiTranscode       `json:"transcode"`
	Categories  []apiGroupCategory `json:"categories"`
	// Names and Failover are its own (D186); null where it does as its
	// lineup says. Backed counts its shown channels that have copies as
	// backups.
	Names    *apiNames    `json:"names"`
	Failover *apiFailover `json:"failover"`
	Backed   int          `json:"backed"`
}

func groupBody(g store.LineupGroup) apiGroup {
	out := apiGroup{ID: g.ID, Name: g.Name, Hidden: g.Hidden, Locked: g.Locked, Edited: g.Edited, Channels: g.Channels,
		Shown: g.Shown, Transcode: transcodeBody(g.Transcode), Categories: []apiGroupCategory{}, Backed: g.Backed}
	out.Names, out.Failover = settingsBody(g.Settings)
	if g.FirstNumber > 0 {
		out.FirstNumber = &g.FirstNumber
	}
	if g.NumbersFrom > 0 {
		out.NumbersFrom = &g.NumbersFrom
	}
	for _, c := range g.Categories {
		ac := apiGroupCategory{SourceID: c.SourceID, Source: c.Source, Name: c.Name, Gone: c.Gone}
		if c.ID != 0 {
			ac.ID = &c.ID
		}
		out.Categories = append(out.Categories, ac)
	}
	return out
}

type apiEntry struct {
	ID          int64   `json:"id"`
	ChannelID   int64   `json:"channel_id"`
	SourceID    int64   `json:"source_id"`
	Source      string  `json:"source"`
	Number      *int    `json:"number"`
	Pinned      bool    `json:"pinned"`
	Name        string  `json:"name"`
	ChannelName string  `json:"channel_name"`
	Renamed     bool    `json:"renamed"`
	GroupID     *int64  `json:"group_id"`
	Group       *string `json:"group"`
	Moved       bool    `json:"moved"`
	Category    *string `json:"category"`
	Visibility  string  `json:"visibility"`
	Hidden      bool    `json:"hidden"`
	Missing     bool    `json:"missing"`
	// LeftOut is set when it is missing because its source no longer
	// brings its category (D135).
	LeftOut     bool  `json:"left_out"`
	Locked      bool  `json:"locked"`
	GroupLocked bool  `json:"group_locked"`
	Repair      bool  `json:"repair"`
	RepairOwn   *bool `json:"repair_own"`
	// Transcode is what is transcoded of it, and where that comes from;
	// TranscodeOwn its channel's own setting (D147).
	Transcode    apiTranscodeFrom `json:"transcode"`
	TranscodeOwn apiTranscode     `json:"transcode_own"`
	Adult        bool             `json:"adult"` // its source marks it for adults (D86)
	Radio        bool             `json:"radio"` // its source lists it as a radio station (D87)
	// Rules lists what the lineup's rules do to it, by their actions
	// (D107); the administrator's own edits win over them.
	Rules []string `json:"rules"`
	// Backups counts the channels whose streams play when its own cannot
	// start (D109), and RuleBackups those that merge rules give it, copies
	// of it that they hide; MergedInto names the channel that a merge rule
	// makes it a backup of (D113).
	Backups     int     `json:"backups"`
	RuleBackups int     `json:"rule_backups"`
	MergedInto  *string `json:"merged_into"`
	// Health is what Overscan has seen of its channel's stream (D138).
	Health apiHealth `json:"health"`
	// Logo is where Overscan serves its logo, null if it has none, and
	// LogoByHand the logo set by hand: an address, which can be that of a
	// logo in a pack (D185), "" for none, or null for the one that its
	// rules, source, guide and packs give it (D141).
	Logo       *string `json:"logo"`
	LogoByHand *string `json:"logo_by_hand"`
}

func entryBody(e store.LineupEntry) apiEntry {
	out := apiEntry{ID: e.ID, ChannelID: e.ChannelID, SourceID: e.SourceID, Source: e.Source, Pinned: e.Pinned, Backups: e.Backups,
		Name: e.Name, ChannelName: e.ChannelName, Renamed: e.Renamed, Moved: e.Moved,
		Visibility: visibilityNames[e.Visibility], Hidden: e.Hidden, Missing: e.Missing, LeftOut: e.LeftOut, Locked: e.Locked,
		GroupLocked: e.GroupLocked, Repair: e.Repair, RepairOwn: e.RepairOwn, Adult: e.Adult, Radio: e.Radio,
		Transcode: transcodeFromBody(e.Transcode, e.TranscodeBy), TranscodeOwn: transcodeBody(e.TranscodeOwn),
		RuleBackups: e.RuleBackups, Health: healthBody(e.Health), LogoByHand: e.LogoByHand}
	if path := artwork.LogoPath(e.ID, e.Logo); path != "" {
		out.Logo = &path
	}
	if e.Number > 0 {
		out.Number = &e.Number
	}
	if e.GroupID != 0 {
		out.GroupID, out.Group = &e.GroupID, &e.Group
	}
	if e.Category != "" {
		out.Category = &e.Category
	}
	if e.MergedInto != "" {
		out.MergedInto = &e.MergedInto
	}
	out.Rules = []string{}
	for _, did := range []struct {
		yes    bool
		action string
	}{{e.RuleShown, rules.Include}, {e.RuleHidden, rules.Exclude}, {e.RuleRenamed, rules.Rename}, {e.RuleMoved, rules.Regroup},
		{e.RuleNumbered, rules.Renumber}, {e.RuleLogo, rules.Logo}, {e.RuleGuide != "", rules.Guide}, {e.RuleShift != 0, rules.Shift},
		{e.RuleBackups > 0 || e.MergedInto != "", rules.Merge}} {
		if did.yes {
			out.Rules = append(out.Rules, did.action)
		}
	}
	return out
}

// editAnswer answers with what went wrong, if anything, and reports whether
// it did.
func (a *Admin) editAnswer(w http.ResponseWriter, err error) bool {
	var bad *editError
	switch {
	case err == nil:
		return false
	case errors.As(err, &bad):
		apiError(w, bad.status, bad.code, bad.text)
	default:
		a.apiInternal(w, "cannot change the lineup", err)
	}
	return true
}

func pathID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 0 {
		return 0, badEdit(http.StatusNotFound, "not_found", "There is no such item.")
	}
	return id, nil
}

func (a *Admin) apiGroups(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	lineup, err := a.lineupID(r.Context())
	if a.editAnswer(w, err) {
		return
	}
	gs, err := a.store.LineupGroups(r.Context(), lineup)
	if a.editAnswer(w, err) {
		return
	}
	out := make([]apiGroup, len(gs))
	for i, g := range gs {
		out[i] = groupBody(g)
	}
	writeJSON(w, http.StatusOK, struct {
		Groups []apiGroup `json:"groups"`
	}{out})
}

// writeGroup answers with the group with the given ID.
func (a *Admin) writeGroup(w http.ResponseWriter, r *http.Request, status int, id int64) {
	lineup, err := a.lineupID(r.Context())
	if a.editAnswer(w, err) {
		return
	}
	gs, err := a.store.LineupGroups(r.Context(), lineup)
	if a.editAnswer(w, err) {
		return
	}
	for _, g := range gs {
		if g.ID == id {
			writeJSON(w, status, groupBody(g))
			return
		}
	}
	a.editAnswer(w, badEdit(http.StatusNotFound, "not_found", "There is no such category."))
}

func (a *Admin) apiCreateGroup(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	var body struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	id, err := a.createGroup(r.Context(), body.Name)
	if a.editAnswer(w, err) {
		return
	}
	a.writeGroup(w, r, http.StatusCreated, id)
}

func (a *Admin) apiChangeGroup(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	id, err := pathID(r)
	if a.editAnswer(w, err) {
		return
	}
	var body struct {
		Name        *string `json:"name"`
		Hidden      *bool   `json:"hidden"`
		Locked      *bool   `json:"locked"`
		NumbersFrom *int    `json:"numbers_from"`
		// Transcode is what is transcoded of its channels (D147).
		Transcode json.RawMessage `json:"transcode"`
		// Its channels' names and failover (D186).
		apiSettingsChange
	}
	if !readJSON(w, r, &body) {
		return
	}
	if body.Name == nil && body.Hidden == nil && body.Locked == nil && body.NumbersFrom == nil && body.Transcode == nil && !body.given() {
		apiError(w, http.StatusBadRequest, "bad_json", "Say what to change: name, hidden, locked, numbers_from, transcode, names or failover.")
		return
	}
	if body.given() {
		change, err := body.change()
		if a.editAnswer(w, err) || a.editAnswer(w, a.changeSettings(r.Context(), id, change)) {
			return
		}
	}
	if body.Transcode != nil {
		t, err := readTranscode(body.Transcode)
		if a.editAnswer(w, err) || a.editAnswer(w, a.setGroupTranscode(r.Context(), id, t)) {
			return
		}
	}
	if body.NumbersFrom != nil {
		if a.editAnswer(w, a.setNumbersFrom(r.Context(), id, *body.NumbersFrom)) {
			return
		}
	}
	if body.Name != nil {
		if a.editAnswer(w, a.renameGroup(r.Context(), id, *body.Name)) {
			return
		}
	}
	if body.Hidden != nil {
		if a.editAnswer(w, a.hideGroup(r.Context(), id, *body.Hidden)) {
			return
		}
	}
	if body.Locked != nil {
		if a.editAnswer(w, a.lockGroup(r.Context(), id, *body.Locked)) {
			return
		}
	}
	a.writeGroup(w, r, http.StatusOK, id)
}

func (a *Admin) apiMergeGroup(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	id, err := pathID(r)
	if a.editAnswer(w, err) {
		return
	}
	var body struct {
		Into int64 `json:"into"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	if a.editAnswer(w, a.mergeGroup(r.Context(), id, body.Into)) {
		return
	}
	a.writeGroup(w, r, http.StatusOK, body.Into)
}

func (a *Admin) apiNumberGroup(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	id, err := pathID(r)
	if a.editAnswer(w, err) {
		return
	}
	var body struct {
		From int `json:"from"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	n, err := a.numberGroup(r.Context(), id, body.From)
	if a.editAnswer(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Numbered int `json:"numbered"`
	}{n})
}

func (a *Admin) apiDeleteGroup(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	id, err := pathID(r)
	if a.editAnswer(w, err) || a.editAnswer(w, a.deleteGroup(r.Context(), id)) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *Admin) apiMoveCategory(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	id, err := pathID(r)
	if a.editAnswer(w, err) {
		return
	}
	var body struct {
		GroupID int64 `json:"group_id"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	if a.editAnswer(w, a.moveCategory(r.Context(), id, body.GroupID)) {
		return
	}
	a.writeGroup(w, r, http.StatusOK, body.GroupID)
}

func (a *Admin) apiEntries(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	lineup, err := a.lineupID(r.Context())
	if a.editAnswer(w, err) {
		return
	}
	q := store.EntryQuery{Text: r.URL.Query().Get("q"), Limit: pageEntries}
	if v := r.URL.Query().Get("group"); v != "" {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil || id < 0 {
			apiError(w, http.StatusBadRequest, "bad_query", "group is a group's ID, or 0 for the channels in none.")
			return
		}
		q.Group = &id
	}
	if v := r.URL.Query().Get("offset"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			apiError(w, http.StatusBadRequest, "bad_query", "offset is 0 or more.")
			return
		}
		q.Offset = n
	}
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxPageEntries {
			apiError(w, http.StatusBadRequest, "bad_query", fmt.Sprintf("limit runs from 1 to %d.", maxPageEntries))
			return
		}
		q.Limit = n
	}
	es, total, err := a.store.LineupEntries(r.Context(), lineup, q)
	if a.editAnswer(w, err) {
		return
	}
	out := make([]apiEntry, len(es))
	for i, e := range es {
		out[i] = entryBody(e)
	}
	writeJSON(w, http.StatusOK, struct {
		Total    int        `json:"total"`
		Channels []apiEntry `json:"channels"`
	}{total, out})
}

// readEntryChange decodes a change to lineup entries, in which null resets a
// field to what Overscan would choose, and an absent field stays as it is.
func readEntryChange(w http.ResponseWriter, r *http.Request, withIDs bool) ([]int64, entryChange, bool) {
	var raw map[string]json.RawMessage
	if !readJSON(w, r, &raw) {
		return nil, entryChange{}, false
	}
	var ids []int64
	var ch entryChange
	bad := func(text string) ([]int64, entryChange, bool) {
		apiError(w, http.StatusBadRequest, "bad_json", text)
		return nil, entryChange{}, false
	}
	isNull := func(v json.RawMessage) bool { return string(v) == "null" }
	for k, v := range raw {
		switch {
		case k == "ids" && withIDs:
			if err := json.Unmarshal(v, &ids); err != nil {
				return bad("ids is a list of channel IDs.")
			}
		case k == "name" && !withIDs:
			name := ""
			if !isNull(v) && json.Unmarshal(v, &name) != nil {
				return bad("name is a string, or null for the source's name.")
			}
			ch.Name = &name
		case k == "group_id":
			var id int64
			if !isNull(v) && (json.Unmarshal(v, &id) != nil || id <= 0) {
				return bad("group_id is a group's ID, or null for the category's group.")
			}
			ch.Group = &id
		case k == "visibility":
			var s string
			if json.Unmarshal(v, &s) != nil {
				return bad(`visibility is "group", "shown" or "hidden".`)
			}
			vis, err := parseVisibility(s)
			if err != nil {
				return bad(`visibility is "group", "shown" or "hidden".`)
			}
			ch.Visibility = &vis
		case k == "locked":
			var locked bool
			if json.Unmarshal(v, &locked) != nil {
				return bad("locked is true or false.")
			}
			ch.Locked = &locked
		case k == "repair":
			var repair *bool
			if json.Unmarshal(v, &repair) != nil {
				return bad("repair is true, false, or null for the default.")
			}
			ch.Repair, ch.RepairSet = repair, true
		case k == "transcode":
			t, err := readTranscode(v)
			if err != nil {
				return bad(err.Error())
			}
			ch.Transcode, ch.TranscodeSet = t, true
		case k == "logo" && !withIDs:
			var logo *string
			if json.Unmarshal(v, &logo) != nil {
				return bad(`logo is a logo's address, that of a pack's logo, "" for no logo, or null for the one that it finds by itself.`)
			}
			ch.Logo, ch.LogoSet = logo, true
		case k == "number" && !withIDs:
			n := 0
			if !isNull(v) && (json.Unmarshal(v, &n) != nil || n <= 0) {
				return bad("number is a channel number, or null for automatic numbering.")
			}
			ch.Number = &n
		default:
			return bad(fmt.Sprintf("%q is not something to change here.", k))
		}
	}
	if ch == (entryChange{}) {
		return bad("Say what to change.")
	}
	return ids, ch, true
}

func (a *Admin) apiChangeEntry(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	id, err := pathID(r)
	if a.editAnswer(w, err) {
		return
	}
	_, ch, ok := readEntryChange(w, r, false)
	if !ok || a.editAnswer(w, a.changeEntries(r.Context(), []int64{id}, ch)) {
		return
	}
	lineup, err := a.lineupID(r.Context())
	if a.editAnswer(w, err) {
		return
	}
	e, err := a.store.LineupEntry(r.Context(), lineup, id)
	if a.editAnswer(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, entryBody(e))
}

func (a *Admin) apiChangeEntries(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	ids, ch, ok := readEntryChange(w, r, true)
	if !ok || a.editAnswer(w, a.changeEntries(r.Context(), ids, ch)) {
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Changed int `json:"changed"`
	}{len(ids)})
}
