// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"overscan.gureet.ca/internal/store"
)

// Search, from every page of the admin (D195): channels, programmes, films
// and series, people and their devices, sources, playlists and their
// categories, and the settings. The bar's field opens it over the page, and
// a page of its own shows the same without the script.

const (
	// searchShown is how many of each kind the search shows, and
	// searchRanked how many it picks those from.
	searchShown  = 5
	searchRanked = 200
	// searchAhead is how far ahead it looks in the guide.
	searchAhead = 7 * 24 * time.Hour
	// maxSearch is the longest text that it looks for.
	maxSearch = 100
)

// searchHit is something that the search found: its name, what is said of it
// beside that, and where it is.
type searchHit struct {
	Name string
	Text string
	URL  template.URL
	rank int
}

// searchGroup is what the search found of one kind.
type searchGroup struct {
	Name string
	Hits []searchHit
	More template.URL // where all of them are, "" if these are all
	All  int          // how many there are
}

// searchData is what the search shows.
type searchData struct {
	Query  string
	Groups []searchGroup
	Over   bool // over a page, as the list of its field
}

// Found is how many it shows.
func (d searchData) Found() int {
	n := 0
	for _, g := range d.Groups {
		n += len(g.Hits)
	}
	return n
}

// rankOf says how well a name answers a search: 0 for the name itself, 1 for
// one that begins with it, 2 for one with a word that does, else 3.
func rankOf(name, query string) int {
	name, query = store.Fold(name), store.Fold(query)
	switch {
	case name == query:
		return 0
	case strings.HasPrefix(name, query):
		return 1
	case strings.Contains(" "+strings.Map(wordBreak, name), " "+query):
		return 2
	}
	return 3
}

// rankHidden puts what is hidden after everything else.
const rankHidden = 4

// wordBreak makes the marks between words spaces.
func wordBreak(r rune) rune {
	if strings.ContainsRune("|:-–/()[].,", r) {
		return ' '
	}
	return r
}

// add adds what was found of a kind, the best answers first, cut to what
// the search shows. all is how many there are, and more where they are.
func (d *searchData) add(name string, hits []searchHit, all int, more template.URL) {
	if len(hits) == 0 {
		return
	}
	slices.SortStableFunc(hits, func(a, b searchHit) int { return cmp.Compare(a.rank, b.rank) })
	g := searchGroup{Name: name, Hits: hits[:min(len(hits), searchShown)], All: all}
	if all > len(g.Hits) {
		g.More = more
	}
	d.Groups = append(d.Groups, g)
}

