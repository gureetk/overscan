// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"overscan.gureet.ca/internal/artwork"
	"overscan.gureet.ca/internal/library"
	"overscan.gureet.ca/internal/store"
)

// The Library tab (D79, D192): the films and the series by their posters,
// hidden ones too, with their shelves at the side in the order devices see
// them in, and what to sort out below. A title opens in a panel beside the
// posters, as a channel does beside the channels, and so do a shelf's
// settings; the shelves have a page of their own to put them in order.
// Every form carries the view it came from, so that the page comes back to
// it after a change.

const (
	// pagePosters is how many titles a page of posters shows: whole rows of
	// two to six.
	pagePosters = 60
	// recentTitles is how long a title counts as added lately.
	recentTitles = 14 * 24 * time.Hour
	// fewShelves is how many shelves the side lists of films and of series
	// at once. With more, it lists those of the kind that is open.
	fewShelves = 24
)

// How long a page of the Library waits for a source: for its films or its
// series, when there are none yet, and for what it says of a title. The
// read goes on after that. Tests shorten them.
var (
	titlesWait  = 4 * time.Second
	detailsWait = 3 * time.Second
)

// libraryView is the part of the library that the page shows.
type libraryView struct {
	Kind  string // store.KindMovie or store.KindSeries; "" for the lists of both
	Shelf int64  // 0 for every title
	List  store.TitleList
	Query string // a part of the names shown
	Order string // store.ByName or store.ByYear, "" for the latest added first
	Page  int    // from 1
	Title int64  // the title open in the panel, 0 for none
}

func parseLibraryView(kind string, v url.Values) libraryView {
	lv := libraryView{Kind: kind, Query: strings.TrimSpace(v.Get("q")), Page: 1}
	if id, err := strconv.ParseInt(v.Get("shelf"), 10, 64); err == nil && id > 0 && kind != "" {
		lv.Shelf = id
	}
	switch list := store.TitleList(v.Get("show")); {
	case kind != "" && lv.Shelf == 0 && list == store.TitlesRecent,
		kind == "" && (list == store.TitlesNoPoster || list == store.TitlesHidden):
		lv.List = list
	}
	if order := v.Get("order"); order == store.ByName || order == store.ByYear {
		lv.Order = order
	}
	if p, err := strconv.Atoi(v.Get("page")); err == nil && p > 1 {
		lv.Page = p
	}
	if id, err := strconv.ParseInt(v.Get("title"), 10, 64); err == nil && id > 0 {
		lv.Title = id
	}
	return lv
}

// Path is the page's path: /admin/movies or /admin/series, or
// /admin/library for the lists of both.
func (lv libraryView) Path() string {
	switch lv.Kind {
	case store.KindMovie:
		return "/admin/movies"
	case store.KindSeries:
		return "/admin/series"
	}
	return "/admin/library"
}

// values encodes the view, without the title that is open, with another
// page if page is not 0.
func (lv libraryView) values(page int) url.Values {
	v := url.Values{}
	if lv.Shelf != 0 {
		v.Set("shelf", strconv.FormatInt(lv.Shelf, 10))
	}
	if lv.List != "" {
		v.Set("show", string(lv.List))
	}
	if lv.Query != "" {
		v.Set("q", lv.Query)
	}
	if lv.Order != "" {
		v.Set("order", lv.Order)
	}
	if page == 0 {
		page = lv.Page
	}
	if page > 1 {
		v.Set("page", strconv.Itoa(page))
	}
	return v
}

// Back is the view as a query, for the forms to send back, with the title
// that is open.
func (lv libraryView) Back() string {
	v := lv.values(0)
	if lv.Title != 0 {
		v.Set("title", strconv.FormatInt(lv.Title, 10))
	}
	return v.Encode()
}

// at returns an address with a query, if it has one.
func (lv libraryView) at(path string, v url.Values) template.URL {
	if q := v.Encode(); q != "" {
		return template.URL(path + "?" + q)
	}
	return template.URL(path)
}

// URL returns the page's address for the view, with no title open, on
// another page if page is not 0.
func (lv libraryView) URL(page int) template.URL { return lv.at(lv.Path(), lv.values(page)) }

// ShelfURL returns the address of a shelf's titles; 0 for all.
func (lv libraryView) ShelfURL(id int64) template.URL {
	return libraryView{Kind: lv.Kind, Shelf: id}.URL(0)
}

// ShelvesURL returns the address of the page that puts the shelves in
// order: of the series, or else of the films.
func (lv libraryView) ShelvesURL() template.URL {
	if lv.Kind == "" {
		lv.Kind = store.KindMovie
	}
	return template.URL(lv.Path() + "/shelves")
}

// TitleURL returns the page's address with a title open in the panel, and
// PanelURL that of the panel, for htmx to put beside the posters.
func (lv libraryView) TitleURL(id int64) template.URL {
	v := lv.values(0)
	v.Set("title", strconv.FormatInt(id, 10))
	return lv.at(lv.Path(), v)
}

// PanelURL: see TitleURL.
func (lv libraryView) PanelURL(id int64) template.URL {
	return lv.at(lv.Path()+"/titles/"+strconv.FormatInt(id, 10), lv.values(0))
}

// SettingsURL returns the page's address with the settings of its shelf
// open in the panel, and SettingsPanelURL that of the panel.
func (lv libraryView) SettingsURL() template.URL {
	v := lv.values(0)
	v.Set("settings", "1")
	return lv.at(lv.Path(), v)
}

