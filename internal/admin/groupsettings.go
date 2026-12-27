// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"html/template"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"overscan.gureet.ca/internal/rules"
	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
)

// Names and failover (D186): a page for each group of a lineup, with what
// it brings in (D188), and one for the lineup itself, with its other
// settings. They take texts out of the channels' names, put the short name
// of their source before them, and make the channels with the same name one,
// with the order in which its sources play. They show what the settings
// would do before they are saved.

// maxPreview caps the channels that a page's preview lists.
const maxPreview = 100

// maxAPIPreview caps the channels that the API's preview lists.
const maxAPIPreview = 1000

// settingsError turns a mistake in a group's settings, or a group that is
// not there, into one that the request can put right.
func settingsError(err error) error {
	var bad *rules.Error
	if errors.As(err, &bad) {
		return badEdit(http.StatusBadRequest, "bad_settings", "%s", bad.Error())
	}
	return lineupStoreError(err, "category")
}

// changeSettings changes the names and failover of a group of the lineup
// that the request chose, or, with group 0, of the lineup itself.
func (a *Admin) changeSettings(ctx context.Context, groupID int64, change func(*store.GroupSettings)) error {
	lineup, err := a.lineupID(ctx)
	if err != nil {
		return err
	}
	if err := a.store.ChangeGroupSettings(ctx, lineup, groupID, change); err != nil {
		return settingsError(err)
	}
	a.log.Info("names and failover set in the admin", "lineup", a.lineupName(ctx, lineup), "group", groupID)
	return nil
}

// setSourceShortName gives a source its short name.
func (a *Admin) setSourceShortName(ctx context.Context, id int64, short string) error {
	err := a.store.SetSourceShortName(ctx, id, short)
	var bad *rules.Error
	if errors.As(err, &bad) {
		return badEdit(http.StatusBadRequest, "bad_short_name", "%s", bad.Error())
	}
	if err != nil {
		return sourceError(err)
	}
	a.log.Info("a source's short name set in the admin", "source_id", id)
	return nil
}

// namesText says what settings do to names, for a sentence that starts
// with whose they are.
func namesText(n rules.Names) string {
	var did []string
	if len(n.Remove) > 0 {
		var texts []string
		for _, t := range n.Remove {
			texts = append(texts, quote(t))
		}
		did = append(did, "takes "+andList(texts)+" out")
	}
	if n.Prefix {
		did = append(did, "puts the source's short name in front")
	}
	if len(did) == 0 {
		return "leaves them as the sources give them"
	}
	return andList(did)
}

// copiesText says which channels a failover takes to be the same.
func copiesText(copies string) string {
	switch copies {
	case rules.ByWholeName:
		return "channels with the same name"
	case rules.ByName:
		return "channels with the same name, whatever their quality,"
	case rules.ByGuide:
		return "channels with the same guide ID"
	}
	return ""
}

// failoverText is namesText for a failover.
func failoverText(f rules.Failover, sources map[int64]string) string {
	if !f.On() {
		return "keeps every channel on its own"
	}
	text := "shows " + copiesText(f.Copies) + " once"
	if len(f.Sources) > 0 {
		var order []string
		for _, id := range f.Sources {
			order = append(order, sources[id])
		}
		text += ", and plays " + strings.Join(order, ", then ") + " first"
	}
	return text
}

// namesSource is a source as the page names it.
type namesSource struct {
	ID    int64
	Name  string
	Short string
	own   bool // the household's own channels
}

// namesStart is what many of the names start with, offered as a text to
// take out.
type namesStart struct {
	rules.Start
	Ticked bool
}

// previewRow is a channel as the page's preview shows it.
type previewRow struct {
	store.PreviewChannel
	Source string
	Plays  []string // the sources of its backups, in order
}