// search looks for a text in all that the admin shows.
func (a *Admin) search(ctx context.Context, query string) (searchData, error) {
	query = strings.Join(strings.Fields(query), " ")
	if len(query) > maxSearch {
		query = strings.ToValidUTF8(query[:maxSearch], "")
	}
	d := searchData{Query: query}
	if query == "" {
		return d, nil
	}
	household, err := a.lineupID(ctx)
	if err != nil {
		return d, err
	}
	lineups, err := a.store.Lineups(ctx)
	if err != nil {
		return d, err
	}
	// The household's playlist comes first, as it does everywhere.
	slices.SortStableFunc(lineups, func(x, y store.LineupInfo) int {
		return cmp.Compare(btoi(x.ID != household), btoi(y.ID != household))
	})
	for _, find := range []func(context.Context, *searchData, []store.LineupInfo) error{
		a.searchChannels, a.searchGuide, a.searchTitles, a.searchPeople, a.searchLineups, a.searchSources} {
		if err := find(ctx, &d, lineups); err != nil {
			return d, err
		}
	}
	d.add("Settings and pages", searchPlaces(query), 0, "")
	return d, nil
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// playlistAt is the start of a playlist, one of lineups: an address names it, but
// for the household's, which is the first.
func playlistAt(lineups []store.LineupInfo, i int, query string) lineupView {
	lv := lineupView{Query: query, Page: 1}
	if i > 0 {
		lv.Lineup = lineups[i].ID
	}
	return lv
}

// searchChannels finds channels by name or number, in the household's
// playlist, and those that it does not have in the others.
func (a *Admin) searchChannels(ctx context.Context, d *searchData, lineups []store.LineupInfo) error {
	type found struct {
		store.LineupEntry
		in, rank int
	}
	var channels []found
	seen := map[int64]bool{} // by the source's channel
	all := 0
	for i, l := range lineups {
		entries, n, err := a.store.LineupEntries(ctx, l.ID, store.EntryQuery{Text: d.Query, Limit: searchRanked})
		if err != nil {
			return err
		}
		if i == 0 {
			all = n
		}
		for _, e := range entries {
			if seen[e.ChannelID] {
				continue
			}
			seen[e.ChannelID] = true
			f := found{LineupEntry: e, in: i, rank: rankOf(e.Name, d.Query)}
			switch {
			case strconv.Itoa(e.Number) == d.Query:
				f.rank = 0
			case f.rank == 1:
				// Many names begin with a country's: a word is as good.
				f.rank = 2
			}
			if e.Hidden {
				f.rank += rankHidden
			}
			channels = append(channels, f)
		}
	}
	slices.SortStableFunc(channels, func(x, y found) int { return cmp.Compare(x.rank, y.rank) })
	var hits []searchHit
	for _, c := range channels[:min(len(channels), searchShown)] {
		hit := searchHit{Name: c.Name, URL: playlistAt(lineups, c.in, d.Query).EditURL(c.ID), rank: c.rank}
		if c.Number > 0 {
			hit.Name = strconv.Itoa(c.Number) + " " + c.Name
		}
		var err error
		if hit.Text, err = a.channelText(ctx, lineups[c.in].ID, c.LineupEntry); err != nil {
			return err
		}
		if c.in > 0 {
			hit.Text = "In the playlist " + lineups[c.in].Name
		}
		hits = append(hits, hit)
	}
	d.add("Channels", hits, all, playlistAt(lineups, 0, d.Query).URL(0))
	return nil
}

// channelText says what is on a channel, or that it is hidden, or else in
// which category it is.
func (a *Admin) channelText(ctx context.Context, lineup int64, e store.LineupEntry) (string, error) {
	if e.Hidden {
		return "Hidden", nil
	}
	now := a.now()
	ps, err := a.store.EntryProgrammes(ctx, lineup, e.ID, now, now.Add(time.Second))
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return "", err
	}
	if len(ps) > 0 {
		return fmt.Sprintf("%s is on, until %s", ps[0].Title, clockText(ps[0].Stop)), nil
	}
	return e.Group, nil
}

// searchGuide finds the programmes of the next week by title: each show's
// next one first, and more of a show's while there is room. Where several
// channels show one at the same time, it is found once.
func (a *Admin) searchGuide(ctx context.Context, d *searchData, lineups []store.LineupInfo) error {
	if len(d.Query) < 2 {
		return nil
	}
	type found struct {
		store.EntryProgramme
		in, others, rank int
	}
	type showing struct {
		title string
		start int64
	}
	now := a.now()
	var programmes []found
	for i, l := range lineups {
		list, err := a.store.SearchProgrammes(ctx, l.ID, d.Query, now, now.Add(searchAhead), searchRanked)
		if err != nil {
			return err
		}
		at, times := map[showing]int{}, map[string]int{}
		for _, p := range list {
			title := store.Fold(p.Title)
			key := showing{title, p.Start.Unix()}
			if n, ok := at[key]; ok {
				programmes[n].others++
				continue
			}
			at[key] = len(programmes)
			// Its place among the showings of its title counts more than how
			// well the title answers.
			programmes = append(programmes, found{EntryProgramme: p, in: i, rank: rankHidden*times[title] + rankOf(p.Title, d.Query)})
			times[title]++
		}
		if len(programmes) > 0 {
			break // the other playlists mostly show the same
		}
	}
	slices.SortStableFunc(programmes, func(x, y found) int { return cmp.Compare(x.rank, y.rank) })
	var hits []searchHit
	for _, p := range programmes[:min(len(programmes), searchShown)] {
		e, err := a.store.LineupEntry(ctx, lineups[p.in].ID, p.EntryID)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		view := tvView{lineupView: playlistAt(lineups, p.in, ""), Entry: p.EntryID, Start: p.Start}
		hit := searchHit{Name: p.Title, Text: fmt.Sprintf("On now, until %s, on %s", clockText(p.Stop), e.Name), rank: p.rank}
		if p.Start.After(now) {
			view.At = p.Start
			hit.Text = fmt.Sprintf("%s at %s on %s", dayText(p.Start, now), clockText(p.Start), e.Name)
		}
		if p.others > 0 {
			hit.Text += fmt.Sprintf(" and %d more", p.others)
		}
		hit.URL = view.URL()
		hits = append(hits, hit)
	}
	d.add("In the guide", hits, 0, "")
	return nil
}

