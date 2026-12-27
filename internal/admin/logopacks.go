// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"overscan.gureet.ca/internal/logopack"
	"overscan.gureet.ca/internal/store"
)

// The Logos page (D184): which of a channel's logos comes first, its
// source's, its guide's or a logo pack's, and the packs, ZIP files of logos
// that the administrator uploads.

// LogoPacks matches the channels with the logo packs, and finds the logos to
// choose by hand from them; what logopack.Keeper does.
type LogoPacks interface {
	// Match matches the channels with the packs now.
	Match(ctx context.Context) error
	// Suggest returns the logos whose names are close to each channel's, by
	// its ID, and Search those whose names hold a text, those of a country
	// first, and whether there are more.
	Suggest(ctx context.Context, channels []store.LogoCandidate, limit int) (map[int64][]logopack.Choice, error)
	Search(ctx context.Context, text, place string, limit int) ([]logopack.Choice, bool, error)
	// Choice returns the logo at an address, or logopack.ErrGone, and Find
	// the addresses of those of the pack of a name, by their paths there.
	Choice(ctx context.Context, address string) (logopack.Choice, error)
	Find(ctx context.Context, pack string, paths []string) (map[string]string, error)
}

// LogoPictures gives the files of logos, scaled as devices are given them;
// what artwork.Cache does.
type LogoPictures interface {
	Logo(ctx context.Context, address, userAgent string) (file, contentType string, err error)
}

// UseLogoPacks gives the admin what matches the channels with the packs, and
// what shows the packs' logos.
func (a *Admin) UseLogoPacks(p LogoPacks, pictures LogoPictures) { a.packs, a.pictures = p, pictures }

// UseChannelLogos gives the admin what serves the channels' logos, for its
// pages; what artwork.ChannelLogos does.
func (a *Admin) UseChannelLogos(serve http.HandlerFunc) { a.channelLogos = serve }

// channelLogo serves a channel's logo, whether or not devices see it.
func (a *Admin) channelLogo(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	if a.channelLogos == nil {
		http.NotFound(w, r)
		return
	}
	a.channelLogos(w, r)
}

// UseTitlePosters gives the admin what serves the posters of films and
// series, for its pages; what artwork.TitlePosters does.
func (a *Admin) UseTitlePosters(serve http.HandlerFunc) { a.titlePosters = serve }

// titlePoster serves a title's poster, whether or not devices see it.
func (a *Admin) titlePoster(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	if a.titlePosters == nil {
		http.NotFound(w, r)
		return
	}
	a.titlePosters(w, r)
}

// packPath returns the path of a pack's file, which the store keeps as its
// place in the folder of packs.
func (a *Admin) packPath(file string) string {
	return filepath.Join(a.uploads, LogoPacksFolder, filepath.FromSlash(file))
}

// packError turns the store's errors about a pack into mistakes that the
// request can put right.
func packError(err error) error {
	switch {
	case errors.Is(err, store.ErrPackName):
		return badEdit(http.StatusBadRequest, "bad_name", "A pack's name has 1 to %d characters.", store.MaxPackName)
	case errors.Is(err, store.ErrPackExists):
		return badEdit(http.StatusConflict, "name_taken", "Another pack has that name.")
	case errors.Is(err, store.ErrTooManyPacks):
		return badEdit(http.StatusConflict, "too_many", "A server keeps at most %d logo packs.", store.MaxLogoPacks)
	case errors.Is(err, store.ErrNotFound):
		return badEdit(http.StatusNotFound, "not_found", "There is no such logo pack.")
	}
	return err
}

// packFileError says why an uploaded file is no logo pack.
func packFileError(err error) error {
	switch {
	case errors.Is(err, logopack.ErrTooMany):
		return badEdit(http.StatusBadRequest, "too_many_files", "This ZIP file holds more files than Overscan reads: a logo pack has at most %s pictures.",
			count(logopack.MaxPictures))
	case errors.Is(err, logopack.ErrNoPictures):
		return badEdit(http.StatusBadRequest, "no_pictures", "This ZIP file holds no logos that Overscan can use. They are PNG, JPEG, GIF or WebP files, not SVG.")
	case errors.Is(err, logopack.ErrNotZIP):
		return badEdit(http.StatusBadRequest, "not_this_kind", "This ZIP file cannot be read. It may be damaged: make it again, or download it again.")
	}
	return err
}

