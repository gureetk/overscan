// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"net/http"

	"overscan.gureet.ca/internal/store"
)

// The admin's seven tabs (D187), along the top, or on a phone along the
// bottom: what each opens, and which pages belong to it.

// movedTo leads from where a page was before D187 to where it is.
func movedTo(path string) func(http.ResponseWriter, *http.Request, store.AdminSession) {
	return func(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
		http.Redirect(w, r, path, http.StatusFound)
	}
}

// tab is one of the admin's tabs.
type tab struct {
	Key  string
	Name string
	Path string // what the tab opens
}

var tabs = []tab{
	{"home", "Home", "/admin/"},
	{"channels", "Channels", "/admin/lineup"},
	{"library", "Library", "/admin/movies"},
	{"recordings", "Recordings", "/admin/recordings"},
	{"people", "People", "/admin/devices"},
	{"sources", "Sources", "/admin/sources"},
	{"settings", "Settings", "/admin/settings"},
}

// tabPage is a page that a tab holds beside others, as the tab names it.
// Its key is the section that its view gives.
type tabPage struct {
	Key  string
	Name string
	Path string
}

// tabPages are the pages of the tabs that hold several, by tab. Settings
// lists its own at the side of its pages.
var tabPages = map[string][]tabPage{
	"channels": {{"lineup", "Live TV", "/admin/lineup"}, {"own", "Made here", "/admin/channels"}},
	"library":  {{"movies", "Films", "/admin/movies"}, {"series", "Series", "/admin/series"}},
	"people":   {{"devices", "Devices", "/admin/devices"}, {"accounts", "Accounts", "/admin/accounts"}},
	"sources":  {{"sources", "Sources", "/admin/sources"}, {"guides", "Guides", "/admin/guides"}, {"logos", "Logos", "/admin/logos"}},
}

// Tab returns the tab that the view's page belongs to, or nil for a page
// of none, such as one that only says that something went wrong.
func (v view) Tab() *tab {
	key := v.Section
	for t, pages := range tabPages {
		for _, p := range pages {
			if p.Key == v.Section {
				key = t
			}
		}
	}
	for i := range tabs {
		if tabs[i].Key == key {
			return &tabs[i]
		}
	}
	return nil
}

// InTab reports whether the view's page belongs to the tab key.
func (v view) InTab(key string) bool {
	t := v.Tab()
	return t != nil && t.Key == key
}

// Views returns the pages of the view's tab, for a tab that holds several
// and does not list them at the side of its pages.
func (v view) Views() []tabPage {
	if t := v.Tab(); t != nil {
		return tabPages[t.Key]
	}
	return nil
}