// searchTitles finds films and series by name.
func (a *Admin) searchTitles(ctx context.Context, d *searchData, _ []store.LineupInfo) error {
	if len(d.Query) < 2 {
		return nil
	}
	titles, all, err := a.store.AdminTitles(ctx, store.TitleQuery{Text: d.Query}, 0, searchRanked)
	if err != nil {
		return err
	}
	var hits []searchHit
	kinds := map[string]int{}
	for _, t := range titles {
		kinds[t.Kind]++
		text := "Film"
		if t.Kind == store.KindSeries {
			text = "Series"
		}
		if t.Year > 0 {
			text += ", " + strconv.Itoa(t.Year)
		}
		rank := rankOf(t.Name, d.Query)
		if t.Hidden {
			text += ", hidden"
			rank += rankHidden
		}
		hits = append(hits, searchHit{Name: t.Name, Text: text, rank: rank,
			URL: libraryView{Kind: t.Kind, Query: d.Query, Page: 1}.TitleURL(t.ID)})
	}
	kind := store.KindMovie
	if kinds[store.KindSeries] > kinds[kind] {
		kind = store.KindSeries
	}
	d.add("Films and series", hits, all, libraryView{Kind: kind, Query: d.Query, Page: 1}.URL(0))
	return nil
}

// searchPeople finds people, and devices by their names, models and MAC
// addresses.
func (a *Admin) searchPeople(ctx context.Context, d *searchData, _ []store.LineupInfo) error {
	accounts, err := a.store.Accounts(ctx)
	if err != nil {
		return err
	}
	var hits []searchHit
	names := map[int64]string{}
	for _, acct := range accounts {
		names[acct.ID] = acct.Name
		if holds(acct.Name, d.Query) {
			hits = append(hits, searchHit{Name: acct.Name, Text: "Person", URL: template.URL(accountPath(acct.ID)), rank: rankOf(acct.Name, d.Query)})
		}
	}
	devices, err := a.store.Devices(ctx)
	if err != nil {
		return err
	}
	for _, dev := range devices {
		name := cmp.Or(dev.Label, dev.MAC)
		if !holds(name, d.Query) && !holds(dev.Model, d.Query) && !holds(dev.MAC, d.Query) {
			continue
		}
		hit := searchHit{Name: name, Text: cmp.Or(dev.Model, "Device"), rank: rankOf(name, d.Query)}
		switch {
		case dev.State == store.DevicePending:
			hit.Text += ", wants to join"
			hit.URL = template.URL(accountPath(householdAccount))
		case dev.State == store.DeviceBlocked:
			hit.Text += ", turned away"
			hit.URL = template.URL(peopleView{Page: pageAway}.URL())
		default:
			if who := names[dev.AccountID]; who != "" {
				hit.Text += ", in " + who
			}
			hit.URL = template.URL(peopleView{Page: pagePerson, Person: dev.AccountID, Device: dev.MAC}.URL())
		}
		hits = append(hits, hit)
	}
	d.add("People and devices", hits, 0, "")
	return nil
}