// SettingsPanelURL: see SettingsURL.
func (lv libraryView) SettingsPanelURL() template.URL {
	return lv.at(fmt.Sprintf("%s/shelves/%d/settings", lv.Path(), lv.Shelf), lv.values(0))
}

// IsList reports whether the view shows the list of that name.
func (lv libraryView) IsList(name string) bool { return string(lv.List) == name }

// titlesText says how many titles of a kind, such as "3 films".
func titlesText(kind string, n int) string {
	switch kind {
	case store.KindMovie:
		return count(n) + " " + plural(n, "film")
	case store.KindSeries:
		return count(n) + " series"
	}
	return count(n) + " " + plural(n, "title")
}

// librarySide is what the side of the Library pages shows.
type librarySide struct {
	View   libraryView
	Page   string // sideList, or sideShelves
	Films  libraryKindSide
	Series libraryKindSide
}

// sideShelves is the page that puts the shelves in order.
const sideShelves = "shelves"

// libraryKindSide is the films, or the series, in the side.
type libraryKindSide struct {
	Kind    string
	Shelves []store.LibraryShelf
	Counts  store.TitleCounts
	side    *librarySide
}

// librarySide reads the side of a page.
func (a *Admin) librarySide(ctx context.Context, page string, lv libraryView) (*librarySide, error) {
	d := &librarySide{View: lv, Page: page}
	d.Films = libraryKindSide{Kind: store.KindMovie, side: d}
	d.Series = libraryKindSide{Kind: store.KindSeries, side: d}
	var err error
	if d.Films.Shelves, err = a.store.LibraryShelves(ctx, store.KindMovie); err != nil {
		return d, err
	}
	if d.Series.Shelves, err = a.store.LibraryShelves(ctx, store.KindSeries); err != nil {
		return d, err
	}
	d.Films.Counts, d.Series.Counts, err = a.store.AdminTitleCounts(ctx, a.now().Add(-recentTitles))
	return d, err
}

// Of returns the side of a kind: the films' for "".
func (d *librarySide) Of(kind string) *libraryKindSide {
	if kind == store.KindSeries {
		return &d.Series
	}
	return &d.Films
}

// Kinds are the kinds that the side lists: films and series, unless only
// the other has any.
func (d *librarySide) Kinds() []libraryKindSide {
	var out []libraryKindSide
	for _, k := range []libraryKindSide{d.Films, d.Series} {
		if k.Any() || d.View.Kind == k.Kind {
			out = append(out, k)
		}
	}
	return out
}

// Empty reports whether there is neither a film nor a series.
func (d *librarySide) Empty() bool { return !d.Films.Any() && !d.Series.Any() }

// CanArrange reports whether there are shelves to put in order.
func (d *librarySide) CanArrange() bool { return len(d.Films.Shelves)+len(d.Series.Shelves) > 0 }

// ArrangeURL returns the address of the page that puts the shelves in
// order, of the kind that is open if it has any.
func (d *librarySide) ArrangeURL() template.URL {
	kind := d.View.Kind
	if len(d.Of(kind).Shelves) == 0 || kind == "" {
		kind = store.KindMovie
		if len(d.Films.Shelves) == 0 {
			kind = store.KindSeries
		}
	}
	return libraryView{Kind: kind}.ShelvesURL()
}

// SortOut are the lists of what to sort out, of both kinds.
func (d *librarySide) SortOut() []sideLink {
	var out []sideLink
	for _, l := range []struct {
		name string
		list store.TitleList
		n    int
	}{
		{"No poster", store.TitlesNoPoster, d.Films.Counts.NoPoster + d.Series.Counts.NoPoster},
		{"Hidden", store.TitlesHidden, d.Films.Counts.Hidden + d.Series.Counts.Hidden},
	} {
		if here := d.View.List == l.list; l.n > 0 || here {
			out = append(out, sideLink{Name: l.name, URL: libraryView{List: l.list}.URL(0), Count: l.n, Current: here && d.Page == sideList})
		}
	}
	return out
}

// Any reports whether there is any title, or a shelf that will have some.
func (k libraryKindSide) Any() bool { return k.Counts.All > 0 || len(k.Shelves) > 0 }

// Name names the kind, and Key names it in the page.
func (k libraryKindSide) Name() string {
	if k.Kind == store.KindSeries {
		return "Series"
	}
	return "Films"
}

// Key: see Name.
func (k libraryKindSide) Key() string { return strings.ToLower(k.Name()) }

// Links are the kind's links: every title, those added lately, and its
// shelves, unless there are too many of both kinds and the other is open.
func (k libraryKindSide) Links() []sideLink {
	v, list := k.side.View, k.side.Page == sideList
	here := list && v.Kind == k.Kind && v.Shelf == 0
	out := []sideLink{{Name: "All " + k.Key(), URL: libraryView{Kind: k.Kind}.URL(0), Count: k.Counts.All, Current: here && v.List == ""}}
	// Where everything came lately, as from a new source, a list of what did
	// says nothing.
	if recent := here && v.List == store.TitlesRecent; k.Counts.Recent > 0 && k.Counts.Recent < k.Counts.All || recent {
		out = append(out, sideLink{Name: "Added lately", URL: libraryView{Kind: k.Kind, List: store.TitlesRecent}.URL(0),
			Count: k.Counts.Recent, Current: recent})
	}
	if k.Folded() {
		return out
	}
	for _, sh := range k.Shelves {
		out = append(out, sideLink{Name: sh.Name, URL: libraryView{Kind: k.Kind, Shelf: sh.ID}.URL(0), Count: sh.Titles, Hidden: sh.Hidden,
			Locked: sh.Locked, Group: sh.ID, Current: list && v.Kind == k.Kind && v.Shelf == sh.ID})
	}
	return out
}