// matchPacks matches the channels with the packs after a change to them. A
// failure is only logged, since the change is saved and the next match
// makes up for it.
func (a *Admin) matchPacks(ctx context.Context) {
	if a.packs == nil {
		return
	}
	// The change is saved, so its matches follow even if the browser left.
	if err := a.packs.Match(context.WithoutCancel(ctx)); err != nil {
		a.log.Error("cannot match the channels with the logo packs", "error", err)
	}
}

// logoSourceHint says which logos can come first.
const logoSourceHint = "logo_source is provider, guide or pack."

func checkLogoSource(v string) error {
	if !store.ValidLogoSource(v) {
		return badEdit(http.StatusBadRequest, "bad_json", logoSourceHint)
	}
	return nil
}

// setLogoSource sets which logos come first.
func (a *Admin) setLogoSource(ctx context.Context, v string) error {
	if err := checkLogoSource(v); err != nil {
		return err
	}
	if err := a.store.SetLogoSource(ctx, v); err != nil {
		return err
	}
	a.log.Info("which logos come first set in the admin", "first", v)
	a.matchPacks(ctx) // the logos to check are others now
	return nil
}

// setLogoPlaceholders sets whether a provider's logo that many of its channels
// share is taken for a placeholder (D185).
func (a *Admin) setLogoPlaceholders(ctx context.Context, on bool) error {
	if err := a.store.SetLogoPlaceholders(ctx, on); err != nil {
		return err
	}
	a.log.Info("shared logos as placeholders set in the admin", "on", on)
	return nil
}

// readPack lists what an uploaded pack holds, as the store keeps it.
func readPack(u upload) (store.LogoPackFile, error) {
	p, err := logopack.Open(u.Path)
	if err != nil {
		return store.LogoPackFile{}, packFileError(err)
	}
	defer p.Close()
	return store.LogoPackFile{File: path.Join(u.Token, u.Name), Bytes: u.Size, Pictures: len(p.Pictures), SVG: p.SVG, Large: p.Large,
		Unread: p.Unread, Countries: logopack.Places(p.Pictures)}, nil
}

// addPack adds an uploaded pack.
func (a *Admin) addPack(ctx context.Context, name string, u upload) (store.LogoPack, error) {
	f, err := readPack(u)
	if err != nil {
		return store.LogoPack{}, err
	}
	id, err := a.store.AddLogoPack(ctx, name, f, a.now())
	if err != nil {
		return store.LogoPack{}, packError(err)
	}
	a.log.Info("logo pack added in the admin", "pack", name, "pictures", f.Pictures)
	a.matchPacks(ctx)
	return a.store.LogoPack(ctx, id)
}

// packChange is a change to a pack. What is nil stays as it is.
type packChange struct {
	Name      *string   `json:"name"`
	Enabled   *bool     `json:"enabled"`
	Position  *int      `json:"position"`
	Countries *[]string `json:"countries"` // those ticked, by their codes
	upload    *upload   // a new file
}

// changePack changes a pack, and matches the channels again. Every part is
// checked before the first is saved, but for a name that another pack has,
// which is saved first.
func (a *Admin) changePack(ctx context.Context, id int64, c packChange) (store.LogoPack, error) {
	before, err := a.store.LogoPack(ctx, id)
	if err != nil {
		return store.LogoPack{}, packError(err)
	}
	if c.Position != nil && *c.Position < 1 {
		return before, badEdit(http.StatusBadRequest, "bad_position", "Positions count from 1, the first pack's.")
	}
	var codes []string
	if c.Countries != nil {
		for _, code := range *c.Countries {
			code = strings.ToLower(code)
			if !logopack.ValidCountry(code) {
				return before, badEdit(http.StatusBadRequest, "bad_countries", "%q is not the two-letter code of a country.", code)
			}
			codes = append(codes, code)
		}
	}
	var file store.LogoPackFile
	if c.upload != nil {
		if file, err = readPack(*c.upload); err != nil {
			return before, err
		}
	}
	name := before.Name
	if c.Name != nil {
		if name, err = store.CheckPackName(*c.Name); err == nil && name != before.Name {
			err = a.store.RenameLogoPack(ctx, id, name)
		}
	}
	if err == nil && c.upload != nil && file.File != before.File {
		if err = a.store.ReplaceLogoPack(ctx, id, file, a.now()); err == nil {
			a.dropUpload(ctx, packFiles, a.packPath(before.File))
		}
	}
	if err == nil && c.Enabled != nil {
		err = a.store.SetLogoPackEnabled(ctx, id, *c.Enabled)
	}
	if err == nil && c.Countries != nil {
		err = a.store.TickPackCountries(ctx, id, codes)
	}
	if err == nil && c.Position != nil {
		err = a.store.MoveLogoPack(ctx, id, *c.Position)
	}
	if err != nil {
		return before, packError(err)
	}
	a.log.Info("logo pack changed in the admin", "pack", name, "new_file", c.upload != nil)
	a.matchPacks(ctx)
	return a.store.LogoPack(ctx, id)
}

