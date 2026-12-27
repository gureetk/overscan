// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"cmp"
	"context"
	"errors"
	"html/template"
	"net/http"
	"strconv"
	"strings"

	"overscan.gureet.ca/internal/rules"
	"overscan.gureet.ca/internal/store"
)

// The categories of a playlist (D188): the panel of a category's settings
// beside its channels, the page of every category with what it brings in,
// and the pages of the playlist itself: its settings, and a new one.

// groupPanel is what the panel of a group's settings shows.
type groupPanel struct {
	G                store.LineupGroup
	View             lineupView
	CSRF             string
	Others           []store.LineupGroup // to merge it into, by name
	TranscodeOptions []transcodeOption
	Deletable        bool
	Names            string // what is done to its channels' names, and which play first
}

// Transcode is the group's own setting as its select names it.
func (p groupPanel) Transcode() string { return transcodeValue(p.G.Transcode) }

// CountText counts the group's channels.
func (p groupPanel) CountText() string {
	n := p.G.Channels
	switch {
	case n == 0:
		return "No channels yet."
	case p.G.Shown == n:
		return count(n) + " " + plural(n, "channel") + "."
	}
	return count(n) + " " + plural(n, "channel") + ", " + count(p.G.Shown) + " shown."
}

// groupPanel returns the panel of a group's settings.
func (d lineupData) groupPanel(g store.LineupGroup) *groupPanel {
	p := &groupPanel{G: g, View: d.View, CSRF: d.CSRF, TranscodeOptions: d.GroupTranscodeOptions(), Deletable: d.Deletable(g), Names: d.SettingsText(g)}
	for _, o := range d.ByName {
		if o.ID != g.ID {
			p.Others = append(p.Others, o)
		}
	}
	return p
}

// groupPanelPage serves the panel of a group's settings, for htmx to put
// beside the channels.
func (a *Admin) groupPanelPage(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		a.notFound(w, r)
		return
	}
	data, err := a.lineupData(r.Context(), parseLineupView(r.URL.Query()), s.CSRFToken, false)
	if err != nil {
		a.log.Error("cannot show a category's settings", "error", err)
		http.Error(w, "Something went wrong; the server's log says what.", http.StatusInternalServerError)
		return
	}
	for _, g := range data.ByName {
		if g.ID == id {
			a.fragment(w, r, http.StatusOK, "lineup", "group-panel-fragment", view{Session: &s, Data: data.groupPanel(g)})
			return
		}
	}
	a.notFound(w, r)
}

// saveGroup saves the panel of a group's settings: its name, its first
// number, whether it shows and is locked, and what is converted of its
// channels. It says what it did.
func (a *Admin) saveGroup(r *http.Request, id int64) (string, error) {
	ctx := r.Context()
	g, err := a.lineupGroup(ctx, id)
	if err != nil {
		return "", lineupStoreError(err, "category")
	}
	name, err := checkName(r.PostFormValue("name"), "category", maxGroupName)
	if err != nil {
		return "", err
	}
	from, err := numbersFromForm(r)
	if err != nil {
		return "", err
	}
	convert, err := parseTranscodeValue(r.PostFormValue("transcode"))
	if err != nil {
		return "", err
	}
	hidden, locked := r.PostFormValue("shown") == "", r.PostFormValue("locked") != ""
	changed := false
	for _, c := range []struct {
		differs bool
		save    func() error
	}{
		{name != g.Name, func() error { return a.renameGroup(ctx, id, name) }},
		{hidden != g.Hidden, func() error { return a.hideGroup(ctx, id, hidden) }},
		{locked != g.Locked, func() error { return a.lockGroup(ctx, id, locked) }},
		{from != g.NumbersFrom, func() error { return a.setNumbersFrom(ctx, id, from) }},
		{convert != g.Transcode, func() error { return a.setGroupTranscode(ctx, id, convert) }},
	} {
		if !c.differs {
			continue
		}
		if err := c.save(); err != nil {
			return "", err
		}
		changed = true
	}
	if !changed {
		return "Nothing to change.", nil
	}
	return "Saved " + name + ".", nil
}

// groupsData is what the page of every category shows.
type groupsData struct {
	View lineupView
	Side channelsSide
	Rows []groupRow
	CSRF string
}

// groupRow is a category on that page.
type groupRow struct {
	store.LineupGroup
	Brings string // the sources' categories that it brings in
	Names  string // what is done to its channels' names, and which play first
}