// namesData is what the page of a group's names and failover shows.
type namesData struct {
	View   lineupView
	Side   channelsSide
	Lineup store.LineupInfo
	Group  *store.LineupGroup // nil for the lineup's own
	Brings []groupCategoryRow // what the group brings in, of what its sources list
	Gone   []store.GroupCategory

	// Name and Accounts are the lineup's, on its own page.
	Name     string
	Accounts []accountChoice

	// LineupNames and LineupFailover say what the lineup has for its
	// groups; "" for nothing, and on the lineup's own page.
	LineupNames, LineupFailover string
	FollowNames, FollowFailover bool // the group does as the lineup says

	Remove   []string // the texts to take out
	Prefix   bool
	Failover rules.Failover
	Sources  []namesSource // every source of channels
	Short    []namesSource // those whose short names the page offers
	Slots    []int         // the places in the order of sources
	Starts   []namesStart

	// IsPreview says that the page shows what was typed, which is not saved.
	IsPreview  bool
	Rows       []previewRow
	Channels   int // how many the preview has
	Backed     int // of those, how many have a backup
	Copies     int // the copies that hide behind them
	PreviewBad string
}

// What names what the page is about.
func (d namesData) What() string {
	if d.Group != nil {
		return d.Group.Name
	}
	return d.Lineup.Name
}

// Action is where the page's form goes.
func (d namesData) Action() string {
	if d.Group != nil {
		return "/admin/lineup/groups/" + strconv.FormatInt(d.Group.ID, 10) + "/names"
	}
	return "/admin/lineup/names"
}

// SourceAt is the source in place i of the order, 0 if none.
func (d namesData) SourceAt(i int) int64 {
	if i < len(d.Failover.Sources) {
		return d.Failover.Sources[i]
	}
	return 0
}

// CopiesOptions are the choices of which channels are the same.
func (namesData) CopiesOptions() []option {
	return []option{
		{rules.ByName, "Same name, whatever its quality"},
		{rules.ByWholeName, "Exactly the same name"},
		{rules.ByGuide, "Same guide"},
	}
}

// Qualities are what a failover can prefer.
func (namesData) Qualities() []string { return rules.QualityTags }

// MaxShort is how long a source's short name can be.
func (namesData) MaxShort() int { return rules.MaxShortName }

// CanGive reports whether anybody has another playlist, and could be given
// this one.
func (d namesData) CanGive() bool {
	return slices.ContainsFunc(d.Accounts, func(c accountChoice) bool { return !c.Here })
}

// CanDelete reports whether the lineup can be deleted: nobody has it, and it
// is not the last.
func (d namesData) CanDelete() bool { return len(d.Side.Lineups) > 1 && len(d.Lineup.Accounts) == 0 }

// Same is which channels the page takes to be the same, or would once the
// switch is on.
func (d namesData) Same() string {
	if d.Failover.Copies == "" || d.Failover.Copies == rules.NoCopies {
		return rules.ByName
	}
	return d.Failover.Copies
}

// ShortText says what each source's short name is, such as "main is MA and
// two is TW."
func (d namesData) ShortText() string {
	var words []string
	for _, s := range d.Short {
		if s.Short != "" {
			words = append(words, s.Name+" is "+s.Short)
		}
	}
	switch {
	case len(words) == 0:
		return "No source has a short name yet, so its whole name is used."
	case len(words) < len(d.Short):
		return andList(words) + ". The others have none, so their whole names are used."
	}
	return andList(words) + "."
}

// PlaysText says which source a preview's channel plays, and which play when
// it does not start.
func (r previewRow) PlaysText() string {
	text, last := r.ChannelName+" on "+r.Source, r.Source
	for _, source := range r.Plays {
		if source != last {
			text, last = text+", then "+source, source
		}
	}
	return text
}

// More reports whether the preview has channels that the page does not
// list.
func (d namesData) More() bool { return d.Channels > len(d.Rows) }

// option is a choice of a select.
type option struct{ Value, Label string }

// sentNames is what the page's form holds.
type sentNames struct {
	set   store.GroupSettings
	short map[int64]string // the short names given for sources
}