// deletePack removes a pack and its file.
func (a *Admin) deletePack(ctx context.Context, id int64) (string, error) {
	p, err := a.store.LogoPack(ctx, id)
	if err == nil {
		err = a.store.DeleteLogoPack(ctx, id, a.now())
	}
	if err != nil {
		return "", packError(err)
	}
	a.dropUpload(ctx, packFiles, a.packPath(p.File))
	a.log.Info("logo pack removed in the admin", "pack", p.Name)
	a.matchPacks(ctx)
	return p.Name, nil
}

// packGone reports whether a pack's file is no longer in the data
// directory, as after a restore of the database alone.
func (a *Admin) packGone(p store.LogoPack) bool {
	info, err := os.Stat(a.packPath(p.File))
	return err != nil || !info.Mode().IsRegular()
}

// The API.

// apiPack is a logo pack as the API describes it.
type apiPack struct {
	ID         int64            `json:"id"`
	Name       string           `json:"name"`
	File       string           `json:"file"` // its name as it was uploaded
	FileGone   bool             `json:"file_gone"`
	Bytes      int64            `json:"bytes"`
	Enabled    bool             `json:"enabled"`
	Position   int              `json:"position"`
	AddedAt    time.Time        `json:"added_at"`
	ReplacedAt *time.Time       `json:"replaced_at"`
	Pictures   int              `json:"pictures"`
	LeftOut    apiPackLeftOut   `json:"left_out"`
	Matches    apiPackMatches   `json:"matches"`
	Countries  []apiPackCountry `json:"countries"`
}

type apiPackLeftOut struct {
	SVG    int `json:"svg"`
	Large  int `json:"large"`
	Unread int `json:"unread"`
}

type apiPackMatches struct {
	ByID        int `json:"by_guide_id"`
	ByName      int `json:"by_name_and_country"`
	ByNameAlone int `json:"by_name_alone"`
	ByHand      int `json:"by_hand"`
}

type apiPackCountry struct {
	Code     string `json:"code"`
	Name     string `json:"name"`
	Pictures int    `json:"pictures"`
	Ticked   bool   `json:"ticked"`
	Fits     int    `json:"fits"`
}

func (a *Admin) packBody(p store.LogoPack) apiPack {
	out := apiPack{ID: p.ID, Name: p.Name, File: path.Base(p.File), FileGone: a.packGone(p), Bytes: p.Bytes, Enabled: p.Enabled,
		Position: p.Position, AddedAt: p.AddedAt, Pictures: p.Pictures, LeftOut: apiPackLeftOut{p.SVG, p.Large, p.Unread},
		Matches: apiPackMatches{p.ByID, p.ByName, p.ByNameAlone, p.Picks}, Countries: []apiPackCountry{}}
	if !p.ReplacedAt.IsZero() {
		out.ReplacedAt = &p.ReplacedAt
	}
	for _, c := range p.Places {
		out.Countries = append(out.Countries, apiPackCountry{c.Code, logopack.CountryName(c.Code), c.Pictures, c.Ticked, c.Fits})
	}
	return out
}

func (a *Admin) apiLogoPacks(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	packs, err := a.store.LogoPacks(r.Context())
	if a.editAnswer(w, err) {
		return
	}
	out := make([]apiPack, len(packs))
	for i, p := range packs {
		out[i] = a.packBody(p)
	}
	writeJSON(w, http.StatusOK, struct {
		Packs []apiPack `json:"packs"`
	}{out})
}

func (a *Admin) apiLogoPack(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	id, err := pathID(r)
	if a.editAnswer(w, err) {
		return
	}
	p, err := a.store.LogoPack(r.Context(), id)
	if a.editAnswer(w, packError(err)) {
		return
	}
	writeJSON(w, http.StatusOK, a.packBody(p))
}

func (a *Admin) apiChangeLogoPack(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	id, err := pathID(r)
	if a.editAnswer(w, err) {
		return
	}
	var body packChange
	if !readJSON(w, r, &body) {
		return
	}
	if body == (packChange{}) {
		apiError(w, http.StatusBadRequest, "bad_json", "Say what to change.")
		return
	}
	p, err := a.changePack(r.Context(), id, body)
	if a.editAnswer(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, a.packBody(p))
}