// Many reports whether the kind lists enough shelves to look for one by
// name.
func (k libraryKindSide) Many() bool { return len(k.Shelves) > 12 && !k.Folded() }

// Folded reports whether the side leaves the kind's shelves out.
func (k libraryKindSide) Folded() bool {
	return k.side.View.Kind != k.Kind && len(k.side.Films.Shelves)+len(k.side.Series.Shelves) > fewShelves
}

// Label names a link of the side in the one choice that a phone shows.
func (k libraryKindSide) Label(l sideLink) string {
	if l.Hidden {
		return l.Name + ", hidden"
	}
	return l.Name + ", " + count(l.Count)
}

// libraryData is what a page of posters shows.
type libraryData struct {
	View     libraryView
	Side     *librarySide
	CSRF     string
	Selected *store.LibraryShelf // the shelf shown, nil for every title
	Titles   []store.AdminTitle
	Total    int // titles in the view
	First    int
	Last     int
	Prev     int // the previous page, 0 if none
	Next     int // the next page, 0 if none
	// PINSet says that the household has a parental PIN, without which
	// locks do nothing (D55); Locks counts the shelves and titles locked.
	PINSet bool
	Locks  int
	// Adult is what sources' marks for adults do (D86).
	Adult string
	// VOD is what is transcoded of films and series as a whole, and
	// TranscodeChoices what a shelf or a title can say beyond as needed:
	// never, or always with each profile that transcodes (D150).
	VOD              store.Transcode
	TranscodeChoices []transcodeOption
	// Reading says that the films or the series of a source are being read
	// for the first time, and ReadError why the last read failed, where
	// nothing was read yet.
	Reading   bool
	ReadError string
	Open      *titlePanel // the title open in the panel, nil if none
	Settings  *shelfPanel // the shelf whose settings are open, nil if none
}

// Heading names what the page shows.
func (d libraryData) Heading() string {
	switch {
	case d.View.List == store.TitlesNoPoster:
		return "No poster"
	case d.View.List == store.TitlesHidden:
		return "Hidden"
	case d.View.List == store.TitlesRecent && d.View.Kind == store.KindSeries:
		return "Series added lately"
	case d.View.List == store.TitlesRecent:
		return "Films added lately"
	case d.Selected != nil:
		return d.Selected.Name
	case d.View.Kind == store.KindSeries:
		return "All series"
	}
	return "All films"
}

// Lead says what a list holds, "" for one whose name says it.
func (d libraryData) Lead() string {
	switch {
	case d.View.List == store.TitlesNoPoster:
		return "Their sources give no poster for these, or one that does not load. Overscan can take the missing ones from TMDB."
	case d.View.List == store.TitlesHidden:
		return "TVs show none of these, on any shelf or in search."
	case d.View.List == store.TitlesRecent:
		return "Those that came in the last two weeks."
	case d.Selected == nil:
		return ""
	case d.Selected.Hidden:
		return "This shelf is hidden from TVs, with everything on it."
	case d.Selected.Portal && d.Selected.Total > d.Selected.Titles:
		text := fmt.Sprintf("Its portal says that it holds %s. Overscan reads them a page at a time, ", titlesText(d.View.Kind, d.Selected.Total))
		if d.Selected.Ahead {
			return text + "in the background."
		}
		return text + "as TVs open the shelf."
	}
	return ""
}

// Orders are the orders to choose from.
func (libraryData) Orders() []transcodeOption {
	return []transcodeOption{{"", "Newest first"}, {store.ByName, "By name"}, {store.ByYear, "By year"}}
}

// Empty says why there is nothing to show.
func (d libraryData) Empty() string {
	switch {
	case d.View.Query != "":
		return "Nothing here has “" + d.View.Query + "” in its name."
	case d.View.List == store.TitlesNoPoster:
		return "Everything has a poster."
	case d.View.List == store.TitlesHidden:
		return "Nothing is hidden."
	case d.View.List == store.TitlesRecent:
		return "Nothing came in the last two weeks."
	case d.Selected != nil && d.Selected.Ahead:
		return "Nothing yet. Overscan reads a portal's titles a page at a time, in the background."
	case d.Selected != nil && d.Selected.Portal:
		return "Nothing yet. Overscan reads a portal's titles a page at a time, as TVs open the shelf."
	case d.Selected != nil:
		return "Nothing on this shelf."
	case d.Reading:
		return "Overscan is reading the " + d.Side.Of(d.View.Kind).Key() + " of your sources. They show here as soon as it has them."
	case d.ReadError != "":
		return "Overscan could not read any " + d.Side.Of(d.View.Kind).Key() + ": " + d.ReadError + "."
	case d.Side.Of(d.View.Kind).Any():
		return "No " + d.Side.Of(d.View.Kind).Key() + " yet. Overscan reads them from the portal as TVs open its shelves."
	}
	return "No " + d.Side.Of(d.View.Kind).Key() + " yet. They show here once Overscan has read them from a source that has some: an Xtream login, a Stalker portal, a Jellyfin or Plex server, or a folder of files."
}

// Cell returns what a poster on the page needs.
func (d libraryData) Cell(t store.AdminTitle) titleCell {
	return titleCell{T: t, View: d.View, Open: t.ID == d.View.Title, Adult: d.Adult}
}