// readNamesForm reads the page's form. The fields of a part that did as
// the lineup says are not in it: such a part starts from what the lineup
// says, once it no longer does.
func readNamesForm(r *http.Request, group bool, lineup store.GroupSettings) sentNames {
	f := sentNames{short: map[int64]string{}}
	for name, v := range r.PostForm {
		if id, err := strconv.ParseInt(strings.TrimPrefix(name, "short-"), 10, 64); err == nil && strings.HasPrefix(name, "short-") {
			f.short[id] = strings.TrimSpace(v[0])
		}
	}
	switch texts, ok := r.PostForm["remove"]; {
	case group && r.PostFormValue("follow_names") != "":
	case !ok:
		n := rules.Names{}
		if lineup.Names != nil {
			n = *lineup.Names
		}
		f.set.Names = &n
	default:
		n := rules.Names{Prefix: r.PostFormValue("prefix") != ""}
		for _, text := range slices.Concat(strings.Split(strings.Join(texts, "\n"), "\n"), r.PostForm["also"]) {
			if text = strings.TrimSpace(text); text != "" {
				n.Remove = append(n.Remove, text)
			}
		}
		f.set.Names = &n
	}
	switch _, ok := r.PostForm["copies"]; {
	case group && r.PostFormValue("follow_failover") != "":
	case !ok:
		o := rules.Failover{Copies: rules.NoCopies}
		if lineup.Failover != nil {
			o = *lineup.Failover
		}
		f.set.Failover = &o
	default:
		o := rules.Failover{Copies: r.PostFormValue("copies"), Prefer: r.PostFormValue("prefer")}
		// The page has a switch, whose field comes with the form whether it
		// is on or off.
		if on, ok := r.PostForm["once"]; ok && !slices.Contains(on, "1") {
			o.Copies = rules.NoCopies
		}
		for _, text := range r.PostForm["first_source"] {
			if id, err := strconv.ParseInt(text, 10, 64); err == nil && id > 0 && !slices.Contains(o.Sources, id) {
				o.Sources = append(o.Sources, id)
			}
		}
		f.set.Failover = &o
	}
	// What says nothing, where nothing above says anything either, is no
	// setting: a group then does as its lineup says, should that change.
	if n := f.set.Names; n != nil && !n.Changes() && (!group || !lineup.ChangesNames()) {
		f.set.Names = nil
	}
	if o := f.set.Failover; o != nil && !o.On() && len(o.Sources) == 0 && o.Prefer == "" && (!group || !lineup.FailsOver()) {
		f.set.Failover = nil
	}
	return f
}

