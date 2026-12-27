// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"

	"overscan.gureet.ca/internal/artwork"
	"overscan.gureet.ca/internal/logopack"
	"overscan.gureet.ca/internal/store"
)

// Channels' logos chosen by hand from the packs (D185): the list of channels
// and where their logos come from, and the page where one is chosen, for a
// channel in a lineup or for one of the household's own.

// shownLogos is how many close names the list offers for a channel.
const shownLogos = 3

// packLogo returns the logo of a pack at an address, or the mistake to put
// right if no pack has it.
func (a *Admin) packLogo(ctx context.Context, address string) (logopack.Choice, error) {
	if a.packs == nil {
		return logopack.Choice{}, badEdit(http.StatusBadRequest, "bad_logo", "This server has no logo packs.")
	}
	c, err := a.packs.Choice(ctx, address)
	if errors.Is(err, logopack.ErrGone) {
		err = badEdit(http.StatusBadRequest, "bad_logo", "No logo pack has that logo now. Choose another.")
	}
	return c, err
}

// packPicture serves a logo of a pack, as devices would be given it, for the
// pages that offer it.
func (a *Admin) packPicture(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	address := r.URL.Query().Get("logo")
	if a.pictures == nil || !store.IsPackPicture(address) { // Overscan fetches nothing for this page
		http.NotFound(w, r)
		return
	}
	file, contentType, err := a.pictures.Logo(r.Context(), address, "")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	artwork.ServeFile(w, r, file, contentType)
}

// packPictureURL is where packPicture serves a logo.
func packPictureURL(address string) string {
	return "/admin/logos/picture?" + url.Values{"logo": {address}}.Encode()
}

// logoRow is a logo of a pack to choose, as a page shows it.
type logoRow struct {
	logopack.Choice
	Current bool // the channel has it now
}

// PictureURL is where the page finds the picture.
func (r logoRow) PictureURL() string { return packPictureURL(r.Address()) }

// Where says which pack the logo is in, and of which country it is.
func (r logoRow) Where() string {
	if name := logopack.CountryName(r.Place); r.Place != "" && name != "" {
		return r.Pack + " · " + name
	}
	return r.Pack
}

func logoRows(all []logopack.Choice, now string) []logoRow {
	out := make([]logoRow, len(all))
	for i, c := range all {
		out[i] = logoRow{c, c.Address() == now}
	}
	return out
}

// logoFromText says where a channel's logo comes from, on the list.
func logoFromText(c store.LogoChannel) string {
	at, packed := store.ParsePackPicture(c.Logo)
	switch {
	case c.ByHand != nil && *c.ByHand == "":
		return "None: its name shows"
	case packed && c.Pack != "":
		return c.Pack + ": " + at.Path
	case c.ByHand != nil:
		return "From an address"
	case c.Placeholder:
		return "Its provider's, which other channels share"
	case c.Logo == "":
		return "None: its name shows"
	}
	return ""
}

// The list.

// logoChannelRow is a channel on the list.
type logoChannelRow struct {
	C           store.LogoChannel
	FromText    string
	Suggestions []logoRow
}

// PicturePath is where Overscan serves the channel's logo, "" if it has none.
func (r logoChannelRow) PicturePath() string { return artwork.AdminLogoPath(r.C.EntryID, r.C.Logo) }

// ChooseURL is the page where the channel's logo is chosen: a channel of the
// household's own has one logo in every lineup.
func (r logoChannelRow) ChooseURL() string {
	if r.C.OwnID != 0 {
		return ownLogoURL(r.C.OwnID)
	}
	return entryLogoURL(r.C.EntryID)
}

func entryLogoURL(id int64) string { return "/admin/logos/channels/" + strconv.FormatInt(id, 10) }
func ownLogoURL(id int64) string   { return "/admin/logos/own/" + strconv.FormatInt(id, 10) }

// logoChannelsData is what the list shows.
type logoChannelsData struct {
	Show    string
	Find    string
	Counts  map[string]int
	Rows    []logoChannelRow
	Total   int
	Offset  int
	Lineups bool // there are several, so a row names its own
	Packs   bool // there are packs to choose from
	CSRF    string
}