// titleCell is a poster on the page.
type titleCell struct {
	T     store.AdminTitle
	View  libraryView
	Open  bool
	Adult string
}

// Poster is where the admin gets the title's poster, "" if it has none.
func (c titleCell) Poster() string { return artwork.AdminPosterPath(c.T.ID, c.T.Poster) }

// Note says, below the title's name, its year, and what it is in a list of
// both kinds.
func (c titleCell) Note() string {
	var parts []string
	if c.View.Kind == "" {
		parts = append(parts, map[string]string{store.KindMovie: "Film", store.KindSeries: "Series"}[c.T.Kind])
	}
	if c.T.Year > 0 {
		parts = append(parts, strconv.Itoa(c.T.Year))
	}
	return strings.Join(parts, ", ")
}

// Hidden says why TVs do not show the title, "" if they do. A hidden shelf
// says so itself.
func (c titleCell) Hidden() string {
	switch {
	case c.T.Hidden:
		return "Hidden"
	case c.T.Adult && c.Adult == store.AdultHide:
		return "Hidden, as its source marks it for adults"
	}
	return ""
}

// Locked says why the title needs the PIN, "" if it does not.
func (c titleCell) Locked() string {
	switch {
	case c.T.Own:
		return "It needs the PIN"
	case c.T.Locked && c.T.Adult && c.Adult == store.AdultLock:
		return "It needs the PIN, as its source marks it for adults"
	case c.T.Locked:
		return "It needs the PIN, as its shelf does"
	}
	return ""
}

// ShelfTranscodeOptions are what a shelf's select offers: as films and
// series say, then never and always with each profile.
func (d libraryData) ShelfTranscodeOptions() []transcodeOption {
	return append([]transcodeOption{{store.ModeAsNeeded, "As films and series say: " + transcodeText(d.VOD)}}, d.TranscodeChoices...)
}

// TitleTranscodeOptions are what the bar of ticked titles offers: as their
// shelf says, then never and always with each profile.
func (d libraryData) TitleTranscodeOptions() []transcodeOption {
	return append([]transcodeOption{{store.ModeAsNeeded, "As their shelf says"}}, d.TranscodeChoices...)
}

// titlePanel is a title open in the panel.
type titlePanel struct {
	store.AdminTitlePage
	View     libraryView
	CSRF     string
	Now      time.Time
	Adult    string
	PINSet   bool
	Shelf    *store.LibraryShelf // the shelf it is on, nil if none
	VOD      store.Transcode
	Choices  []transcodeOption
	Channels []store.OwnChannel // the household's own, which could play it
	// Watchable is set where the page can play it (D201): a film, or a
	// series by its episodes, which Parts lists by season.
	Watchable bool
	Parts     []titlePart
	Error     string
	Notice    string
}

// titlePanel reads a title for the panel, nil if the admin does not list
// it. It asks the title's source about it when that is due, as a device
// that opens it does.
func (a *Admin) titlePanel(ctx context.Context, d *libraryData, id int64) (*titlePanel, error) {
	if a.lists != nil {
		wait, cancel := context.WithTimeout(ctx, detailsWait)
		if _, err := a.lists.Open(wait, id); err != nil && !errors.Is(err, store.ErrNotFound) && wait.Err() == nil {
			a.log.Warn("cannot read a title's details for the admin", "title", id, "error", err)
		}
		cancel()
	}
	p := &titlePanel{View: d.View, CSRF: d.CSRF, Now: a.now(), Adult: d.Adult, PINSet: d.PINSet, VOD: d.VOD, Choices: d.TranscodeChoices}
	var err error
	if p.AdminTitlePage, err = a.store.AdminTitlePageByID(ctx, id); errors.Is(err, store.ErrNotFound) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	p.View.Title = id
	for i, sh := range d.Side.Of(p.Kind).Shelves {
		if sh.Portal && sh.ID == p.Title.CategoryID || !sh.Portal && sh.Own == p.AdminTitle.Shelf && slices.Contains(sh.SourceIDs, p.AdminTitle.SourceID) {
			p.Shelf = &d.Side.Of(p.Kind).Shelves[i]
		}
	}
	if p.CanPlayOwn {
		if p.Channels, err = a.store.OwnChannels(ctx); err != nil {
			return nil, err
		}
	}
	if p.Kind == store.KindSeries && a.watchable() {
		episodes, err := a.store.Episodes(ctx, id)
		if err != nil {
			return nil, err
		}
		p.Parts = titleParts(episodes)
	}
	p.Watchable = a.watchable() && (p.Kind == store.KindMovie || len(p.Parts) > 0)
	return p, nil
}

// titlePart is a season of a series, to choose an episode of it.
type titlePart struct {
	Name     string
	Episodes []store.Episode
}

// titleParts puts a series' episodes, in order, under their seasons.
func titleParts(episodes []store.Episode) []titlePart {
	var out []titlePart
	for i, e := range episodes {
		if i == 0 || e.Season != episodes[i-1].Season {
			name := "Season " + strconv.Itoa(e.Season)
			if e.Season == 0 {
				name = "Specials"
			}
			out = append(out, titlePart{Name: name})
		}
		last := &out[len(out)-1]
		last.Episodes = append(last.Episodes, e)
	}
	return out
}

// PosterPath is where the admin gets the title's poster, "" if it has none.
func (p titlePanel) PosterPath() string { return artwork.AdminPosterPath(p.ID, p.AdminTitle.Poster) }