func (a *Admin) apiDeleteLogoPack(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	id, err := pathID(r)
	if a.editAnswer(w, err) {
		return
	}
	if _, err := a.deletePack(r.Context(), id); a.editAnswer(w, err) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// The page.

// logoChoice is a choice of which logos come first, as the page shows it.
type logoChoice struct {
	Value, Label string
	Order        string // what is tried, in order
	Chosen       bool
}

func logoChoices(chosen string) []logoChoice {
	out := []logoChoice{
		{Value: store.LogosFromSource, Label: "The provider's", Order: "The provider's, then the guide's, then a pack's"},
		{Value: store.LogosFromGuide, Label: "A guide's", Order: "The guide's, then the provider's, then a pack's"},
		{Value: store.LogosFromPack, Label: "A pack's", Order: "A pack's, then the provider's, then the guide's"},
	}
	for i := range out {
		out[i].Chosen = out[i].Value == chosen
	}
	return out
}

// logoGuide is a guide whose icons can be logos, as the page lists it.
type logoGuide struct {
	Name, Text string
	URL        string // where its use is changed
}

// packForm is what the form that adds a pack shows.
type packForm struct {
	Name   string
	First  string // which logos come first once it is added
	Upload *upload
	Full   bool // there are as many packs as there can be
}

// Choices are the choices of which logos come first, for a new pack's form.
func (f packForm) Choices() []logoChoice { return logoChoices(f.First) }

// packRow is a pack on the page.
type packRow struct {
	store.LogoPack
	Now   time.Time
	Count int // how many packs there are
	Shown int // the channels that show a logo of it
	Gone  bool
}

// First and Last report whether the pack is first or last in order.
func (r packRow) First() bool { return r.Position <= 1 }

// Last: see First.
func (r packRow) Last() bool { return r.Position >= r.Count }

// MatchesLine says which channels the pack has a logo for, and how they
// were found.
func (r packRow) MatchesLine() string {
	switch n := r.Matched(); {
	case !r.Enabled:
		return "None while it is off"
	case r.Gone:
		return "None: its file is gone"
	case n == 0:
		return "None of your channels"
	default:
		var ways []string
		for _, w := range []struct {
			n   int
			how string
		}{{r.ByID, "by guide ID"}, {r.ByName, "by name and country"}, {r.ByNameAlone, "by name alone"}} {
			if w.n == n {
				return fmt.Sprintf("%s %s, %s", count(n), plural(n, "channel"), w.how)
			}
			if w.n > 0 {
				ways = append(ways, count(w.n)+" "+w.how)
			}
		}
		return fmt.Sprintf("%s %s: %s", count(n), plural(n, "channel"), andList(ways))
	}
}

// ShownLine says how many channels show the pack's logos now.
func (r packRow) ShownLine() string {
	if r.Shown == 0 {
		return "No channel"
	}
	return fmt.Sprintf("%s %s", count(r.Shown), plural(r.Shown, "channel"))
}

// HoldsLine says what the pack holds.
func (r packRow) HoldsLine() string {
	return fmt.Sprintf("%s %s, %s", count(r.Pictures), plural(r.Pictures, "logo"), upload{Size: r.Bytes}.SizeText())
}

// LeftOutLine says which of the pack's pictures cannot be logos, "" if none
// was left out.
func (r packRow) LeftOutLine() string {
	var out []string
	for _, l := range []struct {
		n   int
		why string
	}{{r.SVG, "SVG"}, {r.Large, "too large"}, {r.Unread, "locked or unreadable"}} {
		if l.n > 0 {
			out = append(out, count(l.n)+" "+l.why)
		}
	}
	return andList(out)
}

// FileName is the name of the pack's file as it was uploaded.
func (r packRow) FileName() string { return path.Base(r.File) }

// packPlace is a country of a pack, as its ticks show it.
type packPlace struct {
	store.PackCountry
	Name string
}

// Countries are the pack's countries: those ticked first, then those in
// which most channels would find a logo, then by name.
func (r packRow) Countries() []packPlace {
	out := make([]packPlace, len(r.Places))
	for i, c := range r.Places {
		out[i] = packPlace{c, logopack.CountryName(c.Code)}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Ticked != b.Ticked {
			return a.Ticked
		}
		if a.Fits != b.Fits {
			return a.Fits > b.Fits
		}
		return a.Name < b.Name
	})
	return out
}

