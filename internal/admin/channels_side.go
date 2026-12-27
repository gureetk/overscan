// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"html/template"
	"net/url"
	"strconv"
	"strings"

	"overscan.gureet.ca/internal/store"
)

// The side of the Channels pages (D188): the playlist that they show and who
// has it, its categories, and the lists of what needs sorting out. In the
// pages a lineup is a playlist and its groups are categories; the store and
// the API keep their names.

// channelsSide is what the side shows.
type channelsSide struct {
	View    lineupView // the lineup, with the group or list that is open
	Page    string     // the page that is open: one of the sidePage constants
	Lineups []store.LineupInfo
	Current store.LineupInfo
	Groups  []store.LineupGroup // in the order devices see them
	Counts  store.EntryCounts
	Own     int // the household's own channels
	CSRF    string
	lineupSeen
}

// The pages that the side knows about.
const (
	sideList       = "list"
	sideGuide      = "guide"      // the TV guide
	sideCategories = "categories" // what a category brings in, and its names
	sideRules      = "rules"
	sideSettings   = "settings" // the playlist's settings
	sideNew        = "new"      // a new playlist
	sideOwn        = "own"
)

// channelsSide reads the side of a page.
func (a *Admin) channelsSide(ctx context.Context, page string, lv lineupView, csrf string) (channelsSide, error) {
	d := channelsSide{View: lv, Page: page, CSRF: csrf}
	lineup, err := a.lineupID(ctx)
	if err != nil {
		return d, err
	}
	if d.Lineups, err = a.store.Lineups(ctx); err != nil {
		return d, err
	}
	for _, l := range d.Lineups {
		if l.ID == lineup {
			d.Current = l
		}
	}
	if d.lineupSeen, err = a.lineupSeen(ctx, lineup); err != nil {
		return d, err
	}
	if d.Groups, err = a.store.LineupGroups(ctx, lineup); err != nil {
		return d, err
	}
	if d.Counts, err = a.store.CountEntries(ctx, lineup, nil); err != nil {
		return d, err
	}
	own, err := a.store.OwnChannels(ctx)
	d.Own = len(own)
	return d, err
}

// WhoText says who has the playlist, such as "Household and Upstairs see
// this one."
func (d channelsSide) WhoText() string {
	var names []string
	for _, v := range d.Viewers {
		names = append(names, v.Account)
	}
	switch len(names) {
	case 0:
		return "Nobody has this one yet."
	case 1:
		return names[0] + " sees this one."
	}
	return andList(names) + " see this one."
}

// sideLink is a line of the side.
type sideLink struct {
	Name    string
	URL     template.URL
	Count   int
	Current bool
	Bad     bool // the count says that something is wrong
	Locked  bool
	Hidden  bool
	Group   int64
}

// linkTo returns the address of a group, or -1 for every channel, in the
// view that is open: the list, or what a category brings in.
func (d channelsSide) linkTo(group int64) template.URL {
	if d.Page == sideGuide {
		return d.View.GuideURL(group)
	}
	if d.Page == sideCategories {
		if group == -1 {
			return d.View.GroupsURL()
		}
		if group > 0 {
			return d.View.NamesURL(group)
		}
	}
	return d.View.GroupURL(group)
}

// onGroups says that the page shows every channel or a group, and not a
// list of what to sort out or a page of its own.
func (d channelsSide) onGroups() bool {
	return (d.Page == sideList || d.Page == sideGuide || d.Page == sideCategories) && d.View.Show == ""
}

// AllLink leads to every channel.
func (d channelsSide) AllLink() sideLink {
	return sideLink{Name: "All channels", URL: d.linkTo(-1), Count: d.Counts.Shown, Current: d.Page != sideCategories && d.onGroups() && d.View.Group == nil}
}

// GroupLinks lead to the categories.
func (d channelsSide) GroupLinks() []sideLink {
	var out []sideLink
	for _, g := range d.Groups {
		l := sideLink{Name: g.Name, URL: d.linkTo(g.ID), Count: g.Shown, Current: d.onGroups() && d.View.IsGroup(g.ID),
			Locked: g.Locked, Hidden: g.Hidden, Group: g.ID}
		if g.ID == 0 {
			l.Name = "In no category"
		}
		out = append(out, l)
	}
	return out
}