// ShelfURL returns the address of the title's shelf.
func (p titlePanel) ShelfURL() template.URL {
	return libraryView{Kind: p.Kind}.ShelfURL(p.Shelf.ID)
}

// Facts say when a film is from and how long it lasts, or how much of a
// series there is, such as "1957, 1 h 52 min".
func (p titlePanel) Facts() string {
	var out []string
	if y := p.AdminTitle.Year; y > 0 {
		out = append(out, strconv.Itoa(y))
	} else if d := p.Title.Details; d != nil && d.Year > 0 {
		out = append(out, strconv.Itoa(d.Year))
	}
	if p.Kind == store.KindSeries {
		if p.Episodes > 0 {
			out = append(out, count(p.Seasons)+" "+plural(p.Seasons, "season"), count(p.Episodes)+" "+plural(p.Episodes, "episode"))
		}
		return strings.Join(out, ", ")
	}
	var length time.Duration
	switch d := p.Title.Details; {
	case d != nil && d.Duration > 0:
		length = time.Duration(d.Duration) * time.Second
	case d != nil && d.Runtime > 0:
		length = time.Duration(d.Runtime) * time.Minute
	case p.Title.Summary.Runtime > 0:
		length = time.Duration(p.Title.Summary.Runtime) * time.Minute
	}
	if length >= time.Minute {
		out = append(out, lengthText(length))
	}
	return strings.Join(out, ", ")
}

// Plot says what the title is about, as far as Overscan knows.
func (p titlePanel) Plot() string {
	if d := p.Title.Details; d != nil && d.Plot != "" {
		return d.Plot
	}
	return p.Title.Summary.Plot
}

// PosterText says where the title's poster comes from.
func (p titlePanel) PosterText() string {
	switch {
	case p.PosterFrom == "":
		return "None"
	case p.PosterFailed:
		return "Its source's does not load"
	case p.PosterFrom == store.PosterFromTMDB:
		return "From TMDB"
	}
	return "From its source"
}

// LockText says whether the title needs the PIN, and why if it is not its
// own lock.
func (p titlePanel) LockText() string {
	switch {
	case p.Locked && !p.PINSet:
		return "Locked, once there is a PIN"
	case p.Own:
		return "It needs the PIN"
	case p.Locked && p.AdminTitle.Adult && p.Adult == store.AdultLock:
		return "It needs the PIN, as its source marks it for adults"
	case p.Locked:
		return "It needs the PIN, as its shelf does"
	}
	return "No PIN needed"
}

// Convert is what is set of the title's converting, as its select names it,
// and ConvertOptions what the select offers.
func (p titlePanel) Convert() string { return transcodeValue(p.TranscodeOwn) }

// ConvertOptions: see Convert.
func (p titlePanel) ConvertOptions() []transcodeOption {
	above := p.VOD
	if p.Shelf != nil && !p.Shelf.Transcode.AsNeeded() {
		above = p.Shelf.Transcode
	}
	return append([]transcodeOption{{store.ModeAsNeeded, "As its shelf says: " + transcodeText(above)}}, p.Choices...)
}

// maxWatchers is how many of those who watched a title the panel names.
const maxWatchers = 4

// WatchedText says who watched the title and how far, a line for each.
func (p titlePanel) WatchedText() []string {
	var out []string
	for i, w := range p.Watched {
		if i == maxWatchers && len(p.Watched) > maxWatchers+1 {
			return append(out, "And "+count(len(p.Watched)-i)+" more")
		}
		who := w.Account
		if !w.Only {
			who = w.Profile + " in " + w.Account
		}
		at := "to the end"
		if !w.Finished {
			at = "the first " + lengthText(max(time.Duration(w.Position)*time.Second, time.Minute))
		}
		if p.Kind == store.KindSeries {
			at = "season " + strconv.Itoa(w.Season) + " episode " + strconv.Itoa(w.Number) + ", " + at
		}
		out = append(out, who+", "+at)
	}
	return out
}

// PickKind is how the forms of the household's own channels name the
// title's kind.
func (p titlePanel) PickKind() string {
	if p.Kind == store.KindSeries {
		return "series"
	}
	return "film"
}

// shelfPanel is a shelf whose settings are open in the panel.
type shelfPanel struct {
	S       store.LibraryShelf
	View    libraryView
	CSRF    string
	Options []transcodeOption
}

func (d libraryData) shelfPanel(sh store.LibraryShelf) *shelfPanel {
	return &shelfPanel{S: sh, View: d.View, CSRF: d.CSRF, Options: d.ShelfTranscodeOptions()}
}

// Convert is the shelf's setting as its select names it.
func (p shelfPanel) Convert() string { return transcodeValue(p.S.Transcode) }

// CountText says what is on the shelf, and which sources bring it.
func (p shelfPanel) CountText() string {
	text := titlesText(p.View.Kind, p.S.Titles)
	if p.S.HiddenTitles > 0 {
		text += ", " + count(p.S.HiddenTitles) + " of them hidden"
	}
	return text + ". From " + andList(p.S.Sources) + "."
}

