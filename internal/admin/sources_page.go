// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"overscan.gureet.ca/internal/catalog"
	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
)

// The pages.

// refreshChoices are the intervals that the form offers, besides a source's
// own.
var refreshChoices = []time.Duration{15 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour, 3 * time.Hour,
	6 * time.Hour, 12 * time.Hour, 24 * time.Hour, 48 * time.Hour, 7 * 24 * time.Hour}

// every says how often, as "every 6 hours".
func every(d time.Duration) string {
	switch {
	case d%(24*time.Hour) == 0:
		n := int(d / (24 * time.Hour))
		return fmt.Sprintf("%d %s", n, plural(n, "day"))
	case d%time.Hour == 0:
		n := int(d / time.Hour)
		return fmt.Sprintf("%d %s", n, plural(n, "hour"))
	default:
		n := int(d / time.Minute)
		return fmt.Sprintf("%d %s", n, plural(n, "minute"))
	}
}

// count writes a number with commas between the thousands.
func count(n int) string {
	s := strconv.Itoa(n)
	if n < 0 {
		return "-" + count(-n)
	}
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// sourceForm is what the form to add or change a source shows.
type sourceForm struct {
	ID        int64 // 0 for a new source
	First     bool  // the first source of a new server, in the first steps (D200)
	Settings  source.Settings
	SavedType string // the saved source's type, "" for a new source
	SavedName string
	Host      string
	Address   store.AddressState
	Tested    *catalog.Tested // what a test found
	TestErr   string          // why a test failed
	// Bring is set when a new source is to bring only the categories
	// ticked once its first read lists them (D135).
	Bring bool
	// Upload is the playlist file that the form uploaded, which it sends
	// again (D156); nil for none.
	Upload *upload
}

// sourceUpload takes the playlist file that a form of an M3U source sends
// into its address (D156).
func (a *Admin) sourceUpload(r *http.Request, settings *source.Settings, err error) (*upload, error) {
	if settings.Type != source.TypeM3U {
		return nil, err
	}
	return a.formFile(r, playlistFiles, &settings.URL, err)
}

// UsesUpload reports whether the form's address is its uploaded playlist
// file, which the address's field leaves out.
func (f sourceForm) UsesUpload() bool {
	return f.Upload != nil && f.Settings.URL == f.Upload.Path
}

// RefreshChoices returns the intervals to offer, with the form's own.
func (f sourceForm) RefreshChoices() []refreshChoice {
	own := f.Settings.Refresh
	durations := slices.Clone(refreshChoices)
	if own > 0 && !slices.Contains(durations, own) {
		durations = append(durations, own)
		slices.Sort(durations)
	}
	out := make([]refreshChoice, len(durations))
	for i, d := range durations {
		out[i] = refreshChoice{D: d, Selected: d == own}
	}
	return out
}

type refreshChoice struct {
	D        time.Duration
	Selected bool
}

// Seconds is the choice's value in the form.
func (c refreshChoice) Seconds() int64 { return int64(c.D / time.Second) }

// Label is how the form names the choice.
func (c refreshChoice) Label() string { return "Every " + strings.TrimPrefix(every(c.D), "1 ") }

// AddressLocked reports whether the saved address was saved with another
// key file.
func (f sourceForm) AddressLocked() bool { return f.ID != 0 && f.Address == store.AddressLocked }

// AddressMissing reports whether the source has no address saved.
func (f sourceForm) AddressMissing() bool { return f.ID != 0 && f.Address == store.AddressMissing }

// IsXtream reports whether the form is for an Xtream source.
func (f sourceForm) IsXtream() bool { return f.Settings.Type == source.TypeXtream }

// IsJellyfin reports whether the form is for a Jellyfin source.
func (f sourceForm) IsJellyfin() bool { return f.Settings.Type == source.TypeJellyfin }

// IsPlex reports whether the form is for a Plex source.
func (f sourceForm) IsPlex() bool { return f.Settings.Type == source.TypePlex }

// IsFolder reports whether the form is for a folder.
func (f sourceForm) IsFolder() bool { return f.Settings.Type == source.TypeFolder }

// IsStalker reports whether the form is for a Stalker portal.
func (f sourceForm) IsStalker() bool { return f.Settings.Type == source.TypeStalker }

// IsM3U reports whether the form is for an M3U source, the type it starts
// with.
func (f sourceForm) IsM3U() bool {
	return !f.IsXtream() && !f.IsJellyfin() && !f.IsPlex() && !f.IsFolder() && !f.IsStalker()
}

// ChannelLimit is the limit of streams that the form offers for a source of
// channels, and LibraryLimit the one for a media server or a folder: the
// form's own for its type, and the default for the other.
func (f sourceForm) ChannelLimit() int {
	if !f.Settings.HasChannels() {
		return source.DefaultMaxConnections
	}
	return f.Settings.MaxConnections
}

// LibraryLimit: see ChannelLimit.
func (f sourceForm) LibraryLimit() int {
	if !f.Settings.HasChannels() {
		return f.Settings.MaxConnections
	}
	return source.DefaultLimit(source.TypeJellyfin)
}

// Found says what a test found.
func (f sourceForm) Found() string {
	if f.Tested == nil {
		return ""
	}
	if f.Tested.Folder != "" {
		return fmt.Sprintf("Overscan can read the folder %s: it holds %s %s and %s series. Nothing has been saved yet.",
			f.Tested.Folder, count(f.Tested.Films), plural(f.Tested.Films, "film"), count(f.Tested.Series))
	}
	if s := f.Tested.Server; s != nil {
		text := "The server took the API key. It is Jellyfin " + s.Version
		if f.IsPlex() {
			text = "The server took the token. It is Plex Media Server " + s.Version
		}
		if s.Name != "" {
			text += ", named " + s.Name
		}
		libraries := "its " + count(len(f.Tested.Libraries)) + " libraries"
		if len(f.Tested.Libraries) == 1 {
			libraries = "its library"
		}
		return text + fmt.Sprintf(". Boxes would see the films and series in %s: %s. Nothing has been saved yet.",
			libraries, andList(f.Tested.Libraries))
	}
	text := fmt.Sprintf("The address works: it lists %s %s.", count(f.Tested.Channels), plural(f.Tested.Channels, "channel"))
	if a := f.Tested.Account; a != nil {
		text = "The server accepted the login. " + accountText(a.ExpiresAt, a.MaxConnections) +
			fmt.Sprintf(" It lists %s live %s.", count(f.Tested.Channels), plural(f.Tested.Channels, "channel"))
		if f.IsStalker() {
			text = "The portal took the box. " + accountText(a.ExpiresAt, 0) +
				fmt.Sprintf(" It lists %s live %s.", count(f.Tested.Channels), plural(f.Tested.Channels, "channel"))
		}
	}
	if f.Tested.Channels > catalog.MaxChannels {
		text += fmt.Sprintf(" Overscan keeps %s of one source, the first of the categories that you take.", count(catalog.MaxChannels))
	}
	server := f.IsXtream() || f.IsStalker()
	switch n := f.Tested.Skipped; {
	case n == 1 && server:
		text += " It would leave out 1 other entry, which repeats one or cannot be read."
	case n > 1 && server:
		text += fmt.Sprintf(" It would leave out %s other entries, which repeat one or cannot be read.", count(n))
	case n == 1:
		text += " It would leave out 1 other entry: a movie, a series or one that cannot play, such as an address that is not http or https."
	case n > 1:
		text += fmt.Sprintf(" It would leave out %s other entries: movies, series or ones that cannot play, such as an address that is not http or https.", count(n))
	}
	return text + " Nothing has been saved yet."
}

// accountText says when an account runs out and how many streams it allows,
// as far as its server says.
func accountText(expires time.Time, limit int) string {
	text := "The account does not run out"
	if !expires.IsZero() {
		text = "The account runs until " + expires.UTC().Format("2 January 2006")
	}
	if limit > 0 {
		return text + fmt.Sprintf(", and allows %d %s at once.", limit, plural(limit, "stream"))
	}
	return text + "."
}

// andList joins names as in "Films, Shows and Home".
func andList(names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// sourceRow is a source on the list.
type sourceRow struct {
	store.Source
	Now time.Time
	// Films and Series are what the reads of an Xtream, a Jellyfin or a Plex
	// source's films and series did; zero if none has ended.
	Films, Series store.LibraryRead
	// Brings is what it brings of each kind of category that it has
	// (D135); none for a folder.
	Brings []bringSummary
	// Posters is how far the lookup of its posters is (D183); nil while it
	// is off.
	Posters *posterLookup
	// Ahead is how far reading a portal's categories that are picked for
	// players is (D204); nil if none is.
	Ahead *libraryAhead
}

// FilmsLine says what the reads of the source's films did.
func (r sourceRow) FilmsLine() string { return r.libraryLine(r.Films, "film", "Movies") }

// SeriesLine says what the reads of the source's series did.
func (r sourceRow) SeriesLine() string { return r.libraryLine(r.Series, "series", "Series") }

// libraryLine says what the reads of a source's films or series did: how
// many it listed and when, or why the last read failed. A box's screen
// for them starts the first read (D63).
func (r sourceRow) libraryLine(read store.LibraryRead, noun, screen string) string {
	if read.ReadAt.IsZero() && read.Error == "" {
		return "Not read yet: Overscan reads them when a box first opens " + screen + "."
	}
	text := ""
	switch {
	case !read.ReadAt.IsZero() && r.IsStalker():
		// A portal's are read a page at a time as boxes browse them (D77).
		text = fmt.Sprintf("%s %s read so far, a page at a time as boxes browse them; its categories read %s",
			count(read.Titles), pluralNoun(read.Titles, noun), ago(read.ReadAt, r.Now))
	case !read.ReadAt.IsZero():
		text = fmt.Sprintf("%s %s, read %s", count(read.Titles), pluralNoun(read.Titles, noun), ago(read.ReadAt, r.Now))
	}
	if read.Error != "" {
		if text != "" {
			text += ". "
		}
		text += "The last read failed, " + ago(read.TriedAt, r.Now) + ": " + read.Error
	}
	return text
}

// pluralNoun returns noun for one and its plural otherwise; series is the
// same for both.
func pluralNoun(n int, noun string) string {
	if noun == "series" {
		return noun
	}
	return plural(n, noun)
}

// Every says how often the source is read.
func (r sourceRow) Every() string { return every(r.Refresh) }

// IsXtream reports whether the source is an Xtream server.
func (r sourceRow) IsXtream() bool { return r.Type == source.TypeXtream }

// IsStalker reports whether the source is a Stalker portal.
func (r sourceRow) IsStalker() bool { return r.Type == source.TypeStalker }

// LibraryOnly reports whether the source has films and series and no
// channels, so that its read only checks it: a media server or a folder.
func (r sourceRow) LibraryOnly() bool { return !r.Settings().HasChannels() }

// HasLibrary reports whether the source has films and series.
func (r sourceRow) HasLibrary() bool { return r.Settings().HasLibrary() }

// Kind names the kind of source, as its badge does.
func (r sourceRow) Kind() string {
	switch r.Type {
	case source.TypeXtream:
		return "Xtream server"
	case source.TypeJellyfin:
		return "Jellyfin server"
	case source.TypePlex:
		return "Plex server"
	case source.TypeFolder:
		return "Folder"
	case source.TypeStalker:
		return "Stalker portal"
	case source.TypeOwn:
		return "Own channels"
	}
	return "M3U playlist"
}

// DeleteQuestion asks whether to delete the source, saying what goes with
// it.
func (r sourceRow) DeleteQuestion() string {
	q := "Delete " + r.Name + "? "
	switch r.Type {
	case source.TypeXtream, source.TypeStalker:
		return q + "Its channels leave your playlists, with what you changed about them, and its films and series leave the boxes, with how far each profile got in them."
	case source.TypeJellyfin, source.TypePlex:
		return q + "Its films and series leave the boxes, with how far each profile got in them."
	case source.TypeFolder:
		return q + "Its films and series leave the boxes, with how far each profile got in them. The folder and its files stay as they are."
	}
	return q + "Its channels leave your playlists, with what you changed about them."
}

// What names what boxes see of the source.
func (r sourceRow) What() string {
	switch r.Type {
	case source.TypeXtream, source.TypeStalker:
		return "its channels, films and series"
	case source.TypeJellyfin, source.TypePlex, source.TypeFolder:
		return "its films and series"
	}
	return "its channels"
}

// AccountLine says what the server last said about the account, "" if it
// has said nothing.
func (r sourceRow) AccountLine() string {
	a := r.Account
	switch {
	case a.Status == "":
		return ""
	case !strings.EqualFold(a.Status, "active"):
		return a.Status
	case a.ExpiresAt.IsZero():
		return "Active"
	}
	return "Active until " + a.ExpiresAt.UTC().Format("2 Jan 2006")
}

// GuideLine says what the source's guide gave at its last read.
func (r sourceRow) GuideLine() string {
	g := r.Guide
	switch {
	case !r.IsXtream() && !r.IsStalker() && !g.Listed:
		return "None named"
	case g.ReadAt.IsZero():
		return "Not read yet"
	case g.Error != "" && g.Programmes == 0:
		return "Not read"
	}
	return fmt.Sprintf("%s %s, read %s", count(g.Channels), plural(g.Channels, "channel"), ago(g.ReadAt, r.Now))
}

// Limit says how many streams the source may run at once.
func (r sourceRow) Limit() string {
	limit := r.StreamLimit()
	switch {
	case limit == 0:
		return "No limit"
	case limit == r.Account.MaxConnections && limit != r.MaxConnections:
		return strconv.Itoa(limit) + ", the account's limit"
	}
	return strconv.Itoa(limit)
}

// AddressLocked reports whether the address was saved with another key file.
func (r sourceRow) AddressLocked() bool { return r.Address == store.AddressLocked }

// AddressMissing reports whether no address is saved.
func (r sourceRow) AddressMissing() bool { return r.Address == store.AddressMissing }

// LastRead says when it was last read.
func (r sourceRow) LastRead() string { return ago(r.RefreshedAt, r.Now) }

// bringRow is a kind of thing that a source brings, on its page.
type bringRow struct {
	Name string // Channels, Films, Series, Guide or Logos
	Text string // how much of it the household takes
	Note string // what is said below that
	Bad  bool   // the note says what is wrong
	Last string // the last change that a read found, or when it was read
	Link string // where it is chosen, or looked at
	Open string // what the link says
}

// changeText says what the last change to what a source brings was, "" while
// none is known.
func changeText(c store.ListChange, now time.Time) string {
	var parts []string
	if c.New > 0 {
		parts = append(parts, count(c.New)+" new")
	}
	if c.Gone > 0 {
		parts = append(parts, count(c.Gone)+" gone")
	}
	if len(parts) == 0 {
		return ""
	}
	return upperFirst(andList(parts)) + " " + whenText(c.At, now)
}

// takenText says how many of what a source lists the household takes, as in
// "53 of 412, in 6 categories". n is how many it takes.
func takenText(n int, b bringSummary) string {
	text := "All " + count(n)
	switch {
	case n == 0 && b.Items <= 0:
		return "None"
	case n == 0:
		return "None of " + count(b.Items)
	case b.Items > n:
		text = count(n) + " of " + count(b.Items)
	case b.Items < 0:
		text = count(n)
	}
	if b.In > 1 {
		text += fmt.Sprintf(", in %s categories", count(b.In))
	}
	return text
}

// overText says that the source lists more than Overscan keeps of one, n being
// how many it keeps, and what makes room for others; "" if it does not
// (D205).
func overText(n int, b bringSummary) string {
	over := b.Over(n)
	if over == 0 {
		return ""
	}
	what := "channels"
	switch b.Kind.Kind {
	case store.KindMovie:
		what = "films"
	case store.KindSeries:
		what = "series"
	}
	return fmt.Sprintf("Overscan keeps %s %s of one source, the first that it lists. %s more did not fit: leave out categories that nobody watches to make room.",
		count(b.Most), what, count(over))
}

// bringRows are what the source brings, by kind.
func (d sourcePage) bringRows() []bringRow {
	var out []bringRow
	for _, b := range d.Brings {
		row := bringRow{Name: b.Kind.Tab, Link: sourcePath(d.ID) + "/categories?kind=" + b.Kind.Path, Open: "Choose"}
		if b.Kind.Kind == store.KindLive {
			row.Name, row.Last = "Channels", changeText(d.Changed, d.Now)
			row.Text, row.Note = takenText(d.Channels, b), overText(d.Channels, b)
			if d.Unread() {
				row.Text = "Not read yet"
			}
		} else {
			d.libraryRow(&row, b)
		}
		out = append(out, row)
	}
	if d.Type == source.TypeFolder {
		for _, k := range categoryKinds[1:] {
			row := bringRow{Name: k.Tab, Link: "/admin/" + k.Path, Open: "Look"}
			d.libraryRow(&row, bringSummary{Kind: k})
			out = append(out, row)
		}
	}
	if d.LibraryOnly() || d.Unread() {
		return out
	}
	guide := bringRow{Name: "Guide", Link: allGuidesPath + "/channels", Open: "Find theirs"}
	switch g := d.Guide; {
	case !d.Listing.HasGuide():
		guide.Text = "None: its playlist names no guide"
	case d.Listing.Reading:
		guide.Text, guide.Last = fillText(d.Listing.Fill.Filled, d.Listing.Fill.Channels), "Reading it now"
	case d.Listing.Unread() && g.Error == "":
		guide.Text = "Not read yet"
	default:
		guide.Text, guide.Last = fillText(d.Listing.Fill.Filled, d.Listing.Fill.Channels), "Read "+whenText(g.ReadAt, d.Now)
	}
	if e := d.Guide.Error; e != "" {
		guide.Note, guide.Bad, guide.Last = "Its last read failed: "+e, true, "Tried "+whenText(d.Guide.ReadAt, d.Now)
	}
	if d.Listing.Fill.Filled >= d.Listing.Fill.Channels {
		guide.Link = ""
	}
	logos := bringRow{Name: "Logos", Text: fillText(d.Use.Logos, d.Channels), Link: allLogosPath + "/channels", Open: "Find theirs"}
	if d.Use.Logos >= d.Channels {
		logos.Link = ""
	}
	return append(out, guide, logos)
}

// fillText says how many of a source's channels it gives a guide, or a logo.
func fillText(n, of int) string {
	switch {
	case of == 0:
		return "None"
	case n == 0:
		return fmt.Sprintf("None of the %s %s", count(of), plural(of, "channel"))
	case n >= of:
		return fmt.Sprintf("Every one of the %s %s", count(of), plural(of, "channel"))
	}
	return fmt.Sprintf("%s of the %s %s", count(n), count(of), plural(of, "channel"))
}

// libraryRow fills in the row of the source's films or series.
func (d sourcePage) libraryRow(row *bringRow, b bringSummary) {
	read, screen := d.Films, "Movies"
	if b.Kind.Kind == store.KindSeries {
		read, screen = d.Series, "Series"
	}
	row.Last = changeText(read.Changed, d.Now)
	switch {
	case b.OnlyTicked && b.Ticked == 0 && read.Titles == 0:
		row.Text, row.Note = "None yet", "It brings only the categories that you tick."
	case read.ReadAt.IsZero():
		row.Text, row.Note = "Not read yet", "Overscan reads them when somebody first opens "+screen+" on a TV, or the Library here."
	case d.IsStalker():
		// A portal's are read a page at a time as boxes browse them (D77).
		row.Text, row.Note = count(read.Titles)+" read so far", "A page at a time, as TVs browse them."
		if d.Ahead != nil {
			row.Note = "A page at a time, as TVs browse them, and in the background for TV apps."
		}
	default:
		row.Text, row.Note = takenText(read.Titles, b), overText(read.Titles, b)
	}
	if read.Error != "" {
		row.Note, row.Bad = "The last read failed, "+ago(read.TriedAt, d.Now)+": "+read.Error, true
	}
}

// sourcePage is what a source's own page shows.
type sourcePage struct {
	homeSource
	Use store.SourceUse
	// Listing is its own guide, for a source of channels.
	Listing sourceGuideRow
	// NewCategory says what becomes of a category that it adds: one of the
	// newCategory choices.
	NewCategory string
	// Others reports whether its channels can move to another source.
	Others bool
	Typed  sourceTyped
}

// sourceTyped is what a form of a source's page sent and could not be saved,
// and the part of the page that says what came of a form.
type sourceTyped struct {
	Part   string
	Values url.Values
}

// Value returns what was typed in a field, or its saved value.
func (t sourceTyped) Value(field, saved string) string {
	if v, ok := t.Values[field]; ok && len(v) > 0 {
		return v[0]
	}
	return saved
}

// What becomes of a category that a source adds: its channels are taken and
// shown, taken but hidden in the playlists, or left out.
const (
	newCategoryShown  = "shown"
	newCategoryHidden = "hidden"
	newCategoryOut    = "out"
)

// Rows are what the source brings.
func (d sourcePage) Rows() []bringRow { return d.bringRows() }

// kindText says what a source of a type is.
func kindText(kind string) string {
	switch kind {
	case source.TypeXtream:
		return "an Xtream server"
	case source.TypeStalker:
		return "a Stalker portal"
	case source.TypeJellyfin:
		return "a Jellyfin server"
	case source.TypePlex:
		return "a Plex server"
	case source.TypeFolder:
		return "a folder on this server"
	}
	return "an M3U playlist"
}

// KindText says what the source is, as the page's first words.
func (d sourcePage) KindText() string { return upperFirst(kindText(d.Type)) }

// Unread reports whether the source has not been read yet, so that nothing is
// known of what it brings.
func (d sourcePage) Unread() bool { return d.RefreshedAt.IsZero() && d.Channels == 0 }

// ReadText says when the source was last read and how that went.
func (d sourcePage) ReadText() string {
	read := "read"
	if d.LibraryOnly() {
		read = "checked"
	}
	switch {
	case !d.Enabled:
		return "It is off, so TVs do not see " + d.What() + "."
	case d.AddressLocked() || d.AddressMissing():
		return "Overscan cannot read it."
	case d.RefreshedAt.IsZero():
		return "Overscan is reading it for the first time."
	case d.RefreshError != "":
		return "Last tried " + whenText(d.RefreshedAt, d.Now) + ", which failed."
	}
	return "Last " + read + " " + whenText(d.RefreshedAt, d.Now) + ", and nothing went wrong."
}

// FailText says what went wrong with the last read, "" if nothing did.
func (d sourcePage) FailText() string {
	switch {
	case !d.Enabled || d.RefreshError == "" || d.AddressLocked() || d.AddressMissing():
		return ""
	case d.LibraryOnly():
		return "The last check failed: " + strings.TrimSuffix(d.RefreshError, ".") + "."
	case d.Channels == 0:
		return "The last read failed: " + strings.TrimSuffix(d.RefreshError, ".") + "."
	}
	return "The last read failed: " + strings.TrimSuffix(d.RefreshError, ".") + ". TVs still see the channels from the read before."
}

// EndTitle says when the subscription ends, with its date.
func (d sourcePage) EndTitle() string {
	text := d.EndsText()
	if at := d.Account.ExpiresAt; text != "" && !at.IsZero() {
		text += ", on " + at.Local().Format("2 January")
		if at.Local().Year() != d.Now.Local().Year() {
			text += at.Local().Format(" 2006")
		}
	}
	return text
}

// EndText says what the end of the subscription does.
func (d sourcePage) EndText() string {
	var parts []string
	if n := d.Use.Plays; n > 0 {
		parts = append(parts, fmt.Sprintf("%s %s from it", count(n), map[bool]string{true: "channel plays", false: "channels play"}[n == 1]))
	}
	if n := d.Use.Backs; n > 0 {
		words := map[bool]string{true: "one more turns to it when its own does not start", false: count(n) + " more turn to it when their own do not start"}[n == 1]
		if len(parts) == 0 {
			words = strings.Replace(words, "more", "channels", 1)
			if n == 1 {
				words = "One channel turns to it when its own does not start"
			}
		}
		parts = append(parts, words)
	}
	text := ""
	if len(parts) > 0 {
		text = strings.Join(parts, ", and ") + ". "
	}
	return text + "If you renew it, nothing else needs to change. If you get a new login, change it here, and everything carries on."
}

// NextText says when the source is read again.
func (d sourcePage) NextText() string {
	switch next := d.RefreshedAt.Add(d.Refresh); {
	case !d.Enabled:
		return "Once it is on."
	case d.RefreshedAt.IsZero():
		return ""
	case d.RefreshError != "":
		return "It tries again sooner after a read that failed."
	case !next.After(d.Now):
		return "Next in a moment."
	default:
		return "Next " + whenText(next, d.Now) + "."
	}
}

// LimitText says what the source's server said about its account, "" if it
// said nothing.
func (d sourcePage) LimitText() string {
	a := d.Account
	var parts []string
	if a.MaxConnections > 0 {
		parts = append(parts, fmt.Sprintf("Its server allows %d.", a.MaxConnections))
	}
	switch {
	case a.Status == "" || d.EndsText() != "":
	case a.ExpiresAt.IsZero():
		parts = append(parts, "The subscription has no end.")
	default:
		parts = append(parts, "The subscription is good until "+a.ExpiresAt.Local().Format("2 January 2006")+".")
	}
	if len(parts) == 0 {
		return "How many can play from it at the same time."
	}
	return strings.Join(parts, " ")
}

// LimitChoices are the limits that the page offers, with the source's own.
func (d sourcePage) LimitChoices() []int {
	out := []int{1, 2, 3, 4, 5, 6, 8, 10, 15, 20}
	if n := d.MaxConnections; n > 0 && !slices.Contains(out, n) {
		out = append(out, n)
		slices.Sort(out)
	}
	return out
}

// RefreshChoices are the intervals that the page offers.
func (d sourcePage) RefreshChoices() []refreshChoice {
	return sourceForm{Settings: d.Settings()}.RefreshChoices()
}

// Origin of its address: what the page calls it, and where it points.
func (d sourcePage) AddressName() string {
	switch d.Type {
	case source.TypeXtream:
		return "Login"
	case source.TypeStalker:
		return "Portal"
	case source.TypeJellyfin, source.TypePlex:
		return "Server"
	case source.TypeFolder:
		return "Folder"
	}
	return "Address"
}

// HostText is where the source's address points.
func (d sourcePage) HostText() string {
	if name, ok := strings.CutPrefix(d.Host, "file "); ok {
		if d.Type == source.TypeFolder {
			return name
		}
		return name + ", a file on this server"
	}
	return d.Host
}

// HasCatchupZone reports whether its catch-up addresses hold a time.
func (d sourcePage) HasCatchupZone() bool {
	return d.Type == source.TypeXtream || d.Type == source.TypeM3U
}

// MoreOpen reports whether a form under More could not be saved.
func (d sourcePage) MoreOpen() bool {
	return slices.ContainsFunc([]string{"short_name", "numbers", "guide_logos", "posters", "catchup_zone", "user_agent", "public_only"}, d.Typed.Values.Has)
}

// ChooseFirst reports whether the source waits for its categories to be
// ticked: it brings only those, and none is.
func (d sourcePage) ChooseFirst() bool {
	for _, b := range d.Brings {
		if b.Kind.Kind == store.KindLive && b.OnlyTicked && b.Listed > 0 && b.Ticked == 0 {
			return true
		}
	}
	return false
}

// Busy reports whether the source or its guide is being read, so that the
// page looks again soon.
func (d sourcePage) Busy() bool {
	return d.Enabled && (d.RefreshedAt.IsZero() && !d.AddressLocked() && !d.AddressMissing() || d.Listing.Reading)
}

// Poll is how often the page looks again.
func (d sourcePage) Poll() string {
	if d.Busy() {
		return "every 3s"
	}
	return "every 30s"
}

// sourcePage reads what the page of a source shows; the store's ErrNotFound
// if there is none.
func (a *Admin) sourcePage(ctx context.Context, id int64) (sourcePage, error) {
	var d sourcePage
	all, err := a.homeSources(ctx, a.now())
	if err != nil {
		return d, err
	}
	i := slices.IndexFunc(all, func(s homeSource) bool { return s.ID == id })
	if i < 0 {
		return d, store.ErrNotFound
	}
	d.homeSource = all[i]
	d.Others = slices.ContainsFunc(all, func(s homeSource) bool { return s.ID != id && !s.LibraryOnly() })
	if d.Use, err = a.store.SourceUse(ctx, id); err != nil {
		return d, err
	}
	brings, err := a.sourceBrings(ctx, []store.Source{d.Source})
	if err != nil {
		return d, err
	}
	d.Brings = brings[id]
	if d.Posters, err = a.posterLookupOf(ctx, d.Source); err != nil {
		return d, err
	}
	if d.Ahead, err = a.libraryAheadOf(ctx, d.Source); err != nil {
		return d, err
	}
	if d.LibraryOnly() {
		return d, nil
	}
	d.NewCategory = newCategoryShown
	if d.NewCategoriesHidden {
		d.NewCategory = newCategoryHidden
	}
	choice, err := a.store.CategoryChoice(ctx, id, store.KindLive)
	if err != nil {
		return d, err
	}
	if choice.OnlyTicked && !choice.TickNew {
		d.NewCategory = newCategoryOut
	}
	fills, err := a.store.SourceGuideFills(ctx)
	if err != nil {
		return d, err
	}
	d.Listing = sourceGuideRow{sourceRow: d.sourceRow, Fill: fills[id], Reading: a.sources != nil && a.sources.GuideReading(id)}
	return d, nil
}

// showSource shows a source's page.
func (a *Admin) showSource(w http.ResponseWriter, r *http.Request, s store.AdminSession, status int, id int64, typed sourceTyped, v view) {
	d, err := a.sourcePage(r.Context(), id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		a.notFound(w, r)
		return
	case err != nil:
		a.sourcesFailed(w, r, s, err)
		return
	}
	d.Typed = typed
	v.Title, v.Data = d.Name+" · Sources", d
	a.showInSources(w, r, s, status, "source", sourcePath(id), v)
}

// sourcePageAt serves a source's page.
func (a *Admin) sourcePageAt(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		a.notFound(w, r)
		return
	}
	a.showSource(w, r, s, http.StatusOK, id, sourceTyped{}, view{})
}

// newSourceForm is the empty form for a new source.
func newSourceForm() sourceForm {
	return sourceForm{Settings: source.Settings{MaxConnections: source.DefaultMaxConnections}.WithDefaults()}
}

// showSourceForm shows the page that adds a source, or the one that changes
// what a source is and where it is read.
func (a *Admin) showSourceForm(w http.ResponseWriter, r *http.Request, s store.AdminSession, status int, form sourceForm, v view) {
	page, at := "source-new", newSourcePath
	v.Title = "Add a source"
	if form.ID != 0 {
		page, at = "source-login", sourcePath(form.ID)
		v.Title = form.Title() + " · Sources"
	}
	v.Data = form
	a.showInSources(w, r, s, status, page, at, v)
}

// SavedKind says what the saved source is.
func (f sourceForm) SavedKind() string { return kindText(f.SavedType) }

// HasMore reports whether the form says more of how the source is read than
// where.
func (f sourceForm) HasMore() bool {
	s := f.Settings
	return s.UserAgent != "" || s.CatchupZone != "" || s.PublicOnly || s.Numbers == source.NumbersProvider ||
		s.Refresh != 0 && s.Refresh != source.DefaultRefresh
}

// Title says what the form changes of a saved source.
func (f sourceForm) Title() string {
	switch f.SavedType {
	case source.TypeXtream, source.TypeStalker:
		return "Change the login of " + f.SavedName
	case source.TypeFolder:
		return "Change the folder of " + f.SavedName
	}
	return "Change the address of " + f.SavedName
}

func (a *Admin) newSourcePage(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	a.showSourceForm(w, r, s, http.StatusOK, newSourceForm(), view{})
}

// savedSourceForm is the form that changes what a source is and where it is
// read, with what is saved.
func (a *Admin) savedSourceForm(ctx context.Context, src store.Source) sourceForm {
	return sourceForm{ID: src.ID, Settings: a.savedSettings(ctx, src), SavedType: src.Type, SavedName: src.Name, Host: src.Host, Address: src.Address}
}

// savedSettings returns a source's settings as a form changes them: without
// its address, and with the user of a Jellyfin source, since "" is every
// library.
func (a *Admin) savedSettings(ctx context.Context, src store.Source) source.Settings {
	settings := src.Settings()
	if src.Type == source.TypeJellyfin {
		if saved, err := a.store.SourceSettings(ctx, src.ID); err == nil {
			settings.Username = saved.Username
		}
	}
	return settings
}

// sourceLoginPage shows the page that changes what a source is and where it
// is read.
func (a *Admin) sourceLoginPage(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	src, ok := a.pathSource(w, r)
	if ok {
		a.showSourceForm(w, r, s, http.StatusOK, a.savedSourceForm(r.Context(), src), view{})
	}
}

// pathSource returns the source that the path names, or answers that there is
// no such page.
func (a *Admin) pathSource(w http.ResponseWriter, r *http.Request) (store.Source, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		a.notFound(w, r)
		return store.Source{}, false
	}
	src, err := a.store.Source(r.Context(), id)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			a.log.Error("cannot read a source", "error", err)
		}
		a.notFound(w, r)
		return store.Source{}, false
	}
	return src, true
}