// bringsText names what a category brings in, such as "News from main, and
// News and talk from two".
func bringsText(cats []store.GroupCategory) string {
	// The sources that have a category of the same name are named together.
	from := map[string][]string{}
	var names []string
	for _, c := range cats {
		name := cmp.Or(c.Name, "Channels without a category")
		if from[name] == nil {
			names = append(names, name)
		}
		from[name] = append(from[name], c.Source)
	}
	if len(names) == 0 {
		return "Nothing yet"
	}
	words := make([]string, len(names))
	for i, name := range names {
		words[i] = name + " from " + andList(from[name])
	}
	return shortList(words, 4)
}

// groupsPage shows every category of the lineup, with what it brings in.
func (a *Admin) groupsPage(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	a.showGroups(w, r, s, http.StatusOK, parseLineupView(r.URL.Query()).In(), view{})
}

func (a *Admin) showGroups(w http.ResponseWriter, r *http.Request, s store.AdminSession, status int, lv lineupView, v view) {
	d := groupsData{View: lv, CSRF: s.CSRFToken}
	var err error
	if d.Side, err = a.channelsSide(r.Context(), sideCategories, lv, s.CSRFToken); err != nil {
		a.log.Error("cannot show the playlist's categories", "error", err)
		a.message(w, r, http.StatusInternalServerError, "Something went wrong", "The server's log says what.", &s)
		return
	}
	texts := lineupData{Current: d.Side.Current}
	for _, g := range d.Side.Groups {
		if g.ID != 0 {
			d.Rows = append(d.Rows, groupRow{LineupGroup: g, Brings: bringsText(g.Categories), Names: texts.SettingsText(g)})
		}
	}
	v.Title, v.Section, v.Session, v.Data = "Categories · Channels", "channels", &s, d
	a.render(w, r, status, "groups", v)
}

// groupsDone finishes a change from the page of every category.
func (a *Admin) groupsDone(w http.ResponseWriter, r *http.Request, s store.AdminSession, lv lineupView, err error, notice string) {
	var bad *editError
	switch {
	case errors.As(err, &bad):
		a.showGroups(w, r, s, bad.status, lv, view{Error: bad.text})
	case err != nil:
		a.log.Error("cannot change the playlist's categories", "error", err)
		a.showGroups(w, r, s, http.StatusInternalServerError, lv, view{Error: "Something went wrong; the server's log says what."})
	case r.Header.Get("HX-Request") == "true":
		w.Header().Set("HX-Replace-Url", string(lv.GroupsURL()))
		a.showGroups(w, r, s, http.StatusOK, lv, view{Notice: notice})
	default:
		http.Redirect(w, r, string(lv.GroupsURL()), http.StatusSeeOther)
	}
}

// categoryDone finishes a change of what the view's group brings in, on the
// page that shows it.
func (a *Admin) categoryDone(w http.ResponseWriter, r *http.Request, s store.AdminSession, lv lineupView, notice string) {
	to := lv.NamesURL(*lv.Group)
	if r.Header.Get("HX-Request") != "true" {
		http.Redirect(w, r, string(to), http.StatusSeeOther)
		return
	}
	w.Header().Set("HX-Replace-Url", string(to))
	a.showNamesOf(w, r, s, http.StatusOK, lv, *lv.Group, nil, view{Notice: notice})
}

// accountChoice is an account that can be given a playlist.
type accountChoice struct {
	ID   int64
	Name string
	Has  string // the playlist that it has now
	Here bool   // which is the one shown
}

// accountChoices lists the accounts, for the pages that give them a
// playlist.
func (a *Admin) accountChoices(ctx context.Context, lineup int64) ([]accountChoice, error) {
	accounts, err := a.store.Accounts(ctx)
	if err != nil {
		return nil, err
	}
	all, err := a.store.Lineups(ctx)
	if err != nil {
		return nil, err
	}
	names := map[int64]string{}
	for _, l := range all {
		names[l.ID] = l.Name
	}
	var out []accountChoice
	for _, acct := range accounts {
		out = append(out, accountChoice{ID: acct.ID, Name: acct.Name, Has: names[acct.LineupID], Here: acct.LineupID == lineup})
	}
	return out, nil
}

// giveLineup gives the ticked accounts of a form the lineup.
func (a *Admin) giveLineup(ctx context.Context, r *http.Request, lineup int64) error {
	for _, v := range r.PostForm["account"] {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return badEdit(http.StatusBadRequest, "bad_account", "Choose who gets the playlist.")
		}
		if _, err := a.setAccountLineup(ctx, id, lineup); err != nil {
			return err
		}
	}
	return nil
}