func (d logoChannelsData) query(show string, offset int) string {
	return guideChannelsData{Find: d.Find}.query(show, offset)
}

// URL returns the list's address, showing another list from offset.
func (d logoChannelsData) URL(show string, offset int) string {
	return "/admin/logos/channels?" + d.query(show, offset)
}

// Here is the list's own address, and Query what its forms send to come back
// to it. AllURL is its address without what it finds.
func (d logoChannelsData) Here() string  { return d.URL(d.Show, d.Offset) }
func (d logoChannelsData) Query() string { return d.query(d.Show, d.Offset) }

// AllURL: see Here.
func (d logoChannelsData) AllURL() string {
	d.Find = ""
	return d.URL(d.Show, 0)
}

// First and Last are the places in the list of the page's first and last
// channels, counted from 1.
func (d logoChannelsData) First() int { return d.Offset + 1 }

// Last: see First.
func (d logoChannelsData) Last() int { return d.Offset + len(d.Rows) }

// Next is the offset of the next page, 0 if there is none, and Previous that
// of the page before, -1 if there is none.
func (d logoChannelsData) Next() int {
	if d.Last() < d.Total {
		return d.Offset + channelsPage
	}
	return 0
}

// Previous: see Next.
func (d logoChannelsData) Previous() int {
	if d.Offset == 0 {
		return -1
	}
	return max(0, d.Offset-channelsPage)
}

// IsList says that the page is the list of channels.
func (logoChannelsData) IsList() bool { return true }

func (a *Admin) logoChannelsPage(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	a.showLogoChannels(w, r, s, http.StatusOK, view{})
}

func (a *Admin) showLogoChannels(w http.ResponseWriter, r *http.Request, s store.AdminSession, status int, v view) {
	q := r.URL.Query()
	if r.Method == http.MethodPost {
		q, _ = url.ParseQuery(r.PostFormValue("list"))
	}
	d := logoChannelsData{Show: q.Get("show"), Find: strings.TrimSpace(q.Get("find")), CSRF: s.CSRFToken}
	if !logoList(d.Show) {
		d.Show = store.ShowWithoutLogo
	}
	d.Offset, _ = strconv.Atoi(q.Get("offset"))
	d.Offset = max(d.Offset, 0)
	if err := a.fillLogoChannels(r.Context(), &d); err != nil {
		a.log.Error("cannot show the channels' logos", "error", err)
		a.message(w, r, http.StatusInternalServerError, "Something went wrong", "The server's log says what.", &s)
		return
	}
	v.Title, v.Section, v.Session, v.Data = "Channels and their logos · Logos", "logos", &s, d
	a.render(w, r, status, "logo-channels", v)
}

// logoList reports whether the page has a list named show.
func logoList(show string) bool {
	return show == store.ShowWithoutLogo || show == store.ShowByName || show == store.ShowByHand
}

func (a *Admin) fillLogoChannels(ctx context.Context, d *logoChannelsData) error {
	var err error
	if d.Counts, err = a.store.LogoChannelCounts(ctx); err != nil {
		return err
	}
	lineups, err := a.store.Lineups(ctx)
	if err != nil {
		return err
	}
	d.Lineups = len(lineups) > 1
	if d.Packs, err = a.packsOn(ctx); err != nil {
		return err
	}
	cs, total, err := a.store.LogoChannels(ctx, d.Show, d.Find, d.Offset, channelsPage)
	if err != nil {
		return err
	}
	d.Total = total
	var close map[int64][]logopack.Choice
	if d.Show == store.ShowWithoutLogo {
		if close, err = a.closeLogos(ctx, cs, shownLogos); err != nil {
			return err
		}
	}
	for _, c := range cs {
		d.Rows = append(d.Rows, logoChannelRow{C: c, FromText: logoFromText(c), Suggestions: logoRows(close[c.ChannelID], c.Logo)})
	}
	return nil
}

// packsOn reports whether a pack that is on has logos to choose from.
func (a *Admin) packsOn(ctx context.Context) (bool, error) {
	if a.packs == nil {
		return false, nil
	}
	packs, err := a.store.LogoPacks(ctx)
	if err != nil {
		return false, err
	}
	for _, p := range packs {
		if p.Enabled && !a.packGone(p) {
			return true, nil
		}
	}
	return false, nil
}