// namesData reads what the page shows, with what was sent for it if
// form is not nil.
func (a *Admin) namesData(ctx context.Context, lv lineupView, groupID int64, form *sentNames, csrf string) (namesData, error) {
	lv = lineupView{Lineup: lv.Lineup, Page: 1}
	d := namesData{View: lv}
	lineup, err := a.lineupID(ctx)
	if err != nil {
		return d, err
	}
	page := sideSettings
	if groupID != 0 {
		page, lv.Group = sideCategories, &groupID
	}
	if d.Side, err = a.channelsSide(ctx, page, lv, csrf); err != nil {
		return d, err
	}
	d.Lineup, d.Name = d.Side.Current, d.Side.Current.Name
	if groupID == 0 {
		if d.Accounts, err = a.accountChoices(ctx, lineup); err != nil {
			return d, err
		}
	}
	sources, err := a.accountSources(ctx)
	if err != nil {
		return d, err
	}
	names := map[int64]string{}
	for _, s := range sources {
		names[s.ID] = s.Name
		own := s.Type == source.TypeOwn
		if own || s.Settings().HasChannels() {
			d.Sources = append(d.Sources, namesSource{ID: s.ID, Name: s.Name, Short: s.ShortName, own: own})
		}
	}

	saved, mine := d.Lineup.Settings, slices.Clone(d.Sources)
	if groupID != 0 {
		g, err := a.lineupGroup(ctx, groupID)
		if err != nil {
			return d, err
		}
		d.Group, d.View.Group, saved = &g, &g.ID, g.Settings
		// The sources that it takes categories of.
		mine = slices.DeleteFunc(mine, func(s namesSource) bool {
			return !slices.ContainsFunc(g.Categories, func(c store.GroupCategory) bool { return c.SourceID == s.ID })
		})
		if err := a.fillBrings(ctx, lineup, &d); err != nil {
			return d, err
		}
		if d.Lineup.Settings.ChangesNames() {
			d.LineupNames = namesText(*d.Lineup.Settings.Names)
		}
		if d.Lineup.Settings.FailsOver() {
			d.LineupFailover = failoverText(*d.Lineup.Settings.Failover, names)
		}
	}
	// The household's own channels have no short name.
	d.Short = slices.DeleteFunc(slices.Clone(mine), func(s namesSource) bool { return s.own })
	set, short := saved, map[int64]string(nil)
	if form != nil {
		d.IsPreview = true
		set, short = form.set, form.short
		for i, s := range d.Short {
			if v, ok := short[s.ID]; ok {
				d.Short[i].Short = v
			}
		}
	}
	d.FollowNames = d.LineupNames != "" && set.Names == nil
	d.FollowFailover = d.LineupFailover != "" && set.Failover == nil
	shown := set
	if groupID != 0 {
		shown = set.Over(d.Lineup.Settings)
	}
	if shown.Names != nil {
		d.Remove, d.Prefix = shown.Names.Remove, shown.Names.Prefix
	}
	d.Failover = rules.Failover{Copies: rules.NoCopies}
	if shown.Failover != nil {
		d.Failover = *shown.Failover
	}
	// A place for each source that the group has channels of, and always
	// for two if there are two, since channels can be moved to it.
	if len(d.Sources) > 1 {
		n := max(2, len(mine), len(d.Failover.Sources))
		for i := range min(n, len(d.Sources), rules.MaxSources) {
			d.Slots = append(d.Slots, i)
		}
	}

	p, err := a.store.PreviewGroupSettings(ctx, lineup, groupID, set, short)
	var bad *rules.Error
	if errors.As(err, &bad) {
		d.PreviewBad = bad.Error()
		return d, nil
	}
	if err != nil {
		return d, err
	}
	for _, s := range p.Starts {
		d.Starts = append(d.Starts, namesStart{Start: s})
	}
	d.Channels, d.Copies = len(p.Channels), p.Copies
	for i, c := range p.Channels {
		if len(c.Backups) > 0 {
			d.Backed++
		}
		if i >= maxPreview {
			continue
		}
		row := previewRow{PreviewChannel: c, Source: names[c.SourceID]}
		for _, b := range c.Backups {
			row.Plays = append(row.Plays, names[b.SourceID])
		}
		d.Rows = append(d.Rows, row)
	}
	return d, nil
}

// fillBrings reads what the page's group brings in.
func (a *Admin) fillBrings(ctx context.Context, lineup int64, d *namesData) error {
	if len(d.Group.Categories) == 0 {
		return nil
	}
	cats, _, err := a.store.LineupCategories(ctx, lineup, "")
	if err != nil {
		return err
	}
	listed := map[store.CategoryRef]bool{}
	for _, c := range cats {
		if c.GroupID == d.Group.ID {
			d.Brings = append(d.Brings, groupCategoryRow{LineupCategory: c, Mine: true})
			listed[c.CategoryRef] = true
		}
	}
	for _, c := range d.Group.Categories {
		if !listed[store.CategoryRef{SourceID: c.SourceID, Name: c.Name}] {
			d.Gone = append(d.Gone, c)
		}
	}
	return nil
}

// namesGroup returns the group that the page is about, 0 for the
// lineup.
func namesGroup(r *http.Request) (int64, bool) {
	text := r.PathValue("id")
	if text == "" {
		return 0, true
	}
	id, err := strconv.ParseInt(text, 10, 64)
	return id, err == nil && id > 0
}

// namesPage shows a group's names and failover, or the lineup's.
func (a *Admin) namesPage(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	a.showNames(w, r, s, http.StatusOK, nil, view{})
}