// formSettings puts what a form says over a source's settings; what the form
// has no field for stays.
func formSettings(r *http.Request, settings source.Settings) (source.Settings, error) {
	was := settings
	set := func(to *string, field string) {
		if v, ok := r.PostForm[field]; ok && len(v) > 0 {
			// Space around a pasted login is a mistake, never a part of it.
			*to = strings.TrimSpace(v[0])
		}
	}
	set(&settings.Name, "name")
	set(&settings.UserAgent, "user_agent")
	set(&settings.Numbers, "numbers")
	set(&settings.CatchupZone, "catchup_zone")
	if r.PostForm.Has("public_only") {
		settings.PublicOnly = r.PostFormValue("public_only") == "1"
	}
	if r.PostForm.Has("type") {
		set(&settings.Type, "type")
		if settings.Type == "" {
			settings.Type = source.TypeM3U
		}
		switch settings.Type {
		case source.TypeXtream:
			set(&settings.URL, "server")
			set(&settings.Username, "username")
			set(&settings.Password, "password")
		case source.TypeJellyfin:
			set(&settings.URL, "jf_server")
			set(&settings.Password, "jf_key")
			settings.Username = strings.TrimSpace(r.PostFormValue("jf_user"))
		case source.TypePlex:
			set(&settings.URL, "px_server")
			set(&settings.Password, "px_token")
		case source.TypeFolder:
			set(&settings.URL, "folder_path")
			settings.PublicOnly = false
		case source.TypeStalker:
			set(&settings.URL, "portal")
			set(&settings.Username, "portal_login")
			set(&settings.Password, "portal_password")
			d := &settings.Device
			set(&d.MAC, "mac")
			set(&d.Serial, "serial")
			set(&d.DeviceID, "device_id")
			set(&d.DeviceID2, "device_id2")
			set(&d.Signature, "signature")
			set(&d.Model, "model")
		default:
			set(&settings.URL, "url")
		}
		if settings.Type != source.TypeXtream && settings.Type != source.TypeM3U {
			settings.CatchupZone = ""
		}
	}
	limit := "max_connections"
	if !settings.HasChannels() {
		limit = "library_max_connections"
	}
	n, present, ok := formInt(r, limit)
	switch {
	case !ok:
		return settings, badEdit(http.StatusBadRequest, "bad_max_connections", "Streams at once is a whole number, 0 for no limit.")
	case present:
		settings.MaxConnections = int(n)
	case settings.HasChannels() != was.HasChannels():
		settings.MaxConnections = source.DefaultLimit(settings.Type)
	}
	secs, present, ok := formInt(r, "refresh")
	switch {
	case !ok:
		return settings, badEdit(http.StatusBadRequest, "bad_refresh", "Choose how often to read the source.")
	case present:
		settings.Refresh = time.Duration(secs) * time.Second
	}
	return settings, nil
}