// wantTitles starts the reads of the sources' films and series that are
// due, as a device that opens them does, and says how those of the kind
// that the page shows stand. It waits a moment for a source whose titles
// were never read, so that a new one's are there at once.
func (a *Admin) wantTitles(ctx context.Context, kind string) (library.State, error) {
	var st library.State
	if a.lists == nil {
		return st, nil
	}
	// The other kind's reads start first, since this kind's may be waited
	// for.
	never := func(store.Source) bool { return false }
	for _, k := range []string{store.KindMovie, store.KindSeries} {
		if k != kind {
			if _, err := a.lists.WantNew(ctx, k, 0, never); err != nil {
				return st, err
			}
		}
	}
	if kind == "" {
		return st, nil
	}
	reads, err := a.store.LibraryReads(ctx)
	if err != nil {
		return st, err
	}
	known := map[int64]bool{}
	for _, r := range reads {
		known[r.SourceID] = known[r.SourceID] || r.Kind == kind && !r.ReadAt.IsZero()
	}
	return a.lists.WantNew(ctx, kind, titlesWait, func(src store.Source) bool { return !known[src.ID] })
}

// libraryData reads what a page of posters shows; ErrNotFound if its shelf
// is not there.
func (a *Admin) libraryData(ctx context.Context, lv libraryView, csrf string) (*libraryData, error) {
	d := &libraryData{View: lv, CSRF: csrf}
	var err error
	if d.Side, err = a.librarySide(ctx, sideList, lv); err != nil {
		return d, err
	}
	if lv.Shelf != 0 {
		shelves := d.Side.Of(lv.Kind).Shelves
		i := slices.IndexFunc(shelves, func(sh store.LibraryShelf) bool { return sh.ID == lv.Shelf })
		if i < 0 {
			return d, store.ErrNotFound
		}
		d.Selected = &shelves[i]
	}
	if d.PINSet, err = a.pinSet(ctx); err != nil {
		return d, err
	}
	if d.Locks, err = a.store.LibraryLocks(ctx); err != nil {
		return d, err
	}
	if d.Adult, err = a.store.AdultMarks(ctx); err != nil {
		return d, err
	}
	if d.VOD, err = a.store.VODTranscode(ctx); err != nil {
		return d, err
	}
	d.TranscodeChoices = a.transcodeOptions(ctx, "")[1:]
	return d, nil
}

// readTitles reads the page's titles.
func (a *Admin) readTitles(ctx context.Context, d *libraryData) error {
	q := store.TitleQuery{Kind: d.View.Kind, Shelf: d.Selected, List: d.View.List, Since: a.now().Add(-recentTitles),
		Text: d.View.Query, Order: d.View.Order}
	if q.Order == "" {
		q.Order = store.ByAdded
	}
	offset := (d.View.Page - 1) * pagePosters
	var err error
	if d.Titles, d.Total, err = a.store.AdminTitles(ctx, q, offset, pagePosters); err != nil {
		return err
	}
	if len(d.Titles) > 0 {
		d.First, d.Last = offset+1, offset+len(d.Titles)
	}
	if d.View.Page > 1 {
		d.Prev = d.View.Page - 1
	}
	if offset+len(d.Titles) < d.Total {
		d.Next = d.View.Page + 1
	}
	return nil
}

// libraryPage shows the films or the series.
func (a *Admin) libraryPage(kind string) signedInFn {
	return func(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
		lv := parseLibraryView(kind, r.URL.Query())
		if kind == "" && lv.List == "" {
			http.Redirect(w, r, "/admin/movies", http.StatusFound)
			return
		}
		a.showLibrary(w, r, s, http.StatusOK, lv, r.URL.Query().Get("settings") == "1", view{})
	}
}

// libraryFailed says that the library cannot be read.
func (a *Admin) libraryFailed(w http.ResponseWriter, r *http.Request, s store.AdminSession, err error) {
	a.log.Error("cannot read the films or series for the admin", "error", err)
	a.message(w, r, http.StatusInternalServerError, "Library", "Something went wrong; the server's log says what.", &s)
}

// showLibrary renders a page of posters at a view, with v's alerts, and
// with the settings of its shelf open if settings is set.
func (a *Admin) showLibrary(w http.ResponseWriter, r *http.Request, s store.AdminSession, status int, lv libraryView, settings bool, v view) {
	ctx := r.Context()
	reads, err := a.wantTitles(ctx, lv.Kind)
	if err != nil {
		a.libraryFailed(w, r, s, err)
		return
	}
	d, err := a.libraryData(ctx, lv, s.CSRFToken)
	if errors.Is(err, store.ErrNotFound) {
		if v.Error == "" {
			v.Error = "That shelf is no longer there."
		}
		lv.Shelf = 0
		d, err = a.libraryData(ctx, lv, s.CSRFToken)
	}
	if err == nil {
		err = a.readTitles(ctx, d)
	}
	if err == nil && lv.Title != 0 {
		if d.Open, err = a.titlePanel(ctx, d, lv.Title); d.Open == nil && v.Error == "" {
			v.Error = "That title is no longer there."
		}
	}
	if err != nil {
		a.libraryFailed(w, r, s, err)
		return
	}
	d.Reading, d.ReadError = reads.Loading && reads.Read < reads.Sources, strings.TrimSuffix(reads.Error, ".")
	if d.Open != nil {
		// The panel may cover the page, so it says what happened.
		d.Open.Error, d.Open.Notice, v.Error, v.Notice = v.Error, v.Notice, "", ""
	}
	if settings && d.Selected != nil && d.Open == nil {
		d.Settings = d.shelfPanel(*d.Selected)
	}
	v.Title, v.Section, v.Session, v.Data = d.Heading()+" · Library", "library", &s, d
	a.render(w, r, status, "library", v)
}