// TickedLine names the countries ticked.
func (r packRow) TickedLine() string {
	var names []string
	for _, c := range r.Countries() {
		if c.Ticked {
			names = append(names, c.Name)
		}
	}
	switch {
	case len(names) == 0:
		return "None ticked"
	case len(names) > 3:
		return fmt.Sprintf("%s and %d more ticked", strings.Join(names[:2], ", "), len(names)-2)
	}
	return andList(names) + " ticked"
}

// Fitting says what ticking a country would bring, "" for nothing.
func (r packRow) Fitting() string {
	most := store.PackCountry{}
	for _, c := range r.Places {
		if !c.Ticked && c.Fits > most.Fits {
			most = c
		}
	}
	if most.Fits == 0 || !r.Enabled {
		return ""
	}
	return fmt.Sprintf("%s more %s would find a logo if you ticked %s: nothing says which country %s from.",
		count(most.Fits), plural(most.Fits, "channel"), logopack.CountryName(most.Code), map[bool]string{true: "it is", false: "they are"}[most.Fits == 1])
}

// DeleteQuestion asks whether to remove the pack, and says what that does.
func (r packRow) DeleteQuestion() string {
	q := "Delete " + r.Name + " and its file?"
	switch r.Shown {
	case 0:
		return q + " No channel shows a logo from it now."
	case 1:
		q += " 1 channel shows a logo from it now, and will take the next logo that it has, or show its name."
	default:
		q += fmt.Sprintf(" %s channels show a logo from it now, and will take the next logo that they have, or show their names.", count(r.Shown))
	}
	if r.Picks > 0 {
		q += fmt.Sprintf(" You chose %s of them by hand.", count(min(r.Picks, r.Shown)))
	}
	return q
}

// logosData is what the page shows.
type logosData struct {
	Choice string
	// Placeholders says that a provider's logo that many of its channels
	// share comes last, and Shared how many channels have such a logo.
	Placeholders bool
	Shared       int
	Use          store.LogoUse
	Lineups      int // how many there are, whose channels Use counts together
	Guides       []logoGuide
	Packs        []packRow
	Typed        sourceTyped
}

// Choices are the choices of which logos come first.
func (d logosData) Choices() []logoChoice { return logoChoices(d.Choice) }

// logoCount is how many channels have their logo from somewhere.
type logoCount struct {
	From string
	N    int
	None bool   // they have none, and show their names
	Link string // where to see them, "" for the channels alone
}

// Counts are where the logos of the channels that devices see come from.
func (d logosData) Counts() []logoCount {
	from := d.Use.From
	var out []logoCount
	for _, c := range []logoCount{{From: "Their source", N: from[store.LogoFromSource]}, {From: "A guide", N: from[store.LogoFromGuide]},
		{From: "A pack", N: from[store.LogoFromPack]}, {From: "A rule", N: from[store.LogoFromRule]},
		{From: "Chosen by hand", N: from[store.LogoFromHand], Link: allLogosPath + "/channels?show=" + store.ShowByHand},
		{From: "Nothing", N: from[store.LogoFromNothing], None: true, Link: allLogosPath + "/channels?show=" + store.ShowWithoutLogo}} {
		if c.N > 0 {
			out = append(out, c)
		}
	}
	return out
}

// SharedLine says how many channels have a logo that many share.
func (d logosData) SharedLine() string {
	if d.Shared == 0 {
		return fmt.Sprintf("No provider of yours gives %d channels the same logo now.", store.SharedPicture)
	}
	return fmt.Sprintf("%s of your providers' channels have such a logo now.", count(d.Shared))
}

func (a *Admin) logosData(ctx context.Context) (logosData, error) {
	var d logosData
	var err error
	if d.Choice, err = a.store.LogoSource(ctx); err != nil {
		return d, err
	}
	if d.Placeholders, err = a.store.LogoPlaceholders(ctx); err != nil {
		return d, err
	}
	if d.Shared, err = a.store.SharedLogos(ctx); err != nil {
		return d, err
	}
	if d.Packs, d.Use, err = a.packRows(ctx); err != nil {
		return d, err
	}
	lineups, err := a.store.Lineups(ctx)
	if err != nil {
		return d, err
	}
	d.Lineups = len(lineups)
	srcs, err := a.store.Sources(ctx)
	if err != nil {
		return d, err
	}
	for _, s := range srcs {
		if row := (sourceGuideRow{sourceRow: sourceRow{Source: s}}); s.Enabled && s.Settings().HasChannels() && row.HasGuide() {
			d.Guides = append(d.Guides, logoGuide{Name: s.Name + "'s own guide", Text: logosText[s.GuideLogos],
				URL: sourcePath(s.ID) + "#more-about"})
		}
	}
	guides, err := a.store.Guides(ctx)
	if err != nil {
		return d, err
	}
	for _, g := range guides {
		if g.Enabled {
			d.Guides = append(d.Guides, logoGuide{Name: g.Name, Text: logosText[g.Logos], URL: guidePath(g.ID)})
		}
	}
	return d, nil
}