// sourceMistake splits an error into what the page says of it and its
// status; the log has the rest of one that is the server's.
func (a *Admin) sourceMistake(err error, what string) (int, string) {
	var bad *editError
	if errors.As(err, &bad) {
		return bad.status, bad.text
	}
	a.log.Error("cannot change "+what, "error", err)
	return http.StatusInternalServerError, "Something went wrong; the server's log says what."
}

// sourceDone finishes a change from a source's page: the page comes back with
// what was done, or with the mistake and what was typed, beside the part that
// the form is in. A browser without htmx goes back to the page.
func (a *Admin) sourceDone(w http.ResponseWriter, r *http.Request, s store.AdminSession, id int64, part string, err error, notice string) {
	switch {
	case err != nil:
		status, text := a.sourceMistake(err, "a source")
		a.showSource(w, r, s, status, id, sourceTyped{Part: part, Values: r.PostForm}, view{Error: text})
	case r.Header.Get("HX-Request") == "true":
		a.showSource(w, r, s, http.StatusOK, id, sourceTyped{Part: part}, view{Notice: notice})
	default:
		http.Redirect(w, r, sourcePath(id), http.StatusSeeOther)
	}
}

// addSourceForm adds a source, or tests the form's settings.
func (a *Admin) addSourceForm(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	again := func(form sourceForm, err error) {
		status, text := a.sourceMistake(err, "a source")
		a.showSourceForm(w, r, s, status, form, view{Error: text})
	}
	if err := a.parseUploadForm(r, playlistFiles); err != nil {
		again(newSourceForm(), err)
		return
	}
	if !r.PostForm.Has("type") {
		r.PostForm.Set("type", source.TypeM3U)
	}
	settings, err := formSettings(r, source.Settings{})
	up, err := a.sourceUpload(r, &settings, err)
	form := sourceForm{Settings: settings, Bring: formBring(r), Upload: up}
	if err == nil && r.PostFormValue("test") != "" {
		a.testForm(w, r, s, form)
		return
	}
	onlyTicked := formBring(r) && settings.Type != source.TypeFolder
	var id int64
	if err == nil {
		id, err = a.addSource(r.Context(), settings, onlyTicked)
	}
	if err != nil {
		again(form, err)
		return
	}
	done := "Added " + settings.Name + ". Overscan is reading it now; its channels join your playlists in a moment."
	switch {
	case onlyTicked && settings.HasChannels():
		done = "Added " + settings.Name + ". Overscan is reading its categories now. Choose those that it brings once they are here."
	case onlyTicked:
		done = "Added " + settings.Name + ". Its films and series bring only the categories that you choose here."
	case !settings.HasChannels():
		done = "Added " + settings.Name + ". TVs find its films and series under Movies and Series."
	}
	movedOn(w, r, sourcePath(id))
	a.sourceDone(w, r, s, id, "", nil, done)
}