// titlePanelPage answers with a title's panel, for htmx to put beside the
// posters.
func (a *Admin) titlePanelPage(kind string) signedInFn {
	return func(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			a.notFound(w, r)
			return
		}
		ctx := r.Context()
		lv := parseLibraryView(kind, r.URL.Query())
		d, err := a.libraryData(ctx, lv, s.CSRFToken)
		if errors.Is(err, store.ErrNotFound) {
			lv.Shelf = 0
			d, err = a.libraryData(ctx, lv, s.CSRFToken)
		}
		var p *titlePanel
		if err == nil {
			p, err = a.titlePanel(ctx, d, id)
		}
		if err != nil {
			a.log.Error("cannot show a title", "error", err)
			http.Error(w, "Something went wrong; the server's log says what.", http.StatusInternalServerError)
			return
		}
		if p == nil {
			a.notFound(w, r)
			return
		}
		a.fragment(w, r, http.StatusOK, "library", "title-panel-fragment", view{Session: &s, Data: p})
	}
}

// shelfPanelPage answers with the panel of a shelf's settings, for htmx.
func (a *Admin) shelfPanelPage(kind string) signedInFn {
	return func(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
		lv := parseLibraryView(kind, r.URL.Query())
		lv.Shelf, _ = strconv.ParseInt(r.PathValue("id"), 10, 64)
		d, err := a.libraryData(r.Context(), lv, s.CSRFToken)
		if errors.Is(err, store.ErrNotFound) || err == nil && d.Selected == nil {
			a.notFound(w, r)
			return
		}
		if err != nil {
			a.log.Error("cannot show a shelf's settings", "error", err)
			http.Error(w, "Something went wrong; the server's log says what.", http.StatusInternalServerError)
			return
		}
		a.fragment(w, r, http.StatusOK, "library", "shelf-panel-fragment", view{Session: &s, Data: d.shelfPanel(*d.Selected)})
	}
}

// libraryDone answers a change made from a page of posters: the page again
// with what happened, for htmx, or else a redirect back to the view the
// form came from.
func (a *Admin) libraryDone(w http.ResponseWriter, r *http.Request, s store.AdminSession, lv libraryView, err error, notice string) {
	var bad *editError
	switch {
	case errors.As(err, &bad):
		a.showLibrary(w, r, s, bad.status, lv, false, view{Error: bad.text})
	case err != nil:
		a.log.Error("cannot change the films or series", "error", err)
		a.showLibrary(w, r, s, http.StatusInternalServerError, lv, false, view{Error: "Something went wrong; the server's log says what."})
	case r.Header.Get("HX-Request") == "true":
		a.showLibrary(w, r, s, http.StatusOK, lv, false, view{Notice: notice})
	case lv.Title != 0:
		http.Redirect(w, r, string(lv.TitleURL(lv.Title)), http.StatusSeeOther)
	default:
		http.Redirect(w, r, string(lv.URL(0)), http.StatusSeeOther)
	}
}

// saveShelf saves the panel of a shelf's settings: its name, what is
// converted of its titles, and whether it shows and is locked. It says what
// it did.
func (a *Admin) saveShelf(r *http.Request, kind string, id int64) (string, error) {
	ctx := r.Context()
	sh, err := a.libraryShelf(ctx, kind, id)
	if err != nil {
		return "", err
	}
	t, err := parseTranscodeValue(r.PostFormValue("transcode"))
	if err != nil {
		return "", err
	}
	name := strings.TrimSpace(r.PostFormValue("name"))
	if name == "" {
		name = sh.Own
	}
	if name != sh.Name {
		if err := a.renameShelf(ctx, kind, sh, name); err != nil {
			return "", err
		}
	}
	if t != sh.Transcode {
		if err := a.setShelfTranscode(ctx, kind, sh, t); err != nil {
			return "", err
		}
	}
	if hidden := r.PostFormValue("shown") != "1"; hidden != sh.Hidden {
		if err := a.hideShelf(ctx, kind, sh, hidden); err != nil {
			return "", err
		}
	}
	if locked := r.PostFormValue("locked") == "1"; locked != sh.Locked {
		if err := a.lockShelf(ctx, kind, sh, locked); err != nil {
			return "", err
		}
	}
	return "Saved " + name + ".", nil
}

// shelvesData is what the page that puts the shelves in order shows.
type shelvesData struct {
	View    libraryView
	Side    *librarySide
	Shelves []store.LibraryShelf
	Ordered bool // the administrator put some in an order of their own
}

// Ways are the page's views: the films' shelves and the series'.
func (d shelvesData) Ways() []sideLink {
	var out []sideLink
	for _, k := range []*libraryKindSide{&d.Side.Films, &d.Side.Series} {
		out = append(out, sideLink{Name: k.Name(), URL: libraryView{Kind: k.Kind}.ShelvesURL(), Count: len(k.Shelves), Current: k.Kind == d.View.Kind})
	}
	return out
}

// From names the sources of a shelf.
func (shelvesData) From(sh store.LibraryShelf) string { return shortList(sh.Sources, 3) }

// Titles says how many titles are on a shelf, as far as Overscan read a
// portal's.
func (d shelvesData) Titles(sh store.LibraryShelf) string {
	if sh.Portal && sh.Total > sh.Titles {
		return count(sh.Titles) + " of " + count(sh.Total) + " read"
	}
	return count(sh.Titles)
}

// shelvesPage shows the shelves of films or of series in their order.
func (a *Admin) shelvesPage(kind string) signedInFn {
	return func(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
		a.showShelves(w, r, s, http.StatusOK, kind, view{})
	}
}