// closeLogos returns, for each channel, by its ID, at most limit logos whose
// names are close to its own.
func (a *Admin) closeLogos(ctx context.Context, cs []store.LogoChannel, limit int) (map[int64][]logopack.Choice, error) {
	if a.packs == nil || len(cs) == 0 {
		return nil, nil
	}
	list := make([]store.LogoCandidate, len(cs))
	for i, c := range cs {
		list[i] = c.Match
	}
	return a.packs.Suggest(ctx, list, limit)
}

// The page of one channel.

// logoChoiceData is what the page where a channel's logo is chosen shows.
type logoChoiceData struct {
	Name      string
	Lead      string // whose channel it is, and what a choice does
	URL       string // where its forms go
	Own       bool   // it is of the household's own
	NowText   string
	NowURL    string // its logo now, "" for none
	Now       string // the address of its logo now
	Chosen    bool   // its logo was set by hand
	None      bool   // it shows its name
	Several   int    // how many lineups have it, 0 where that does not matter
	Every     bool   // the choice goes to each of them
	Close     []logoRow
	Find      string
	Searched  bool
	Found     []logoRow
	More      bool
	Packs     bool
	Back      string // the page that the administrator came from, "" if none
	BackText  string
	FromList  bool // Back is the list of channels
	CSRF      string
	candidate store.LogoCandidate
}

// IsList says that the page is a channel's own, not the list.
func (logoChoiceData) IsList() bool { return false }

// Here is the page's own address, keeping where it came from.
func (d logoChoiceData) Here() string {
	q := url.Values{}
	if d.Back != "" {
		q.Set("back", d.Back)
	}
	if d.Every {
		q.Set("every", "1")
	}
	if len(q) == 0 {
		return d.URL
	}
	return d.URL + "?" + q.Encode()
}

// logoBackText names the page that back leads to.
func logoBackText(back string) string {
	switch {
	case strings.HasPrefix(back, "/admin/channels"):
		return "the channel"
	case strings.HasPrefix(back, "/admin/lineup"):
		return "Channels"
	}
	return "the page before"
}

// readLogoChoice reads what a request says of the page itself: where it came
// from, what it finds, and whether a choice goes to every lineup.
func readLogoChoice(r *http.Request, s store.AdminSession) logoChoiceData {
	get := r.URL.Query().Get
	if r.Method == http.MethodPost {
		get = r.PostFormValue
	}
	back := safeBack(get("back"))
	return logoChoiceData{Find: strings.TrimSpace(get("find")), Every: get("every") != "", Back: back, BackText: logoBackText(back),
		FromList: strings.HasPrefix(back, "/admin/logos/channels"), CSRF: s.CSRFToken}
}

// entryLogo fills the page for a channel in a lineup.
func (a *Admin) entryLogo(ctx context.Context, d *logoChoiceData, id int64) error {
	c, err := a.store.LogoChannel(ctx, id)
	if err != nil {
		return err
	}
	info, err := a.store.EntryLogoInfo(ctx, c.LineupID, id)
	if err != nil {
		return err
	}
	d.Name, d.URL, d.candidate = c.Name, entryLogoURL(id), c.Match
	d.Lead = "From " + c.Source
	if c.Match.Category != "" {
		d.Lead += ", in its category " + c.Match.Category
	}
	d.Lead += ". What you choose here wins over rules, and stays through its source's reads."
	d.Now, d.NowText = info.Address, entryRow{Logo: &info}.LogoText()
	if store.IsPackPicture(d.Now) {
		d.NowURL = packPictureURL(d.Now)
	} else {
		d.NowURL = artwork.AdminLogoPath(id, d.Now)
	}
	d.Chosen, d.None = info.ByHand != nil, info.ByHand != nil && *info.ByHand == ""
	if c.Lineups > 1 {
		d.Several = c.Lineups
		d.Lead += fmt.Sprintf(" This is the channel in the playlist %s.", c.Lineup)
	}
	return nil
}