// saveSourceForm saves what a form of a source's pages says, or tests it.
func (a *Admin) saveSourceForm(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	src, ok := a.pathSource(w, r)
	if !ok {
		return
	}
	saved := a.savedSourceForm(r.Context(), src)
	if err := a.parseUploadForm(r, playlistFiles); err != nil {
		status, text := a.sourceMistake(err, "a source")
		a.showSourceForm(w, r, s, status, saved, view{Error: text})
		return
	}
	settings, err := formSettings(r, saved.Settings)
	if !r.PostForm.Has("type") {
		// A line of the source's page, which keeps the address.
		if err == nil {
			err = a.updateSource(r.Context(), src.ID, settings)
		}
		part := "how"
		if r.PostForm.Has("name") {
			part = ""
		}
		a.sourceDone(w, r, s, src.ID, part, err, "Saved "+settings.Name+".")
		return
	}
	form := saved
	form.Settings = settings
	form.Upload, err = a.sourceUpload(r, &form.Settings, err)
	if err == nil && r.PostFormValue("test") != "" {
		a.testForm(w, r, s, form)
		return
	}
	if err == nil {
		err = a.updateSource(r.Context(), src.ID, form.Settings)
	}
	if err != nil {
		status, text := a.sourceMistake(err, "a source")
		a.showSourceForm(w, r, s, status, form, view{Error: text})
		return
	}
	movedOn(w, r, sourcePath(src.ID))
	a.sourceDone(w, r, s, src.ID, "", nil, "Saved. Overscan reads "+settings.Name+" from there now.")
}