// packRows returns the packs, in order, and where the channels' logos come
// from.
func (a *Admin) packRows(ctx context.Context) ([]packRow, store.LogoUse, error) {
	use, err := a.store.LogoUse(ctx)
	if err != nil {
		return nil, use, err
	}
	packs, err := a.store.LogoPacks(ctx)
	if err != nil {
		return nil, use, err
	}
	out := make([]packRow, len(packs))
	for i, p := range packs {
		out[i] = packRow{LogoPack: p, Now: a.now(), Count: len(packs), Shown: use.Pack[p.ID], Gone: a.packGone(p)}
	}
	return out, use, nil
}

// showLogos shows the page of every channel's logo.
func (a *Admin) showLogos(w http.ResponseWriter, r *http.Request, s store.AdminSession, status int, part string, v view) {
	d, err := a.logosData(r.Context())
	if err != nil {
		a.sourcesFailed(w, r, s, err)
		return
	}
	d.Typed.Part = part
	v.Title, v.Data = "Every channel's logo · Sources", d
	a.showInSources(w, r, s, status, "logos", allLogosPath, v)
}

func (a *Admin) logosPage(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	a.showLogos(w, r, s, http.StatusOK, "", view{})
}

// packPage is what a pack's own page shows.
type packPage struct {
	packRow
	Wins   string // which logos come first
	Upload *upload
	Typed  sourceTyped
}

// WinsText says which logo a channel shows that has several.
func (d packPage) WinsText() string {
	for _, c := range logoChoices(d.Wins) {
		if c.Chosen {
			return c.Order + "."
		}
	}
	return ""
}

// AboutText says what the pack is and since when.
func (d packPage) AboutText() string {
	at, came := d.AddedAt, "added "
	if !d.ReplacedAt.IsZero() {
		at, came = d.ReplacedAt, "replaced "
	}
	text := fmt.Sprintf("A ZIP of %s %s, %s%s.", count(d.Pictures), plural(d.Pictures, "picture"), came, whenText(at, d.Now))
	switch {
	case d.Gone:
		return text + " Its file is no longer here."
	case !d.Enabled:
		return text + " It is off, so no channel takes a logo from it."
	}
	return text
}

// PlaceText says what the pack's place among the packs does.
func (d packPage) PlaceText() string {
	place := ordinal(d.Position)
	switch {
	case d.First():
		return fmt.Sprintf("The first of %d. Where two of them have a logo for a channel, this one's shows.", d.Count)
	case d.Last():
		place = "last"
	}
	return fmt.Sprintf("The %s of %d. Where two of them have a logo for a channel, the first one's shows.", place, d.Count)
}

// showPack shows a pack's own page.
func (a *Admin) showPack(w http.ResponseWriter, r *http.Request, s store.AdminSession, status int, id int64, d packPage, v view) {
	rows, _, err := a.packRows(r.Context())
	if err == nil {
		d.Wins, err = a.store.LogoSource(r.Context())
	}
	if err != nil {
		a.sourcesFailed(w, r, s, err)
		return
	}
	i := slices.IndexFunc(rows, func(p packRow) bool { return p.ID == id })
	if i < 0 {
		a.notFound(w, r)
		return
	}
	d.packRow = rows[i]
	v.Title, v.Data = d.Name+" · Sources", d
	a.showInSources(w, r, s, status, "pack", logoPackPath(id), v)
}

// packPageAt serves a pack's own page.
func (a *Admin) packPageAt(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	if p, ok := a.pagePack(w, r); ok {
		a.showPack(w, r, s, http.StatusOK, p.ID, packPage{}, view{})
	}
}

// showPackForm shows the page that adds a pack.
func (a *Admin) showPackForm(w http.ResponseWriter, r *http.Request, s store.AdminSession, status int, form packForm, v view) {
	packs, err := a.store.LogoPacks(r.Context())
	if err == nil && form.First == "" {
		// The first pack is there to be seen; a later one keeps the choice.
		form.First = store.LogosFromPack
		if len(packs) > 0 {
			form.First, err = a.store.LogoSource(r.Context())
		}
	}
	if err != nil {
		a.sourcesFailed(w, r, s, err)
		return
	}
	form.Full = len(packs) >= store.MaxLogoPacks
	v.Title, v.Data = "Add logos", form
	a.showInSources(w, r, s, status, "pack-new", newPackPath, v)
}