func (a *Admin) showNames(w http.ResponseWriter, r *http.Request, s store.AdminSession, status int, form *sentNames, v view) {
	id, ok := namesGroup(r)
	if !ok {
		a.notFound(w, r)
		return
	}
	lv := parseLineupView(r.URL.Query())
	if r.Method != http.MethodGet {
		lv = parseLineupView(backValues(r))
	}
	a.showNamesOf(w, r, s, status, lv, id, form, v)
}

// showNamesOf shows the page of a group, or, with id 0, of the lineup.
func (a *Admin) showNamesOf(w http.ResponseWriter, r *http.Request, s store.AdminSession, status int, lv lineupView, id int64, form *sentNames, v view) {
	data, err := a.namesData(r.Context(), lv, id, form, s.CSRFToken)
	if errors.Is(err, store.ErrNotFound) {
		a.notFound(w, r)
		return
	}
	if err != nil {
		a.log.Error("cannot show a category's or a playlist's settings", "error", err)
		a.message(w, r, http.StatusInternalServerError, "Something went wrong", "The server's log says what.", &s)
		return
	}
	if form != nil && id == 0 {
		data.Name = cmp.Or(strings.TrimSpace(r.PostFormValue("name")), data.Name)
	}
	v.Title, v.Section, v.Session, v.Data = data.What()+", what it brings in · Channels", "channels", &s, data
	if id == 0 {
		v.Title = "Settings of " + data.What() + " · Channels"
	}
	a.render(w, r, status, "names", v)
}

// namesForm saves the page's form, or, for its preview, shows what it
// would do.
func (a *Admin) namesForm(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	ctx := r.Context()
	id, ok := namesGroup(r)
	if !ok {
		a.notFound(w, r)
		return
	}
	lineup, err := a.lineupID(ctx)
	var l store.LineupInfo
	if err == nil {
		l, err = a.lineupInfo(ctx, lineup)
	}
	if errors.Is(err, store.ErrNotFound) {
		a.notFound(w, r)
		return
	}
	var form sentNames
	if err == nil {
		form = readNamesForm(r, id != 0, l.Settings)
		if r.PostFormValue("action") == "preview" {
			a.showNames(w, r, s, http.StatusOK, &form, view{})
			return
		}
		if id == 0 {
			err = a.saveLineup(ctx, r, l)
		}
		if err == nil {
			err = a.saveNames(ctx, id, form)
		}
	}
	var bad *editError
	switch {
	case errors.As(err, &bad) && bad.status == http.StatusNotFound:
		a.notFound(w, r)
	case errors.As(err, &bad):
		a.showNames(w, r, s, bad.status, &form, view{Error: bad.text})
	case err != nil:
		a.log.Error("cannot set names and failover", "error", err)
		a.showNames(w, r, s, http.StatusInternalServerError, &form, view{Error: "Something went wrong; the server's log says what."})
	case r.Header.Get("HX-Request") == "true":
		a.showNames(w, r, s, http.StatusOK, nil, view{Notice: "Saved. TVs show it now, and channels that sources add later follow it too."})
	default:
		lv := parseLineupView(backValues(r)).In()
		http.Redirect(w, r, string(lv.NamesURL(id)), http.StatusSeeOther)
	}
}

// saveLineup saves what the lineup's own page holds beside its names and
// failover: its name, and the accounts that are given it.
func (a *Admin) saveLineup(ctx context.Context, r *http.Request, l store.LineupInfo) error {
	if name, ok := r.PostForm["name"]; ok && strings.TrimSpace(name[0]) != l.Name {
		if err := a.renameLineup(ctx, l.ID, name[0]); err != nil {
			return err
		}
	}
	return a.giveLineup(ctx, r, l.ID)
}