// testForm tests the form's settings and shows the form again with what the
// test found.
func (a *Admin) testForm(w http.ResponseWriter, r *http.Request, s store.AdminSession, form sourceForm) {
	settings := form.Settings
	if settings.Name == "" {
		settings.Name = "test"
	}
	t, err := a.testSource(r.Context(), form.ID, settings)
	if err != nil {
		_, form.TestErr = a.sourceMistake(err, "a source")
	} else {
		form.Tested = &t
	}
	a.showSourceForm(w, r, s, http.StatusOK, form, view{})
}

// setNewCategory sets what becomes of the categories of channels that a
// source adds later (D47, D135).
func (a *Admin) setNewCategory(ctx context.Context, src store.Source, to string) error {
	k, ok := kindOf(src, "live")
	if !ok || to != newCategoryShown && to != newCategoryHidden && to != newCategoryOut {
		return badEdit(http.StatusBadRequest, "bad_new_category", "Choose what to do with a category that is new.")
	}
	choice, err := a.store.CategoryChoice(ctx, src.ID, k.Kind)
	if err != nil {
		return err
	}
	if to != newCategoryOut {
		if choice.OnlyTicked {
			yes := true
			if _, err := a.changeCategories(ctx, src, k, apiCategoriesChange{TickNew: &yes}); err != nil {
				return err
			}
		}
		return lineupStoreError(a.store.SetNewCategoriesHidden(ctx, src.ID, to == newCategoryHidden), "source")
	}
	yes, no := true, false
	if !choice.OnlyTicked {
		// It brings every category now, and goes on with those that it has.
		counts, err := a.store.CategoryCounts(ctx)
		if err != nil {
			return err
		}
		if counts[src.ID][k.Kind].Listed == 0 {
			return badEdit(http.StatusConflict, "not_read", "%s has not been read yet, so every category of it is new. Choose this once it has been.", src.Name)
		}
		if _, err := a.store.TickAllCategories(ctx, src.ID, k.Kind, "", true, a.now()); err != nil {
			return err
		}
	}
	_, err = a.changeCategories(ctx, src, k, apiCategoriesChange{OnlyTicked: &yes, TickNew: &no})
	return err
}

