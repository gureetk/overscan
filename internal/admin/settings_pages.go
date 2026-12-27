// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"cmp"
	"context"
	"errors"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"overscan.gureet.ca/internal/store"
	"overscan.gureet.ca/internal/tmdb"
)

// The Settings tab holds what applies to the whole server, a page for each
// kind of it (D59, D187): what Overscan does to a stream on its way to a
// box, converting, the parental PIN and what sources' marks for adults do
// (D86), how boxes look (D97) and where they show radio stations (D87),
// TMDB's key (D88), facts about the server, its backups, the
// administrator's sign-in, and help with the support bundle.

// settingsPage is a page of the Settings tab.
type settingsPage struct {
	Key  string
	Name string
	Path string
}

// settingsPages are the pages of the Settings tab, in the order of the list
// at their side. The first is the one that the tab opens, but on a phone,
// where the tab opens the list.
var settingsPages = []settingsPage{
	{"playback", "Playback", "/admin/settings/playback"},
	{"converting", "Converting", "/admin/settings/converting"},
	{"parental", "Parental lock", "/admin/settings/parental"},
	{"tv", "On the TV", "/admin/settings/tv"},
	{"details", "Film details", "/admin/settings/details"},
	{"server", "This server", "/admin/settings/server"},
	{"backups", "Backups", "/admin/settings/backups"},
	{"sign-in", "Your sign-in", "/admin/settings/sign-in"},
	{"help", "Help", "/admin/settings/help"},
}

// settingsForms says which page holds the form that posts to
// /admin/settings/ and its key. The forms of Converting and of Recordings
// answer for themselves.
var settingsForms = map[string]string{
	"shared": "playback", "timeshift": "playback", "repair": "playback", "repair-hls": "playback", "convert": "playback",
	"pin": "parental", "adult": "parental",
	"themes": "tv", "radio": "tv",
	"tmdb": "details", "tmdb-pictures": "details",
}

// settingsData is what the pages of the Settings tab show.
type settingsData struct {
	RepairDefault   bool            // channels are repaired unless they say otherwise (D58)
	RepairHLS       bool            // repaired channels whose address is HLS are made one stream (D61)
	CanRepair       bool            // there is an ffmpeg to repair them with (D57)
	FFmpeg          string          // which ffmpeg, as the server found it
	ConvertSound    bool            // films whose sound or file a box cannot play go through ffmpeg (D68, D78)
	CanConvert      bool            // there are ffmpeg and ffprobe to convert films with (D68)
	PINSet          bool            // the household has a parental PIN (D55)
	Locks           int             // locked groups, and channels locked one by one
	LibraryLocks    int             // locked shelves of films and series, and titles locked one by one (D85)
	Adult           string          // what sources' marks for adults do (D86)
	RadioApart      bool            // boxes show radio stations on their Radio screen alone (D87)
	RadioStations   int             // radio stations that the sources list
	TMDBKeySet      bool            // the administrator gave a key for TMDB (D88)
	TMDBLanguage    string          // the language TMDB is asked in, "" for its own
	TMDBFound       int             // folders' titles that TMDB found
	TMDBMissed      int             // and that it had no match for
	TMDBNotice      string          // the notice TMDB asks applications to show
	TMDBPictures    bool            // providers' titles take TMDB's pictures where theirs want replacing (D143)
	TMDBFilled      int             // titles that show TMDB's pictures
	PicturesFailing int             // providers' pictures recorded as not loading
	Timeshift       int             // the minutes of a box's live channel the server keeps; 0 while timeshift is off (D92)
	SharedTuner     bool            // one connection to a source serves every screen that plays a channel (D93)
	Themes          []themeRow      // the installed themes, by name (D97)
	HouseholdTheme  int64           // the household's theme, 0 for Overscan's own
	Profiles        []store.Profile // the household's profiles, for their own themes
	Facts           []Fact
	Started         time.Time
	Captured        int    // kinds of request that Overscan did not understand
	Zone            string // the time zone of the pages' times
	Portal          string // the address a MAG box loads
	StalkerPortal   string // the address a Stalker client is given
}

// settingsPage shows a page of the Settings tab: the one named, or the
// first.
func (a *Admin) settingsPage(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	key := r.PathValue("page")
	if key == "" {
		a.showSettings(w, r, s, http.StatusOK, view{Page: settingsPages[0].Key, Index: true})
		return
	}
	if !slices.ContainsFunc(settingsPages, func(p settingsPage) bool { return p.Key == key }) {
		a.notFound(w, r)
		return
	}
	a.showSettings(w, r, s, http.StatusOK, view{Page: key})
}

// showSettings renders the page of the Settings tab that v names, with its
// alerts.
func (a *Admin) showSettings(w http.ResponseWriter, r *http.Request, s store.AdminSession, status int, v view) {
	d, err := a.settings(r)
	if err != nil {
		a.log.Error("cannot read the settings", "error", err)
		a.message(w, r, http.StatusInternalServerError, "Settings", "Something went wrong; the server's log says what.", &s)
		return
	}
	v.Title, v.Section, v.Session, v.Data = "Settings", "settings", &s, d
	for _, p := range settingsPages {
		if p.Key == v.Page {
			v.Title = p.Name + ", Settings"
		}
	}
	a.render(w, r, status, "settings", v)
}