// ownLogo fills the page for a channel of the household's own.
func (a *Admin) ownLogo(ctx context.Context, d *logoChoiceData, id int64) error {
	c, err := a.store.OwnChannel(ctx, id)
	if err != nil {
		return err
	}
	d.Name, d.URL, d.Own, d.Now = c.Name, ownLogoURL(id), true, c.Logo
	d.Lead = "A channel of your own. Its logo shows in every playlist, and on its card, which draws PNG, JPEG and GIF logos, not WebP."
	d.candidate = store.LogoCandidate{ID: id, Name: c.Name}
	d.NowText = "None: devices show its name."
	if c.Logo != "" {
		d.Chosen, d.NowText = true, "From its address."
	}
	if at, ok := store.ParsePackPicture(c.Logo); ok {
		d.NowText, d.NowURL = a.packLogoText(ctx, at), packPictureURL(c.Logo)
	}
	d.None = c.Logo == ""
	return nil
}

// packLogoText says which logo of which pack a channel has.
func (a *Admin) packLogoText(ctx context.Context, at store.PackPicture) string {
	name, _, err := a.store.LogoPackPath(ctx, at.PackID)
	if err != nil {
		name = "a logo pack"
	}
	return "Chosen by hand from " + name + ": " + at.Path + "."
}

// fillLogoChoice adds the logos to choose from.
func (a *Admin) fillLogoChoice(ctx context.Context, d *logoChoiceData) error {
	var err error
	if d.Packs, err = a.packsOn(ctx); err != nil || !d.Packs {
		return err
	}
	close, err := a.packs.Suggest(ctx, []store.LogoCandidate{d.candidate}, 0)
	if err != nil {
		return err
	}
	d.Close = logoRows(close[d.candidate.ID], d.Now)
	if d.Find == "" {
		return nil
	}
	found, more, err := a.packs.Search(ctx, d.Find, logopack.Place(d.candidate), 0)
	if err != nil {
		return err
	}
	d.Searched, d.More, d.Found = true, more, logoRows(found, d.Now)
	return nil
}

// showLogoChoice renders a channel's page, which fill reads the channel for.
func (a *Admin) showLogoChoice(w http.ResponseWriter, r *http.Request, s store.AdminSession, status int, v view, d logoChoiceData, fill func(d *logoChoiceData) error) {
	err := fill(&d)
	if errors.Is(err, store.ErrNotFound) {
		a.notFound(w, r)
		return
	}
	if err == nil {
		err = a.fillLogoChoice(r.Context(), &d)
	}
	if err != nil {
		a.log.Error("cannot show a channel's logo", "error", err)
		a.message(w, r, http.StatusInternalServerError, "Something went wrong", "The server's log says what.", &s)
		return
	}
	v.Title, v.Section, v.Session, v.Data = "The logo of "+d.Name+" · Logos", "logos", &s, d
	if r.Header.Get("HX-Request") == "true" && r.Header.Get("HX-Target") == "logos-found" {
		a.fragment(w, r, status, "logo-channels", "logos-found", v)
		return
	}
	a.render(w, r, status, "logo-channels", v)
}

func (a *Admin) logoChoicePage(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		a.notFound(w, r)
		return
	}
	a.showLogoChoice(w, r, s, http.StatusOK, view{}, readLogoChoice(r, s), func(d *logoChoiceData) error { return a.entryLogo(r.Context(), d, id) })
}

func (a *Admin) ownLogoPage(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		a.notFound(w, r)
		return
	}
	a.showLogoChoice(w, r, s, http.StatusOK, view{}, readLogoChoice(r, s), func(d *logoChoiceData) error { return a.ownLogo(r.Context(), d, id) })
}

// chosenLogo reads a choice from a form: a pack's logo, "none" for no logo,
// or "auto" for the one that the channel finds by itself, nil.
func (a *Admin) chosenLogo(ctx context.Context, value string) (logo *string, done string, err error) {
	switch {
	case value == "auto":
		return nil, " finds its logo by itself again.", nil
	case value == "none":
		none := ""
		return &none, " shows its name, without a logo.", nil
	case store.IsPackPicture(value):
		c, err := a.packLogo(ctx, value)
		if err != nil {
			return nil, "", err
		}
		return &value, " shows " + path.Base(c.Path) + " from " + c.Pack + ".", nil
	}
	return nil, "", badEdit(http.StatusBadRequest, "bad_choice", "Choose a logo for the channel.")
}