// sourceAction serves the buttons and the lines of a source's page that are
// not settings of its own.
func (a *Admin) sourceAction(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	src, ok := a.pathSource(w, r)
	if !ok {
		return
	}
	ctx, id := r.Context(), src.ID
	row := sourceRow{Source: src}
	part, done := "", ""
	var err error
	switch r.PathValue("action") {
	case "refresh":
		var ch store.CatalogChanges
		if ch, err = a.refreshSource(ctx, id); err == nil {
			done = readText(src, ch)
		}
	case "on":
		err, done = a.setSourceEnabled(ctx, id, true), "Turned "+src.Name+" on. Overscan is reading it now."
	case "off":
		err, done = a.setSourceEnabled(ctx, id, false), "Turned "+src.Name+" off: TVs no longer see "+row.What()+"."
	case "delete":
		var name string
		if name, err = a.deleteSource(ctx, id); err == nil {
			a.sourceGone(w, r, s, "Deleted "+name+", with "+row.What()+".")
			return
		}
	case "guide-logos":
		how := r.PostFormValue("guide_logos")
		part = "how"
		if err = a.setSourceGuideLogos(ctx, id, how); err == nil {
			done = "Its guide's logos: " + strings.ToLower(logosText[how][:1]) + logosText[how][1:] + "."
		}
	case "short-name":
		short := strings.TrimSpace(r.PostFormValue("short_name"))
		part = "how"
		if err = a.setSourceShortName(ctx, id, short); err == nil {
			done = "Playlists that put the source before the names of its channels show " + cmp.Or(short, src.Name) + "."
		}
	case "posters":
		on := r.PostFormValue("posters") == "1"
		part = "how"
		err, done = a.setPosterLookup(ctx, id, on), "Overscan no longer looks up its missing posters in the background. Those that it found stay."
		if on {
			done = "Overscan looks up its missing posters from now on, one title at a time."
		}
	case "new-category":
		to := r.PostFormValue("new_category")
		part = "how"
		if err = a.setNewCategory(ctx, src, to); err == nil {
			done = map[string]string{newCategoryShown: "A new category joins your playlists, and shows.",
				newCategoryHidden: "A new category joins your playlists hidden.",
				newCategoryOut:    "A new category is left out until you choose it."}[to]
		}
	default:
		a.notFound(w, r)
		return
	}
	a.sourceDone(w, r, s, id, part, err, done)
}