// settings reads what the pages of the Settings tab show.
func (a *Admin) settings(r *http.Request) (settingsData, error) {
	ctx := r.Context()
	d := settingsData{CanRepair: a.canRepair(), Facts: a.support.Facts, Started: a.started}
	for _, f := range d.Facts {
		if f.Name == "ffmpeg" {
			d.FFmpeg = f.Value
		}
	}
	var err error
	if d.RepairDefault, err = a.store.RepairDefault(ctx); err != nil {
		return d, err
	}
	if d.RepairHLS, err = a.store.RepairHLS(ctx); err != nil {
		return d, err
	}
	d.CanConvert = a.streams != nil && a.streams.CanConvert()
	if d.ConvertSound, err = a.store.ConvertsSound(ctx); err != nil {
		return d, err
	}
	if d.PINSet, err = a.pinSet(ctx); err != nil {
		return d, err
	}
	acct, err := a.store.Account(ctx, householdAccount)
	if err != nil {
		return d, err
	}
	d.HouseholdTheme = acct.ThemeID
	if d.Profiles, err = a.store.Profiles(ctx, householdAccount); err != nil {
		return d, err
	}
	if d.Themes, err = a.themeRows(ctx, acct.ThemeID, d.Profiles); err != nil {
		return d, err
	}
	if d.Locks, err = a.lockCount(ctx); err != nil {
		return d, err
	}
	if d.LibraryLocks, err = a.store.LibraryLocks(ctx); err != nil {
		return d, err
	}
	if d.Adult, err = a.store.AdultMarks(ctx); err != nil {
		return d, err
	}
	if d.RadioApart, err = a.store.RadioApart(ctx); err != nil {
		return d, err
	}
	if d.RadioStations, err = a.store.RadioStations(ctx); err != nil {
		return d, err
	}
	key, err := a.store.TMDBKey(ctx)
	if err != nil {
		return d, err
	}
	d.TMDBKeySet, d.TMDBNotice = key != "", tmdb.Notice
	if d.TMDBLanguage, err = a.store.TMDBLanguage(ctx); err != nil {
		return d, err
	}
	if d.TMDBFound, d.TMDBMissed, err = a.store.TMDBCounts(ctx); err != nil {
		return d, err
	}
	if d.TMDBPictures, err = a.store.TMDBPictures(ctx); err != nil {
		return d, err
	}
	if d.TMDBFilled, d.PicturesFailing, err = a.store.PictureCounts(ctx); err != nil {
		return d, err
	}
	if d.Timeshift, err = a.store.Timeshift(ctx); err != nil {
		return d, err
	}
	if d.SharedTuner, err = a.store.SharedTuner(ctx); err != nil {
		return d, err
	}
	captures, err := a.store.Captures(ctx)
	if err != nil {
		return d, err
	}
	d.Captured = len(captures)
	d.Zone = zoneText(a.now())
	d.Portal, d.StalkerPortal = portalAddresses(r.Host, a.support.Listen)
	return d, nil
}

// lockCount counts the locked groups of the household's lineup, and its
// channels locked one by one.
func (a *Admin) lockCount(ctx context.Context) (int, error) {
	lineup, err := a.lineupID(ctx)
	if err != nil {
		return 0, err
	}
	n, err := a.store.LockedEntries(ctx, lineup)
	if err != nil {
		return 0, err
	}
	groups, err := a.store.LineupGroups(ctx, lineup)
	if err != nil {
		return 0, err
	}
	for _, g := range groups {
		if g.Locked {
			n++
		}
	}
	return n, nil
}

// portalAddresses returns the addresses that a MAG box and a Stalker client
// are given, on the devices' port at the host this browser reached, or ""
// when the devices' address is unknown. listen is the address the server
// listens on for devices, such as ":8080".
func portalAddresses(host, listen string) (mag, stalker string) {
	base := portalBase(host, listen)
	if base == "" {
		return "", ""
	}
	return base + "/c/", base + "/stalker_portal/c/"
}

// portalBase returns the scheme, host and port of the portal's address:
// the host that the admin was reached at, or the one the server listens
// on, with the port it listens on; "" if neither says.
func portalBase(host, listen string) string {
	listenHost, port, err := net.SplitHostPort(listen)
	if err != nil || port == "" {
		return ""
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if listenHost != "" && listenHost != "0.0.0.0" && listenHost != "::" {
		host = listenHost
	}
	if host == "" {
		return ""
	}
	return "http://" + net.JoinHostPort(host, port)
}

// settingsDone answers a change made on a page of the Settings tab: the
// page again with what happened, or for a plain form, a move back to it.
func (a *Admin) settingsDone(w http.ResponseWriter, r *http.Request, s store.AdminSession, err error, notice string) {
	form, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/admin/settings/"), "/")
	page := cmp.Or(settingsForms[form], settingsPages[0].Key)
	var bad *editError
	switch {
	case errors.As(err, &bad):
		a.showSettings(w, r, s, bad.status, view{Page: page, Error: bad.text})
	case err != nil:
		a.log.Error("cannot change a setting", "error", err)
		a.showSettings(w, r, s, http.StatusInternalServerError, view{Page: page, Error: "Something went wrong; the server's log says what."})
	case r.Header.Get("HX-Request") == "true":
		a.showSettings(w, r, s, http.StatusOK, view{Page: page, Notice: notice})
	default:
		http.Redirect(w, r, "/admin/settings/"+page, http.StatusSeeOther)
	}
}

// AllLocks counts every lock: on groups and channels, and on shelves and
// titles.
func (d settingsData) AllLocks() int { return d.Locks + d.LibraryLocks }