// chooseLogoForm chooses the logo of a channel in a lineup, from its page or
// from the list of channels, whichever sent it.
func (a *Admin) chooseLogoForm(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		a.notFound(w, r)
		return
	}
	ctx := r.Context()
	c, err := a.store.LogoChannel(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		a.notFound(w, r)
		return
	}
	d := readLogoChoice(r, s)
	d.URL = entryLogoURL(id)
	var logo *string
	var done string
	if err == nil {
		logo, done, err = a.chosenLogo(ctx, r.PostFormValue("choice"))
	}
	if err == nil {
		n := 1
		if d.Every {
			n, err = a.store.SetChannelLogo(ctx, id, logo)
		} else {
			err = a.store.SetEntryLogo(ctx, c.LineupID, id, logo)
		}
		done = c.Name + done
		if n > 1 {
			done = strings.TrimSuffix(done, ".") + fmt.Sprintf(", in %d playlists.", n)
		}
	}
	a.logoChosen(w, r, s, err, done, d, func(d *logoChoiceData) error { return a.entryLogo(ctx, d, id) })
}

// chooseOwnLogoForm chooses the logo of a channel of the household's own.
func (a *Admin) chooseOwnLogoForm(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		a.notFound(w, r)
		return
	}
	ctx := r.Context()
	c, err := a.store.OwnChannel(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		a.notFound(w, r)
		return
	}
	d := readLogoChoice(r, s)
	d.URL = ownLogoURL(id)
	var logo *string
	var done string
	if err == nil {
		logo, done, err = a.chosenLogo(ctx, r.PostFormValue("choice"))
	}
	if err == nil && logo == nil {
		err = badEdit(http.StatusBadRequest, "bad_choice", "Choose a logo for the channel, or none.")
	}
	if err == nil {
		c.Logo = *logo
		if err = a.store.ChangeOwnChannel(ctx, c, a.now()); err == nil {
			a.ownChanged(ctx, id)
		}
	}
	a.logoChosen(w, r, s, err, c.Name+done, d, func(d *logoChoiceData) error { return a.ownLogo(ctx, d, id) })
}

// logoChosen answers a choice, on the page that sent it.
func (a *Admin) logoChosen(w http.ResponseWriter, r *http.Request, s store.AdminSession, err error, done string, d logoChoiceData, fill func(d *logoChoiceData) error) {
	v, status := view{Notice: done}, http.StatusOK
	var bad *editError
	switch {
	case errors.As(err, &bad):
		v, status = view{Error: bad.text}, bad.status
	case err != nil:
		a.log.Error("cannot choose a channel's logo", "error", err)
		v, status = view{Error: "Something went wrong; the server's log says what."}, http.StatusInternalServerError
	default:
		a.log.Info("a channel's logo chosen in the admin", "choice", strings.TrimSpace(done))
	}
	htmx := r.Header.Get("HX-Request") == "true"
	here := d.Here()
	list, listed := r.PostForm["list"]
	if listed {
		here = "/admin/logos/channels"
		if q, perr := url.ParseQuery(list[0]); perr == nil && len(q) > 0 {
			here += "?" + q.Encode()
		}
	}
	if !htmx && err == nil {
		http.Redirect(w, r, here, http.StatusSeeOther)
		return
	}
	if htmx {
		w.Header().Set("HX-Replace-Url", here)
	}
	if listed {
		a.showLogoChannels(w, r, s, status, v)
		return
	}
	a.showLogoChoice(w, r, s, status, v, d, fill)
}

// The API.

// apiPackLogo is a logo of a pack, as the API offers it.
type apiPackLogo struct {
	PackID  int64   `json:"pack_id"`
	Pack    string  `json:"pack"`
	Picture string  `json:"picture"` // where the pack holds it
	Country *string `json:"country"`
	// Logo is what a channel's logo is set to, to show it.
	Logo string `json:"logo"`
}