// readText says what a read of a source found.
func readText(src store.Source, ch store.CatalogChanges) string {
	switch src.Type {
	case source.TypeJellyfin:
		return "Checked it: the server answers, and takes the API key."
	case source.TypePlex:
		return "Checked it: the server answers, and takes the token."
	case source.TypeFolder:
		return "Checked it: Overscan can read the folder."
	}
	n := ch.Added + ch.Updated
	parts := []string{count(n) + " " + plural(n, "channel")}
	for _, p := range []struct {
		n    int
		what string
	}{{ch.Added, "new"}, {ch.Missing, "gone missing"}, {ch.Purged, "removed"}, {ch.LeftOut, "left out with their categories"}} {
		if p.n > 0 {
			parts = append(parts, count(p.n)+" "+p.what)
		}
	}
	return "Read it: " + andList(parts) + "."
}

// sourceGone finishes the removal of a source: the tab's first page comes,
// with what was done.
func (a *Admin) sourceGone(w http.ResponseWriter, r *http.Request, s store.AdminSession, notice string) {
	id, err := a.firstSource(r.Context())
	switch {
	case err != nil:
		a.sourcesFailed(w, r, s, err)
	case r.Header.Get("HX-Request") != "true":
		http.Redirect(w, r, "/admin/sources", http.StatusSeeOther)
	case id == 0:
		movedOn(w, r, newSourcePath)
		a.showSourceForm(w, r, s, http.StatusOK, newSourceForm(), view{Notice: notice})
	default:
		movedOn(w, r, sourcePath(id))
		a.showSource(w, r, s, http.StatusOK, id, sourceTyped{}, view{Notice: notice})
	}
}