// newLineupData is what the page that makes a playlist shows.
type newLineupData struct {
	View     lineupView
	Side     channelsSide
	Accounts []accountChoice
	CSRF     string
	// What was typed, after a mistake, or what the page starts with.
	Name   string
	Copy   bool
	CopyOf int64
	Prefix bool
	Once   bool
	Ticked map[int64]bool
}

// newLineupPage shows the form that makes a playlist; copy=1 has it start as
// a copy of the one shown.
func (a *Admin) newLineupPage(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	lineup, err := a.lineupID(r.Context())
	if err != nil {
		a.log.Error("cannot show the form of a new playlist", "error", err)
		a.message(w, r, http.StatusInternalServerError, "Something went wrong", "The server's log says what.", &s)
		return
	}
	a.showNewLineup(w, r, s, http.StatusOK, newLineupData{Copy: r.URL.Query().Get("copy") != "", CopyOf: lineup, Once: true}, view{})
}

func (a *Admin) showNewLineup(w http.ResponseWriter, r *http.Request, s store.AdminSession, status int, d newLineupData, v view) {
	ctx := r.Context()
	d.View, d.CSRF = parseLineupView(r.URL.Query()).In(), s.CSRFToken
	if r.Method != http.MethodGet {
		d.View = parseLineupView(backValues(r)).In()
	}
	var err error
	if d.Side, err = a.channelsSide(ctx, sideNew, d.View, s.CSRFToken); err == nil {
		d.Accounts, err = a.accountChoices(ctx, 0)
	}
	if err != nil {
		a.log.Error("cannot show the form of a new playlist", "error", err)
		a.message(w, r, http.StatusInternalServerError, "Something went wrong", "The server's log says what.", &s)
		return
	}
	v.Title, v.Section, v.Session, v.Data = "New playlist · Channels", "channels", &s, d
	a.render(w, r, status, "lineup-new", v)
}

// newLineupForm makes a playlist: of the household's own categories, empty
// until they are filled, or a copy of one that there is.
func (a *Admin) newLineupForm(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	ctx := r.Context()
	d := newLineupData{Name: strings.TrimSpace(r.PostFormValue("name")), Copy: r.PostFormValue("start") == "copy",
		Prefix: r.PostFormValue("prefix") != "", Once: r.PostFormValue("once") != "", Ticked: map[int64]bool{}}
	d.CopyOf, _ = strconv.ParseInt(r.PostFormValue("copy_of"), 10, 64)
	for _, v := range r.PostForm["account"] {
		if id, err := strconv.ParseInt(v, 10, 64); err == nil {
			d.Ticked[id] = true
		}
	}
	var id int64
	var err error
	if d.Copy {
		id, err = a.copyLineup(ctx, d.CopyOf, d.Name)
	} else {
		if id, err = a.newLineup(ctx, d.Name, ""); err == nil && (d.Prefix || d.Once) {
			err = a.changeSettings(inLineup(ctx, id), 0, func(set *store.GroupSettings) {
				if d.Prefix {
					set.Names = &rules.Names{Prefix: true}
				}
				if d.Once {
					set.Failover = &rules.Failover{Copies: rules.ByName}
				}
			})
		}
	}
	if err == nil {
		err = a.giveLineup(ctx, r, id)
	}
	var bad *editError
	switch {
	case errors.As(err, &bad):
		a.showNewLineup(w, r, s, bad.status, d, view{Error: bad.text})
		return
	case err != nil:
		a.log.Error("cannot make a playlist", "error", err)
		a.showNewLineup(w, r, s, http.StatusInternalServerError, d, view{Error: "Something went wrong; the server's log says what."})
		return
	}
	lv := lineupView{Lineup: id, Page: 1}
	r = r.WithContext(inLineup(ctx, id))
	if d.Copy {
		a.lineupDoneAt(w, r, s, lv, nil, "Made the playlist "+d.Name+", a copy of "+a.lineupName(ctx, d.CopyOf)+".", panelOpen{})
		return
	}
	a.groupsDone(w, r, s, lv, nil, "Made the playlist "+d.Name+". Add a category to it, then choose what the category brings in from your sources.")
}

// CopyURL is the address of the page that makes a copy of the lineup shown.
func (lv lineupView) CopyURL() template.URL {
	u := string(lv.inLineupURL("/admin/lineups/new"))
	if strings.Contains(u, "?") {
		return template.URL(u + "&copy=1")
	}
	return template.URL(u + "?copy=1")
}