// saveNames saves the page's form: the short names that changed, then
// the settings.
func (a *Admin) saveNames(ctx context.Context, groupID int64, form sentNames) error {
	sources, err := a.store.Sources(ctx)
	if err != nil {
		return err
	}
	for _, s := range sources {
		if short, ok := form.short[s.ID]; ok && short != s.ShortName {
			if err := a.setSourceShortName(ctx, s.ID, short); err != nil {
				return err
			}
		}
	}
	return a.changeSettings(ctx, groupID, func(set *store.GroupSettings) { *set = form.set })
}

// lineupInfo returns a lineup with its settings, or store.ErrNotFound.
func (a *Admin) lineupInfo(ctx context.Context, id int64) (store.LineupInfo, error) {
	all, err := a.store.Lineups(ctx)
	if err != nil {
		return store.LineupInfo{}, err
	}
	for _, l := range all {
		if l.ID == id {
			return l, nil
		}
	}
	return store.LineupInfo{}, store.ErrNotFound
}

// NamesURL returns the address of the page of a group's names and
// failover, or, with group 0, of the lineup's (D186).
func (lv lineupView) NamesURL(id int64) template.URL {
	u := "/admin/lineup/names"
	if id != 0 {
		u = "/admin/lineup/groups/" + strconv.FormatInt(id, 10) + "/names"
	}
	if lv.Lineup != 0 {
		u += "?lineup=" + strconv.FormatInt(lv.Lineup, 10)
	}
	return template.URL(u)
}

// SettingsText says what a group's names and failover do, its own or its
// lineup's, for the title of the button that opens them; "" for nothing.
func (d lineupData) SettingsText(g store.LineupGroup) string {
	set := g.Settings.Over(d.Current.Settings)
	var did []string
	if set.ChangesNames() {
		did = append(did, namesText(*set.Names))
	}
	if set.FailsOver() {
		did = append(did, "shows "+copiesText(set.Failover.Copies)+" once")
	}
	if len(did) == 0 {
		return ""
	}
	return g.Name + " " + andList(did)
}

// The API.

// apiNames are the names' settings of a group or a lineup.
type apiNames struct {
	Remove []string `json:"remove"`
	Prefix bool     `json:"prefix"`
}

// apiFailover is the failover of a group or a lineup.
type apiFailover struct {
	Copies  string  `json:"copies"`
	Sources []int64 `json:"sources"`
	Prefer  string  `json:"prefer"`
}

// settingsBody returns settings as the API shows them, null for what says
// nothing.
func settingsBody(set store.GroupSettings) (*apiNames, *apiFailover) {
	var n *apiNames
	if set.Names != nil {
		n = &apiNames{Remove: append([]string{}, set.Names.Remove...), Prefix: set.Names.Prefix}
	}
	var f *apiFailover
	if set.Failover != nil {
		f = &apiFailover{Copies: set.Failover.Copies, Sources: append([]int64{}, set.Failover.Sources...), Prefer: set.Failover.Prefer}
	}
	return n, f
}

// apiSettingsChange is what a request says of names and failover: nothing where
// a field is left out, and that the group does as its lineup says, or that
// the lineup says nothing, where it is null.
type apiSettingsChange struct {
	Names    json.RawMessage `json:"names"`
	Failover json.RawMessage `json:"failover"`
}

// given reports whether the request says anything.
func (c apiSettingsChange) given() bool { return c.Names != nil || c.Failover != nil }