func (a *Admin) newPackPage(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	a.showPackForm(w, r, s, http.StatusOK, packForm{}, view{})
}

// pagePack returns the pack that a page's path names, or answers that there
// is no such page.
func (a *Admin) pagePack(w http.ResponseWriter, r *http.Request) (store.LogoPack, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		a.notFound(w, r)
		return store.LogoPack{}, false
	}
	p, err := a.store.LogoPack(r.Context(), id)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			a.log.Error("cannot read a logo pack", "error", err)
		}
		a.notFound(w, r)
		return store.LogoPack{}, false
	}
	return p, true
}

// packDone finishes a change from a pack's page, as sourceDone does.
func (a *Admin) packDone(w http.ResponseWriter, r *http.Request, s store.AdminSession, id int64, d packPage, err error, notice string) {
	switch {
	case err != nil:
		status, text := a.sourceMistake(err, "a logo pack")
		d.Typed.Values = r.PostForm
		a.showPack(w, r, s, status, id, d, view{Error: text})
	case r.Header.Get("HX-Request") == "true":
		a.showPack(w, r, s, http.StatusOK, id, packPage{Typed: sourceTyped{Part: d.Typed.Part}}, view{Notice: notice})
	default:
		http.Redirect(w, r, logoPackPath(id), http.StatusSeeOther)
	}
}

// logoSourceForm sets which logos come first, or whether those that many
// channels share come last.
func (a *Admin) logoSourceForm(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	var err error
	done := "Saved."
	if v := r.PostFormValue("first"); r.PostForm.Has("first") {
		if err = checkLogoSource(v); err != nil {
			err = badEdit(http.StatusBadRequest, "bad_logo_source", "Choose which logos come first.")
		} else {
			err, done = a.setLogoSource(r.Context(), v), firstText[v]
		}
	}
	if err == nil && r.PostForm.Has("placeholders") {
		on := r.PostFormValue("placeholders") == "1"
		err, done = a.setLogoPlaceholders(r.Context(), on), "A logo that many channels share stays."
		if on {
			done = "A logo that many channels share gives way to any other."
		}
	}
	a.logosDone(w, r, s, "all", err, done)
}

// logosDone finishes a change with the page of every channel's logo, as
// sourceDone does.
func (a *Admin) logosDone(w http.ResponseWriter, r *http.Request, s store.AdminSession, part string, err error, notice string) {
	switch {
	case err != nil:
		status, text := a.sourceMistake(err, "the logos")
		a.showLogos(w, r, s, status, part, view{Error: text})
	case r.Header.Get("HX-Request") == "true":
		a.showLogos(w, r, s, http.StatusOK, part, view{Notice: notice})
	default:
		http.Redirect(w, r, allLogosPath, http.StatusSeeOther)
	}
}

// firstText says what a choice of the logos that come first does.
var firstText = map[string]string{
	store.LogosFromSource: "Channels show their provider's logos where those load.",
	store.LogosFromGuide:  "Channels show their guide's logos where those load.",
	store.LogosFromPack:   "Channels show a pack's logos where one has theirs.",
}

// addPackForm adds a pack that the form uploads.
func (a *Admin) addPackForm(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	err := a.parseUploadForm(r, packFiles)
	var form packForm
	if err == nil {
		form = packForm{Name: strings.TrimSpace(r.PostFormValue("name")), First: r.PostFormValue("first")}
		form.Upload, _, err = a.formUpload(r, packFiles)
	}
	if err == nil && form.Upload == nil {
		err = badEdit(http.StatusBadRequest, "no_file", "Choose the pack's ZIP file.")
	}
	if err == nil && !store.ValidLogoSource(form.First) {
		form.First, err = "", badEdit(http.StatusBadRequest, "bad_logo_source", "Choose which logos come first.")
	}
	var p store.LogoPack
	if err == nil {
		p, err = a.addPack(r.Context(), cmp.Or(form.Name, packName(form.Upload.Name)), *form.Upload)
	}
	if err == nil {
		if now, serr := a.store.LogoSource(r.Context()); serr != nil || now != form.First {
			err = a.setLogoSource(r.Context(), form.First)
		}
	}
	if err != nil {
		a.dropRefused(r.Context(), &form.Upload, err)
		status, text := a.sourceMistake(err, "a logo pack")
		a.showPackForm(w, r, s, status, form, view{Error: text})
		return
	}
	movedOn(w, r, logoPackPath(p.ID))
	a.packDone(w, r, s, p.ID, packPage{}, nil,
		fmt.Sprintf("Added %s: it has a logo for %s of your channels.", p.Name, count(p.Matched())))
}