func packLogoBody(c logopack.Choice) apiPackLogo {
	out := apiPackLogo{PackID: c.PackID, Pack: c.Pack, Picture: c.Path, Logo: c.Address()}
	if c.Place != "" {
		out.Country = &c.Place
	}
	return out
}

func packLogosBody(all []logopack.Choice) []apiPackLogo {
	out := make([]apiPackLogo, len(all))
	for i, c := range all {
		out[i] = packLogoBody(c)
	}
	return out
}

// apiPackLogos finds logos in the packs.
func (a *Admin) apiPackLogos(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	q := r.URL.Query()
	find := strings.TrimSpace(q.Get("find"))
	if find == "" {
		apiError(w, http.StatusBadRequest, "bad_find", "Say what to find: find=, a part of a logo's name.")
		return
	}
	var found []logopack.Choice
	more := false
	if a.packs != nil {
		var err error
		if found, more, err = a.packs.Search(r.Context(), find, strings.ToLower(q.Get("country")), 0); a.editAnswer(w, err) {
			return
		}
	}
	writeJSON(w, http.StatusOK, struct {
		Logos []apiPackLogo `json:"logos"`
		More  bool          `json:"more"`
	}{packLogosBody(found), more})
}

// apiChannelLogo is where the logo of a channel in a lineup comes from.
type apiChannelLogo struct {
	ID          int64         `json:"id"` // of the lineup's channel
	ChannelID   int64         `json:"channel_id"`
	LineupID    int64         `json:"lineup_id"`
	Lineup      string        `json:"lineup"`
	Lineups     int           `json:"lineups"` // that it is on the list for
	Number      int           `json:"number"`
	Name        string        `json:"name"`
	Source      string        `json:"source"`
	Logo        *string       `json:"logo"`
	LogoByHand  *string       `json:"logo_by_hand"`
	Placeholder bool          `json:"placeholder"`
	Pack        *string       `json:"pack"`
	Suggestions []apiPackLogo `json:"suggestions,omitempty"`
}

// apiChannelLogos lists channels by where their logos come from.
func (a *Admin) apiChannelLogos(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	ctx := r.Context()
	q := r.URL.Query()
	show := q.Get("show")
	if show == "" {
		show = store.ShowAll
	}
	if show != store.ShowAll && !logoList(show) {
		apiError(w, http.StatusBadRequest, "bad_show", "show is one of all, without, by_name and by_hand.")
		return
	}
	offset, _ := strconv.Atoi(q.Get("offset"))
	limit, err := strconv.Atoi(q.Get("limit"))
	if err != nil || limit <= 0 {
		limit = channelsPage
	}
	cs, total, err := a.store.LogoChannels(ctx, show, q.Get("find"), offset, min(limit, maxChannelsAPI))
	if a.editAnswer(w, err) {
		return
	}
	counts, err := a.store.LogoChannelCounts(ctx)
	if a.editAnswer(w, err) {
		return
	}
	var close map[int64][]logopack.Choice
	if q.Get("suggest") == "true" {
		if close, err = a.closeLogos(ctx, cs, shownLogos); a.editAnswer(w, err) {
			return
		}
	}
	out := make([]apiChannelLogo, len(cs))
	for i, c := range cs {
		out[i] = apiChannelLogo{ID: c.EntryID, ChannelID: c.ChannelID, LineupID: c.LineupID, Lineup: c.Lineup, Lineups: c.Listed, Number: c.Number, Name: c.Name,
			Source: c.Source, LogoByHand: c.ByHand, Placeholder: c.Placeholder, Suggestions: packLogosBody(close[c.ChannelID])}
		if at := artwork.LogoPath(c.EntryID, c.Logo); at != "" {
			out[i].Logo = &at
		}
		if c.Pack != "" {
			out[i].Pack = &c.Pack
		}
	}
	writeJSON(w, http.StatusOK, struct {
		Channels []apiChannelLogo `json:"channels"`
		Total    int              `json:"total"`
		Counts   map[string]int   `json:"counts"`
	}{out, total, counts})
}