// SortOut lead to the lists of what to sort out, those that hold anything
// or are open.
func (d channelsSide) SortOut() []sideLink {
	var out []sideLink
	for _, l := range []struct {
		list store.EntryList
		n    int
	}{{store.EntriesFailing, d.Counts.Failing}, {store.EntriesNoGuide, d.Counts.NoGuide}, {store.EntriesNoLogo, d.Counts.NoLogo},
		{store.EntriesHidden, d.Counts.Hidden}} {
		open := d.Page == sideList && d.View.Show == l.list
		if l.n == 0 && !open {
			continue
		}
		out = append(out, sideLink{Name: listNames[l.list], URL: d.View.ListURL(l.list), Count: l.n, Current: open,
			Bad: l.list == store.EntriesFailing && l.n > 0})
	}
	return out
}

// listNames are the lists of entries as the side names them.
var listNames = map[store.EntryList]string{
	store.EntriesFailing: "Not starting",
	store.EntriesNoGuide: "No guide",
	store.EntriesNoLogo:  "No logo",
	store.EntriesHidden:  "Hidden",
	store.EntriesCopies:  "Copies",
}

// ManyGroups says that there are enough categories for a field that finds
// one.
func (d channelsSide) ManyGroups() bool { return len(d.Groups) > 15 }

// SettingsURL is the page of the playlist's settings, and NewURL the one
// that makes another.
func (d channelsSide) SettingsURL() template.URL { return d.View.NamesURL(0) }

// NewURL: see SettingsURL.
func (d channelsSide) NewURL() template.URL { return d.View.inLineupURL("/admin/lineups/new") }

// PickURL is where the choice of a playlist goes: the page that is open.
func (d channelsSide) PickURL() template.URL {
	switch d.Page {
	case sideGuide:
		return "/admin/lineup/guide"
	case sideCategories:
		return "/admin/lineup/groups"
	case sideRules:
		return "/admin/lineup/rules"
	case sideSettings:
		return "/admin/lineup/names"
	}
	return "/admin/lineup"
}

// Ways lists the views of what is open: the channels one below the other,
// what the categories bring in, and the rules.
func (d channelsSide) Ways() []sideLink {
	list, guide, cats := d.View.GroupURL(-1), d.View.GuideURL(-1), d.View.GroupsURL()
	if g := d.View.Group; g != nil {
		list, guide = d.View.GroupURL(*g), d.View.GuideURL(*g)
		if *g > 0 {
			cats = d.View.NamesURL(*g)
		}
	}
	return []sideLink{
		{Name: "List", URL: list, Current: d.Page == sideList},
		{Name: "TV guide", URL: guide, Current: d.Page == sideGuide},
		{Name: "Categories", URL: cats, Current: d.Page == sideCategories},
		{Name: "Rules", URL: d.View.RulesURL(), Count: d.Current.Rules, Current: d.Page == sideRules},
	}
}

// inLineupURL adds the lineup that the view shows to a path.
func (lv lineupView) inLineupURL(path string) template.URL {
	if lv.Lineup != 0 {
		path += "?lineup=" + strconv.FormatInt(lv.Lineup, 10)
	}
	return template.URL(path)
}

// GuideURL returns the address of the TV guide of a group's channels; -1 for
// all.
func (lv lineupView) GuideURL(id int64) template.URL {
	to := lineupView{Lineup: lv.Lineup, Page: 1}
	if id >= 0 {
		to.Group = &id
	}
	return tvView{lineupView: to}.URL()
}

// GroupsURL returns the address of the page of what every category brings
// in.
func (lv lineupView) GroupsURL() template.URL { return lv.inLineupURL("/admin/lineup/groups") }

// ListURL returns the address of a list of the lineup's channels.
func (lv lineupView) ListURL(list store.EntryList) template.URL {
	to := lineupView{Lineup: lv.Lineup, Show: list, Page: 1}
	return to.URL(0)
}

// backQuery is the part of an address that leads a page back to the view.
func (lv lineupView) backQuery() string {
	return url.Values{"back": {string(lv.URL(0))}}.Encode()
}

// shortList joins words as andList does, with at most limit of them: the
// last then counts the others.
func shortList(words []string, limit int) string {
	if len(words) <= limit {
		return andList(words)
	}
	return strings.Join(words[:limit-1], ", ") + " and " + count(len(words)-limit+1) + " more"
}