// dropRefused takes the uploaded file away when it is what err refuses,
// since sending it again would not help.
func (a *Admin) dropRefused(ctx context.Context, up **upload, err error) {
	var bad *editError
	if *up != nil && errors.As(err, &bad) && slices.Contains([]string{"too_many_files", "no_pictures", "not_this_kind"}, bad.code) {
		a.dropUpload(ctx, packFiles, (*up).Path)
		*up = nil
	}
}

// packName makes a pack's name of its file's.
func packName(file string) string {
	name := strings.TrimSpace(strings.ReplaceAll(strings.TrimSuffix(file, path.Ext(file)), "_", " "))
	if r := []rune(name); len(r) > store.MaxPackName {
		name = string(r[:store.MaxPackName])
	}
	if name == "" {
		return "Logos"
	}
	return name
}

// savePackForm renames a pack, or puts a newer file in it.
func (a *Admin) savePackForm(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	p, ok := a.pagePack(w, r)
	if !ok {
		return
	}
	var d packPage
	if err := a.parseUploadForm(r, packFiles); err != nil {
		a.packDone(w, r, s, p.ID, d, err, "")
		return
	}
	var c packChange
	if name := strings.TrimSpace(r.PostFormValue("name")); r.PostForm.Has("name") {
		c.Name = &name
	}
	picks := p.Picks
	var err error
	d.Upload, _, err = a.formUpload(r, packFiles)
	if err == nil && d.Upload == nil && c.Name == nil {
		err = badEdit(http.StatusBadRequest, "no_file", "Choose the pack's ZIP file.")
	}
	if c.upload = d.Upload; err == nil {
		p, err = a.changePack(r.Context(), p.ID, c)
	}
	a.dropRefused(r.Context(), &d.Upload, err)
	done := "Saved " + p.Name + "."
	if d.Upload != nil {
		done = fmt.Sprintf("Put the newer file in: it holds %s %s, and has one for %s of your channels.", count(p.Pictures), plural(p.Pictures, "logo"), count(p.Matched()))
		if lost := picks - p.Picks; lost > 0 {
			done += fmt.Sprintf(" It lacks the logos that you chose by hand for %s %s, which find theirs by themselves again.", count(lost), plural(lost, "channel"))
		}
	}
	a.packDone(w, r, s, p.ID, d, err, done)
}

// packAction serves the buttons of a pack's page and its countries' ticks.
func (a *Admin) packAction(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	p, ok := a.pagePack(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	yes, no := true, false
	var c packChange
	var d packPage
	var done string
	switch r.PathValue("action") {
	case "on":
		c.Enabled, done = &yes, "Turned "+p.Name+" on."
	case "off":
		c.Enabled, done = &no, "Turned "+p.Name+" off: its channels take the next logo that they have."
		if p.Picks > 0 {
			done += " The logos that you chose from it by hand stay."
		}
	case "up":
		to := max(p.Position-1, 1)
		d.Typed.Part = "does"
		c.Position, done = &to, "Moved "+p.Name+" up."
	case "down":
		to := p.Position + 1
		d.Typed.Part = "does"
		c.Position, done = &to, "Moved "+p.Name+" down."
	case "countries":
		_ = r.ParseForm()
		ticked := r.PostForm["country"]
		if ticked == nil {
			ticked = []string{}
		}
		d.Typed.Part = "does"
		c.Countries = &ticked
	case "delete":
		name, err := a.deletePack(ctx, p.ID)
		if err != nil {
			a.packDone(w, r, s, p.ID, d, err, "")
			return
		}
		movedOn(w, r, allLogosPath)
		a.logosDone(w, r, s, "", nil, "Deleted "+name+".")
		return
	default:
		a.notFound(w, r)
		return
	}
	changed, err := a.changePack(ctx, p.ID, c)
	if err == nil && c.Countries != nil {
		done = fmt.Sprintf("Saved. It has a logo for %s of your channels, %s of them by their names alone.", count(changed.Matched()), count(changed.ByNameAlone))
	}
	a.packDone(w, r, s, p.ID, d, err, done)
}