// holds reports whether a name holds a text, whatever its case and accents.
func holds(name, query string) bool {
	return strings.Contains(store.Fold(name), store.Fold(query))
}

// searchLineups finds playlists, and their categories.
func (a *Admin) searchLineups(ctx context.Context, d *searchData, lineups []store.LineupInfo) error {
	var hits []searchHit
	for i, l := range lineups {
		if holds(l.Name, d.Query) {
			hits = append(hits, searchHit{Name: l.Name, Text: "Playlist, " + count(l.Shown) + " " + plural(l.Shown, "channel"),
				URL: playlistAt(lineups, i, "").URL(0), rank: rankOf(l.Name, d.Query)})
		}
	}
	for i, l := range lineups {
		groups, err := a.store.LineupGroups(ctx, l.ID)
		if err != nil {
			return err
		}
		for _, g := range groups {
			if !holds(g.Name, d.Query) {
				continue
			}
			text := "Category, " + count(g.Channels) + " " + plural(g.Channels, "channel")
			if i > 0 {
				text += ", in " + l.Name
			}
			rank := rankOf(g.Name, d.Query)
			if g.Hidden {
				text += ", hidden"
				rank += rankHidden
			}
			hits = append(hits, searchHit{Name: g.Name, Text: text, URL: playlistAt(lineups, i, "").GroupURL(g.ID), rank: rank})
		}
	}
	d.add("Playlists and categories", hits, 0, "")
	return nil
}

// searchSources finds sources, guides and logo packs.
func (a *Admin) searchSources(ctx context.Context, d *searchData, _ []store.LineupInfo) error {
	var hits []searchHit
	add := func(name, what, path string) {
		if holds(name, d.Query) {
			hits = append(hits, searchHit{Name: name, Text: what, URL: template.URL(path), rank: rankOf(name, d.Query)})
		}
	}
	sources, err := a.store.Sources(ctx)
	if err != nil {
		return err
	}
	for _, s := range sources {
		add(s.Name, "Source", sourcePath(s.ID))
	}
	guides, err := a.store.Guides(ctx)
	if err != nil {
		return err
	}
	for _, g := range guides {
		add(g.Name, "Guide", guidePath(g.ID))
	}
	packs, err := a.store.LogoPacks(ctx)
	if err != nil {
		return err
	}
	for _, p := range packs {
		add(p.Name, "Logos", logoPackPath(p.ID))
	}
	d.add("Sources", hits, 0, "")
	return nil
}

// searchPage shows the search on a page of its own, for a browser without
// the script.
func (a *Admin) searchPage(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	d, err := a.search(r.Context(), r.URL.Query().Get("q"))
	if err != nil {
		a.log.Error("cannot search", "error", err)
		a.message(w, r, http.StatusInternalServerError, "Something went wrong", "The server's log says what.", &s)
		return
	}
	title := "Search"
	if d.Query != "" {
		title = d.Query + " · Search"
	}
	a.render(w, r, http.StatusOK, "search", view{Title: title, Session: &s, Data: d})
}

// searchHits serves what the search found, for htmx to put below its field.
func (a *Admin) searchHits(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	d, err := a.search(r.Context(), r.URL.Query().Get("q"))
	if r.Context().Err() != nil {
		return // the next letter was typed
	}
	if err != nil {
		a.log.Error("cannot search", "error", err)
		http.Error(w, "Something went wrong; the server's log says what.", http.StatusInternalServerError)
		return
	}
	d.Over = true
	a.fragment(w, r, http.StatusOK, "search", "search-hits", view{Session: &s, Data: d})
}
