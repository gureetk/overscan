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
	{"people", "People", "/admin/accounts/1"},
	{"sources", "Sources", "/admin/sources"},
	{"settings", "Settings", "/admin/settings"},
}

// Tab returns the tab that the view's page belongs to, or nil for a page
// of none, such as one that only says that something went wrong.
func (v view) Tab() *tab {
	for i := range tabs {
		if tabs[i].Key == v.Section {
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