func (a *Admin) showShelves(w http.ResponseWriter, r *http.Request, s store.AdminSession, status int, kind string, v view) {
	d := shelvesData{View: libraryView{Kind: kind}}
	var err error
	if d.Side, err = a.librarySide(r.Context(), sideShelves, d.View); err != nil {
		a.libraryFailed(w, r, s, err)
		return
	}
	d.Shelves = d.Side.Of(kind).Shelves
	d.Ordered = slices.ContainsFunc(d.Shelves, func(sh store.LibraryShelf) bool { return sh.Placed })
	v.Title, v.Section, v.Session, v.Data = "Shelves · Library", "library", &s, d
	a.render(w, r, status, "shelves", v)
}

// shelvesDone answers a change made from the page of the shelves, as
// libraryDone does.
func (a *Admin) shelvesDone(w http.ResponseWriter, r *http.Request, s store.AdminSession, kind string, err error, notice string) {
	var bad *editError
	switch {
	case errors.As(err, &bad):
		a.showShelves(w, r, s, bad.status, kind, view{Error: bad.text})
	case err != nil:
		a.log.Error("cannot change the shelves", "error", err)
		a.showShelves(w, r, s, http.StatusInternalServerError, kind, view{Error: "Something went wrong; the server's log says what."})
	case r.Header.Get("HX-Request") == "true":
		a.showShelves(w, r, s, http.StatusOK, kind, view{Notice: notice})
	default:
		http.Redirect(w, r, string(libraryView{Kind: kind}.ShelvesURL()), http.StatusSeeOther)
	}
}

// shelfAction answers a shelf's forms: its settings, from its page, and
// up, down and to a place, from the page of the shelves.
func (a *Admin) shelfAction(kind string) signedInFn {
	return func(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
		ctx := r.Context()
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			a.notFound(w, r)
			return
		}
		action := r.PathValue("action")
		if action == "settings" {
			done, err := a.saveShelf(r, kind, id)
			a.libraryDone(w, r, s, parseLibraryView(kind, backValues(r)), err, done)
			return
		}
		var to func(at int) int
		switch action {
		case "up":
			to = func(at int) int { return at - 1 }
		case "down":
			to = func(at int) int { return at + 1 }
		case "place":
			place, err := strconv.Atoi(strings.TrimSpace(r.PostFormValue("place")))
			if err != nil || place < 1 {
				a.shelvesDone(w, r, s, kind, badEdit(http.StatusBadRequest, "bad_place", "A shelf's place is a whole number from 1."), "")
				return
			}
			to = func(int) int { return place - 1 }
		default:
			a.notFound(w, r)
			return
		}
		done, err := a.moveShelf(ctx, kind, id, to)
		a.shelvesDone(w, r, s, kind, err, done)
	}
}

// shelfOrderReset gives every shelf back its sources' order.
func (a *Admin) shelfOrderReset(kind string) signedInFn {
	return func(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
		a.shelvesDone(w, r, s, kind, a.orderShelves(r.Context(), kind, nil), "The shelves are in their sources' order again.")
	}
}

// titlesAction hides, shows, locks or unlocks the ticked titles, or the one
// in the panel, or sets whether they are converted.
func (a *Admin) titlesAction(kind string) signedInFn {
	return func(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
		ctx := r.Context()
		lv := parseLibraryView(kind, backValues(r))
		var ids []int64
		for _, v := range r.PostForm["ids"] {
			id, err := strconv.ParseInt(v, 10, 64)
			if err != nil || id <= 0 {
				a.libraryDone(w, r, s, lv, badEdit(http.StatusBadRequest, "bad_form", "Those are not titles."), "")
				return
			}
			ids = append(ids, id)
		}
		action := r.PostFormValue("action")
		var n int
		var err error
		var t store.Transcode
		if action == "notranscode" {
			t.Never = true
		}
		switch action {
		case "hide", "show":
			n, err = a.hideTitles(ctx, ids, action == "hide")
		case "lock", "unlock":
			n, err = a.lockTitles(ctx, ids, action == "lock")
		case "notranscode", "transcodeshelf":
			n, err = a.setTitlesTranscode(ctx, ids, t)
		case "transcode":
			if t, err = parseTranscodeValue(r.PostFormValue("transcode")); err == nil {
				n, err = a.setTitlesTranscode(ctx, ids, t)
			}
			switch {
			case t.Never:
				action = "notranscode"
			case t.AsNeeded():
				action = "transcodeshelf"
			}
		default:
			err = badEdit(http.StatusBadRequest, "bad_form", "Choose what to do with the titles.")
		}
		if err != nil {
			a.libraryDone(w, r, s, lv, err, "")
			return
		}
		what, they := titlesText(kind, n), "They need"
		if n == 1 {
			they = "It needs"
			if t, err := a.store.AdminTitleByID(ctx, ids[0]); err == nil {
				what = t.Name
			}
		}
		a.libraryDone(w, r, s, lv, nil, map[string]string{
			"hide":           "Hid " + what + " from TVs.",
			"show":           "Showed " + what + " again.",
			"lock":           "Locked " + what + ". " + they + " the PIN to play.",
			"unlock":         "Unlocked " + what + ". A locked shelf keeps what is on it locked.",
			"notranscode":    "Overscan never converts " + what + " now.",
			"transcodeshelf": "Overscan converts " + what + " as the shelf says.",
			"transcode":      "Overscan always converts " + what + " now, with " + t.Profile + ".",
		}[action])
	}
}