// change returns what the request does to settings.
func (c apiSettingsChange) change() (func(*store.GroupSettings), error) {
	read := func(raw json.RawMessage, v any) (null bool, err error) {
		if string(raw) == "null" {
			return true, nil
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		return false, dec.Decode(v)
	}
	var n *rules.Names
	var f *rules.Failover
	if c.Names != nil {
		var body apiNames
		null, err := read(c.Names, &body)
		if err != nil {
			return nil, badEdit(http.StatusBadRequest, "bad_settings", `names is {"remove": ["UK |"], "prefix": true}, or null.`)
		}
		if !null {
			n = &rules.Names{Remove: body.Remove, Prefix: body.Prefix}
		}
	}
	if c.Failover != nil {
		var body apiFailover
		null, err := read(c.Failover, &body)
		if err != nil {
			return nil, badEdit(http.StatusBadRequest, "bad_settings",
				`failover is {"copies": "exact", "sources": [2, 1], "prefer": "HD"}, or null.`)
		}
		if !null {
			f = &rules.Failover{Copies: body.Copies, Sources: body.Sources, Prefer: body.Prefer}
		}
	}
	return func(set *store.GroupSettings) {
		if c.Names != nil {
			set.Names = n
		}
		if c.Failover != nil {
			set.Failover = f
		}
	}, nil
}

// apiPreviewChannel is a channel of a preview.
type apiPreviewChannel struct {
	ID          int64              `json:"id"`
	GroupID     *int64             `json:"group_id"`
	Name        string             `json:"name"`
	ChannelName string             `json:"channel_name"`
	SourceID    int64              `json:"source_id"`
	Source      string             `json:"source"`
	Hidden      bool               `json:"hidden"`
	Backups     []apiPreviewBackup `json:"backups"`
}

type apiPreviewBackup struct {
	ChannelID   int64  `json:"channel_id"`
	ChannelName string `json:"channel_name"`
	SourceID    int64  `json:"source_id"`
	Source      string `json:"source"`
}

// apiNameMark is what many of the names start with.
type apiNameMark struct {
	Text  string `json:"text"`
	Names int    `json:"names"`
}

// apiPreviewSettings shows what settings that are not saved would do to a
// group's channels, or a lineup's. What the request leaves out is as
// saved.
func (a *Admin) apiPreviewSettings(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	ctx := r.Context()
	var groupID int64
	var err error
	if r.PathValue("id") != "" {
		if groupID, err = pathID(r); a.editAnswer(w, err) {
			return
		}
	}
	var body apiSettingsChange
	if !readJSON(w, r, &body) {
		return
	}
	change, err := body.change()
	if a.editAnswer(w, err) {
		return
	}
	lineup, err := a.lineupID(ctx)
	if a.editAnswer(w, err) {
		return
	}
	var set store.GroupSettings
	if groupID == 0 {
		var l store.LineupInfo
		if l, err = a.lineupInfo(ctx, lineup); a.editAnswer(w, lineupError(err)) {
			return
		}
		set = l.Settings
	} else {
		var g store.LineupGroup
		if g, err = a.lineupGroup(ctx, groupID); a.editAnswer(w, lineupStoreError(err, "category")) {
			return
		}
		set = g.Settings
	}
	change(&set)
	p, err := a.store.PreviewGroupSettings(ctx, lineup, groupID, set, nil)
	if a.editAnswer(w, settingsError(err)) {
		return
	}
	sources, err := a.accountSources(ctx)
	if a.editAnswer(w, err) {
		return
	}
	names := map[int64]string{}
	for _, s := range sources {
		names[s.ID] = s.Name
	}
	out := struct {
		Channels  []apiPreviewChannel `json:"channels"`
		Total     int                 `json:"total"`
		Copies    int                 `json:"copies"`
		NameMarks []apiNameMark       `json:"name_marks"`
	}{Channels: []apiPreviewChannel{}, Total: len(p.Channels), Copies: p.Copies, NameMarks: []apiNameMark{}}
	for _, c := range p.Channels[:min(len(p.Channels), maxAPIPreview)] {
		row := apiPreviewChannel{ID: c.EntryID, Name: c.Name, ChannelName: c.ChannelName, SourceID: c.SourceID, Source: names[c.SourceID],
			Hidden: c.Hidden, Backups: []apiPreviewBackup{}}
		if c.GroupID != 0 {
			row.GroupID = &c.GroupID
		}
		for _, b := range c.Backups {
			row.Backups = append(row.Backups, apiPreviewBackup{b.ChannelID, b.ChannelName, b.SourceID, names[b.SourceID]})
		}
		out.Channels = append(out.Channels, row)
	}
	for _, s := range p.Starts {
		out.NameMarks = append(out.NameMarks, apiNameMark{s.Text, s.Names})
	}
	writeJSON(w, http.StatusOK, out)
}
