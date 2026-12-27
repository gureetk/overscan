// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"overscan.gureet.ca/internal/store"
	"overscan.gureet.ca/internal/streamprofile"
)

// Channels of the household's own (D157, D158, D161): the Own channels
// page lists them and makes them, and each has a page of its own, as an
// account has (D130), where what it plays is picked and its settings
// changed. The admin API's own-channels paths do the same.

// OwnChannels is what the admin tells of changes to the household's own
// channels, and asks of what they can play.
type OwnChannels interface {
	// Changed says that the channels changed: their schedules are laid out
	// again, and the hub learns of the built-in source once it is made.
	Changed(ctx context.Context)
	// Forget removes what is kept of a removed channel.
	Forget(id int64)
	// Episodes returns a series' episodes, read from its source first if
	// they are due.
	Episodes(ctx context.Context, series int64) ([]store.Episode, error)
	// Lists reads the library sources' lists of films and of series where
	// they are due, and waits for them for up to wait.
	Lists(ctx context.Context, wait time.Duration)
}

// pickerWait is how long the channel's page and the API's choices wait for
// the library sources' lists, where they are read first.
const pickerWait = 3 * time.Second

// ownLists reads the library sources' lists where they are due, so that
// the picker offers what they hold now, even where no box has browsed.
func (a *Admin) ownLists(ctx context.Context) {
	if a.own != nil {
		a.own.Lists(ctx, pickerWait)
	}
}

// UseOwnChannels gives the admin what keeps the household's own channels;
// without it, the admin can make them, but nothing lays them out.
func (a *Admin) UseOwnChannels(o OwnChannels) { a.own = o }

// ownChanged tells of a change to the household's own channels, to
// channel id: the playout's manager lays the schedules out again, and the
// hub ends the screens that may no longer play the channel, every one of
// a channel that was removed (D161).
func (a *Admin) ownChanged(ctx context.Context, id int64) {
	ctx = context.WithoutCancel(ctx)
	if a.own != nil {
		a.own.Changed(ctx)
	}
	if a.streams != nil {
		if n := a.streams.OwnChanged(ctx, id); n > 0 {
			a.log.Info("ended what may no longer play a channel of the household's own", "streams", n)
		}
	}
}

// ownError turns the store's errors about an own channel into mistakes
// that the request can put right.
func ownError(err error) error {
	var pe *store.PickError
	switch {
	case errors.As(err, &pe):
		return badDevice(http.StatusBadRequest, "bad_channel", "%s", pe.Text)
	case errors.Is(err, store.ErrOwnLimit):
		return badDevice(http.StatusConflict, "too_many", "The household has as many channels of its own as it may: %d.", store.MaxOwnChannels)
	case errors.Is(err, store.ErrNotFound):
		return badDevice(http.StatusNotFound, "no_such_channel", "There is no such channel.")
	}
	return err
}

// ownForm reads an own channel's settings from a form.
func ownForm(r *http.Request) (store.OwnChannel, error) {
	c := store.OwnChannel{Name: strings.TrimSpace(r.PostFormValue("name")), Logo: strings.TrimSpace(r.PostFormValue("logo")),
		Profile: r.PostFormValue("profile"), Rate: r.PostFormValue("frame_rate")}
	if c.Rate == "" {
		c.Rate = store.OwnRate24
	}
	if n := strings.TrimSpace(r.PostFormValue("number")); n != "" {
		v, err := strconv.Atoi(n)
		if err != nil {
			return c, badDevice(http.StatusBadRequest, "bad_number", "A channel's number is a number, or none.")
		}
		c.Number = v
	}
	return c, nil
}

// ownProfiles returns the profiles that a channel can be made with: those
// that transcode.
func (a *Admin) ownProfiles(ctx context.Context) ([]streamprofile.Profile, error) {
	made, err := a.store.TranscodeProfiles(ctx)
	if err != nil {
		return nil, err
	}
	var out []streamprofile.Profile
	for _, p := range append(append([]streamprofile.Profile{}, streamprofile.Profiles...), made...) {
		if p.Transcodes() {
			out = append(out, p)
		}
	}
	return out, nil
}

// ownRates are the frame rates that the pages offer, the default first.
var ownRates = []string{store.OwnRate24, store.OwnRate25, store.OwnRate30}

// ownChannelsData is what the Own channels page shows.
type ownChannelsData struct {
	Side     channelsSide
	Channels []store.OwnChannel
	Profiles []streamprofile.Profile
	Rates    []string
	// CanTranscode says that the server transcodes in software or on its
	// graphics, which a channel needs.
	CanTranscode bool
	// Typed is the form as typed, after a mistake.
	Typed store.OwnChannel
}

func (a *Admin) ownChannelsPage(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	a.showOwnChannels(w, r, s, http.StatusOK, view{})
}

// showOwnChannels renders the Own channels page with v's error or notice.
func (a *Admin) showOwnChannels(w http.ResponseWriter, r *http.Request, s store.AdminSession, status int, v view) {
	ctx := r.Context()
	data := ownChannelsData{Rates: ownRates, Typed: store.OwnChannel{Rate: store.OwnRate24, Profile: "h264-720p"}}
	if typed, ok := v.Data.(store.OwnChannel); ok {
		data.Typed = typed
	}
	var err error
	if data.Channels, err = a.store.OwnChannels(ctx); err == nil {
		data.Profiles, err = a.ownProfiles(ctx)
	}
	if err == nil {
		data.Side, err = a.channelsSide(ctx, sideOwn, lineupView{Page: 1}, s.CSRFToken)
	}
	if err != nil {
		a.log.Error("cannot list the household's own channels", "error", err)
		a.message(w, r, http.StatusInternalServerError, "Something went wrong", "The server's log says what.", &s)
		return
	}
	data.CanTranscode = a.canTranscodeOwn(ctx)
	v.Title, v.Section, v.Session, v.Data = "Made here · Channels", "channels", &s, data
	a.render(w, r, status, "own-channels", v)
}

// canTranscodeOwn reports whether the server may transcode a channel's
// stream now: in software, or on its graphics.
func (a *Admin) canTranscodeOwn(ctx context.Context) bool {
	if n, err := a.store.Transcodes(ctx); err == nil && n > 0 && a.streams != nil && a.streams.Encoder().H264 {
		return true
	}
	if a.graphics != nil {
		if f, ok := a.graphics.GPU(); ok && f.Usable() {
			if n, err := a.store.GPUTranscodes(ctx); err == nil && n > 0 {
				return true
			}
		}
	}
	return false
}

// addOwnChannelForm makes a channel and opens its page, where what it
// plays is picked. A mistake shows on the Own channels page, as typed.
func (a *Admin) addOwnChannelForm(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	c, err := ownForm(r)
	if err == nil {
		c.ID, err = a.store.AddOwnChannel(r.Context(), c, a.now())
	}
	if err != nil {
		err = ownError(err)
		var bad *deviceError
		if errors.As(err, &bad) {
			c.Name = truncate(c.Name, 400)
			c.Logo = truncate(c.Logo, 400)
			a.showOwnChannels(w, r, s, bad.status, view{Error: bad.text, Data: c})
			return
		}
		a.log.Error("cannot make a channel of the household's own", "error", err)
		a.showOwnChannels(w, r, s, http.StatusInternalServerError, view{Error: "Something went wrong; the server's log says what."})
		return
	}
	a.log.Info("a channel of the household's own made in the admin", "channel", c.Name, "profile", c.Profile, "frame_rate", c.Rate)
	a.ownChanged(r.Context(), c.ID)
	moveTo(w, r, ownPath(c.ID), func() {
		a.showOwnChannel(w, r, s, c.ID, http.StatusOK, view{Notice: "Made the channel " + c.Name + ". Pick what it plays below."})
	})
}

// ownPath is the path of an own channel's page.
func ownPath(id int64) string { return "/admin/channels/" + strconv.FormatInt(id, 10) }

// ownChannelData is what an own channel's page shows, and a block's.
type ownChannelData struct {
	Side     channelsSide
	Channel  store.OwnChannel
	Profiles []streamprofile.Profile
	Rates    []string
	Form     string // its picture's size and frame rate, such as "1280×720 at 23.976 pictures a second"
	// Watch is its entry in the playlist chosen, which the page can play
	// (D201), 0 for none, as while it plays nothing.
	Watch int64
	// Programmes are what it plays now and next, as laid out.
	Programmes []store.OwnProgramme
	// Unmeasured counts what the list plays whose length is not known
	// yet, of Items.
	Unmeasured int
	Items      int
	// Block is the block whose page it is, nil on the channel's page.
	// Base is the path that the list's and the picker's forms post to:
	// the channel's, or the block's. Picks are the list's.
	Block *ownBlockView
	Base  string
	Picks []store.OwnPick
	CSRF  string
	// Blocks are the channel's blocks, and Orders and Days what their
	// forms offer; Typed is a new block's settings as typed, after a
	// mistake.
	Blocks []ownBlockView
	Orders []ownChoice
	Days   []ownChoice
	Typed  *ownBlockView
	// The picker: what was searched for, and what was found; the shelves
	// to pick; and a series opened to pick its seasons and episodes.
	Query        string
	Found        []store.OwnChoice
	Shelves      []store.OwnChoice
	Series       *store.OwnChoice
	Seasons      []int
	Episodes     []store.Episode
	CanTranscode bool
	// PackLogo is its logo if it is one of a pack's (D185), else nil, and
	// ChooseLogo the page that chooses one, "" if there are no packs.
	PackLogo   *ownPackLogo
	ChooseLogo string
}

// ownPackLogo is an own channel's logo from a pack, as its page shows it.
type ownPackLogo struct{ URL, Text string }

func (a *Admin) ownChannelPage(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		a.notFound(w, r)
		return
	}
	a.showOwnChannel(w, r, s, id, http.StatusOK, view{})
}

// maxOwnFound caps what a search of the picker shows.
const maxOwnFound = 50

// showOwnChannel renders an own channel's page with v's error or notice,
// and the picker as the request's query asks: q searches films and series,
// series opens one.
func (a *Admin) showOwnChannel(w http.ResponseWriter, r *http.Request, s store.AdminSession, id int64, status int, v view) {
	a.showOwnList(w, r, s, id, 0, status, v)
}

// showOwnList renders the page of an own channel's list: the channel's for
// block 0, else the block's.
func (a *Admin) showOwnList(w http.ResponseWriter, r *http.Request, s store.AdminSession, id, block int64, status int, v view) {
	ctx := r.Context()
	data := ownChannelData{Rates: ownRates, Orders: ownOrders, Days: ownDays, Base: ownPath(id), CSRF: s.CSRFToken}
	if typed, ok := v.Data.(ownBlockView); ok {
		data.Typed = &typed
	}
	var err error
	data.Channel, err = a.store.OwnChannel(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		a.notFound(w, r)
		return
	}
	for _, b := range data.Channel.Blocks {
		data.Blocks = append(data.Blocks, blockView(b))
	}
	data.Picks = data.Channel.Picks
	if block != 0 {
		for i, b := range data.Blocks {
			if b.ID == block {
				data.Block, data.Picks, data.Base = &data.Blocks[i], b.Picks, blockPath(id, block)
			}
		}
		if data.Block == nil {
			a.notFound(w, r)
			return
		}
	}
	a.ownLists(ctx)
	if err == nil {
		data.Profiles, err = a.ownProfiles(ctx)
	}
	if err == nil {
		data.Side, err = a.channelsSide(ctx, sideOwn, lineupView{Page: 1}, s.CSRFToken)
	}
	var prof streamprofile.Profile
	if err == nil {
		if prof, err = a.store.TranscodeProfile(ctx, data.Channel.Profile); errors.Is(err, store.ErrNoSuchProfile) {
			err = nil
		}
	}
	if err == nil {
		m := prof.AsMade()
		w, h := m.Box()
		if w == 0 {
			w, h = 1920, 1080
		}
		data.Form = strconv.Itoa(w) + "×" + strconv.Itoa(h) + " at " + data.Channel.Rate + " pictures a second"
		data.Programmes, err = a.store.OwnProgrammes(ctx, id, a.now(), a.now().Add(12*time.Hour))
	}
	if err == nil && block == 0 && len(data.Channel.Picks) > 0 && a.watchable() {
		data.Watch, err = a.entryOfChannel(ctx, data.Channel.ChannelID)
	}
	if err == nil && len(data.Programmes) > 8 {
		data.Programmes = data.Programmes[:8]
	}
	if at, ok := store.ParsePackPicture(data.Channel.Logo); ok {
		data.PackLogo = &ownPackLogo{packPictureURL(data.Channel.Logo), a.packLogoText(ctx, at)}
	}
	if err == nil {
		var packs bool
		if packs, err = a.packsOn(ctx); packs {
			data.ChooseLogo = ownLogoURL(id) + "?" + url.Values{"back": {ownPath(id)}}.Encode()
		}
	}
	var lists store.OwnLists
	if err == nil {
		lists, err = a.store.OwnLists(ctx, id)
	}
	items := lists.All()
	if block != 0 {
		items = nil
		for _, b := range lists.Blocks {
			if b.ID == block {
				items = b.Items
			}
		}
	}
	for _, it := range items {
		if it.Length <= 0 {
			data.Unmeasured++
		}
	}
	data.Items = len(items)
	if err == nil {
		data.Shelves, err = a.store.OwnShelfChoices(ctx)
	}
	if q := strings.TrimSpace(r.URL.Query().Get("q")); err == nil && q != "" {
		data.Query = truncate(q, 100)
		data.Found, err = a.store.OwnTitleChoices(ctx, data.Query, maxOwnFound)
	}
	if sid, perr := strconv.ParseInt(r.URL.Query().Get("series"), 10, 64); err == nil && perr == nil && sid > 0 {
		series, serr := a.store.OwnSeriesChoice(ctx, sid)
		switch {
		case errors.Is(serr, store.ErrNotFound):
		case serr != nil:
			err = serr
		default:
			data.Series = &series
			if a.own != nil {
				data.Episodes, err = a.own.Episodes(ctx, sid)
			} else {
				data.Episodes, err = a.store.Episodes(ctx, sid)
			}
			for _, e := range data.Episodes {
				if n := len(data.Seasons); n == 0 || data.Seasons[n-1] != e.Season {
					data.Seasons = append(data.Seasons, e.Season)
				}
			}
		}
	}
	if err != nil {
		a.log.Error("cannot show a channel of the household's own", "error", err)
		a.message(w, r, http.StatusInternalServerError, "Something went wrong", "The server's log says what.", &s)
		return
	}
	data.CanTranscode = a.canTranscodeOwn(ctx)
	v.Title, v.Section, v.Session, v.Data = data.Channel.Name+" · Channels", "channels", &s, data
	page := "own-channel"
	if data.Block != nil {
		v.Title, page = data.Block.Name+" · "+data.Channel.Name, "own-block"
	}
	a.render(w, r, status, page, v)
}

// pickForm reads a pick from a form: its kind, and the shelf's, title's,
// season's or episode's number.
func pickForm(r *http.Request) (store.OwnPick, error) {
	n := func(name string) int64 {
		v, _ := strconv.ParseInt(r.PostFormValue(name), 10, 64)
		return v
	}
	p := store.OwnPick{Kind: r.PostFormValue("kind"), CategoryID: n("shelf"), TitleID: n("title"), EpisodeID: n("episode"),
		Season: int(n("season"))}
	switch p.Kind {
	case store.PickShelf, store.PickSeries, store.PickSeason, store.PickFilm, store.PickEpisode:
		return p, nil
	}
	return p, badDevice(http.StatusBadRequest, "bad_pick", "Choose what to add.")
}

// listAction makes the change to a list's picks that a form of its page
// asks for: add one, take one away, or move one up or down. It reports
// false for an action that is none of these.
func listAction(r *http.Request, action string, picks []store.OwnPick) ([]store.OwnPick, string, bool, error) {
	switch action {
	case "pick":
		p, err := pickForm(r)
		if err != nil {
			return nil, "", true, err
		}
		return append(append([]store.OwnPick{}, picks...), p), "Added it. The schedule is laid out again from the end of what plays now.", true, nil
	case "unpick", "up", "down":
	default:
		return nil, "", false, nil
	}
	at, _ := strconv.Atoi(r.PostFormValue("at"))
	if at < 1 || at > len(picks) {
		return nil, "", true, badDevice(http.StatusBadRequest, "bad_pick", "Choose one of what it plays.")
	}
	out := append([]store.OwnPick{}, picks...)
	var notice string
	switch i := at - 1; action {
	case "unpick":
		out = append(out[:i], out[i+1:]...)
		notice = "Took it away."
	case "up":
		if i > 0 {
			out[i-1], out[i] = out[i], out[i-1]
		}
		notice = "Moved it up."
	case "down":
		if i < len(out)-1 {
			out[i+1], out[i] = out[i], out[i+1]
		}
		notice = "Moved it down."
	}
	return out, notice, true, nil
}

// ownChannelAction answers the forms of an own channel's page: its
// settings, removing it, the order of its list, adding a block, and
// adding, moving and taking away its picks.
func (a *Admin) ownChannelAction(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	ctx := r.Context()
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		a.notFound(w, r)
		return
	}
	c, err := a.store.OwnChannel(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		a.notFound(w, r)
		return
	}
	var notice string
	back := ownPath(id)
	if err == nil {
		action := r.PathValue("action")
		switch action {
		case "save":
			var typed store.OwnChannel
			if typed, err = ownForm(r); err == nil {
				typed.ID = id
				if typed.Logo == "" && r.PostFormValue("keep_logo") != "" && store.IsPackPicture(c.Logo) {
					// A pack's logo stays unless an address takes its place:
					// the page that chooses one takes it away (D185).
					typed.Logo = c.Logo
				}
				if err = a.store.ChangeOwnChannel(ctx, typed, a.now()); err == nil {
					notice = "Saved " + typed.Name + ". A new profile or frame rate holds from the next time it starts."
					a.log.Info("a channel of the household's own changed in the admin", "channel", typed.Name,
						"profile", typed.Profile, "frame_rate", typed.Rate)
				}
			}
		case "remove":
			if err = a.store.RemoveOwnChannel(ctx, id, a.now()); err == nil {
				a.log.Info("a channel of the household's own removed in the admin", "channel", c.Name)
				if a.own != nil {
					a.own.Forget(id)
				}
				a.ownChanged(ctx, id)
				moveTo(w, r, "/admin/channels", func() {
					a.showOwnChannels(w, r, s, http.StatusOK, view{Notice: "Removed the channel " + c.Name + "."})
				})
				return
			}
		case "order":
			if err = a.store.SetOwnOrder(ctx, id, r.PostFormValue("order"), a.now()); err == nil {
				notice = "Saved the order. The schedule is laid out again from the end of what plays now."
			}
		case "block":
			b, berr := blockForm(r)
			if err = berr; err == nil {
				var block int64
				if block, err = a.store.AddOwnBlock(ctx, id, b, a.now()); err == nil {
					a.log.Info("a block of a channel of the household's own added in the admin", "channel", c.Name, "block", b.Name)
					a.ownChanged(ctx, id)
					moveTo(w, r, blockPath(id, block), func() {
						a.showOwnList(w, r, s, id, block, http.StatusOK, view{Notice: "Made the block " + strings.TrimSpace(b.Name) + ". Pick what it plays below."})
					})
					return
				}
			}
			var bad *deviceError
			if errors.As(ownError(err), &bad) {
				a.showOwnList(w, r, s, id, 0, bad.status, view{Error: bad.text, Data: blockView(b)})
				return
			}
		default:
			var picks []store.OwnPick
			var ok bool
			if picks, notice, ok, err = listAction(r, action, c.Picks); !ok {
				a.notFound(w, r)
				return
			}
			if err == nil {
				err = a.store.SetOwnPicks(ctx, id, picks, a.now())
			}
			if action == "pick" {
				back += "?" + pickerQuery(r)
			}
		}
	}
	if err == nil {
		a.ownChanged(ctx, id)
	}
	a.ownDone(w, r, s, id, 0, ownError(err), notice, back)
}

// pickerQuery keeps the picker's search and series across a pick.
func pickerQuery(r *http.Request) string {
	q := url.Values{}
	if v := strings.TrimSpace(r.PostFormValue("q")); v != "" {
		q.Set("q", truncate(v, 100))
	}
	if v := r.PostFormValue("series"); v != "" {
		if _, err := strconv.ParseInt(v, 10, 64); err == nil {
			q.Set("series", v)
		}
	}
	return q.Encode()
}

// ownDone answers a form of an own channel's page, or of its block's, as
// accountDone does.
func (a *Admin) ownDone(w http.ResponseWriter, r *http.Request, s store.AdminSession, id, block int64, err error, notice, back string) {
	var bad *deviceError
	switch {
	case errors.As(err, &bad) && bad.code == "no_such_channel":
		if r.Header.Get("HX-Request") == "true" {
			w.Header().Set("HX-Push-Url", "/admin/channels")
		}
		a.showOwnChannels(w, r, s, bad.status, view{Error: bad.text})
	case errors.As(err, &bad):
		a.showOwnList(w, r, s, id, block, bad.status, view{Error: bad.text})
	case err != nil:
		a.log.Error("cannot change a channel of the household's own", "error", err)
		a.showOwnList(w, r, s, id, block, http.StatusInternalServerError, view{Error: "Something went wrong; the server's log says what."})
	case r.Header.Get("HX-Request") == "true":
		a.showOwnList(w, r, s, id, block, http.StatusOK, view{Notice: notice})
	default:
		http.Redirect(w, r, back, http.StatusSeeOther)
	}
}

// The API's own-channels paths.

// apiOwnPick is a pick as the API gives and takes it.
type apiOwnPick struct {
	Kind    string `json:"kind"`
	Shelf   int64  `json:"shelf,omitempty"`
	Title   int64  `json:"title,omitempty"`
	Season  *int   `json:"season,omitempty"`
	Episode int64  `json:"episode,omitempty"`
	// What it is, in answers.
	Name    string `json:"name,omitempty"`
	Source  string `json:"source,omitempty"`
	Missing bool   `json:"missing,omitempty"`
}

// apiOwnProgramme is a programme of an own channel's schedule.
type apiOwnProgramme struct {
	Start   time.Time `json:"start"`
	Stop    time.Time `json:"stop"`
	Name    string    `json:"name"`
	Title   int64     `json:"title"`
	Episode int64     `json:"episode,omitempty"`
}

// apiOwnChannel is an own channel as the API gives it.
type apiOwnChannel struct {
	ID         int64             `json:"id"`
	Name       string            `json:"name"`
	Logo       string            `json:"logo"`
	Number     int               `json:"number"`
	Profile    string            `json:"profile"`
	FrameRate  string            `json:"frame_rate"`
	ChannelID  int64             `json:"channel_id"`
	Picks      []apiOwnPick      `json:"picks"`
	Order      string            `json:"order"`
	Blocks     []apiOwnBlock     `json:"blocks"`
	Programmes []apiOwnProgramme `json:"programmes,omitempty"`
}

// apiOwnBlock is a block of an own channel as the API gives it (D163).
type apiOwnBlock struct {
	ID     int64        `json:"id"`
	Name   string       `json:"name"`
	Days   []string     `json:"days"`
	Start  string       `json:"start"`
	Stop   string       `json:"stop"`
	OnTime bool         `json:"on_time"`
	Order  string       `json:"order"`
	Picks  []apiOwnPick `json:"picks"`
}

// pickBodies turns the store's picks into the API's.
func pickBodies(list []store.OwnPick) []apiOwnPick {
	out := []apiOwnPick{}
	for _, p := range list {
		ap := apiOwnPick{Kind: p.Kind, Shelf: p.CategoryID, Title: p.TitleID, Episode: p.EpisodeID, Name: p.Name,
			Source: p.Source, Missing: p.Missing}
		if p.Kind == store.PickSeason {
			season := p.Season
			ap.Season = &season
		}
		out = append(out, ap)
	}
	return out
}

func blockBody(b store.OwnBlock) apiOwnBlock {
	out := apiOwnBlock{ID: b.ID, Name: b.Name, Days: []string{}, Start: clock(b.Start), Stop: clock(b.Stop), OnTime: b.OnTime,
		Order: b.Order, Picks: pickBodies(b.Picks)}
	for i, d := range dayNames {
		if b.Days&(1<<i) != 0 {
			out.Days = append(out.Days, d)
		}
	}
	return out
}

func ownBody(c store.OwnChannel) apiOwnChannel {
	out := apiOwnChannel{ID: c.ID, Name: c.Name, Logo: c.Logo, Number: c.Number, Profile: c.Profile, FrameRate: c.Rate,
		ChannelID: c.ChannelID, Picks: pickBodies(c.Picks), Order: c.Order, Blocks: []apiOwnBlock{}}
	for _, b := range c.Blocks {
		out.Blocks = append(out.Blocks, blockBody(b))
	}
	return out
}

// apiOwnError answers an error about an own channel.
func (a *Admin) apiOwnError(w http.ResponseWriter, err error) {
	var bad *deviceError
	if errors.As(ownError(err), &bad) {
		apiError(w, bad.status, bad.code, bad.text)
		return
	}
	a.log.Error("cannot change a channel of the household's own", "error", err)
	apiError(w, http.StatusInternalServerError, "internal", "Something went wrong; the server's log says what.")
}

func (a *Admin) apiOwnChannels(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	list, err := a.store.OwnChannels(r.Context())
	if err != nil {
		a.apiOwnError(w, err)
		return
	}
	out := []apiOwnChannel{}
	for _, c := range list {
		b := ownBody(c)
		b.Picks, b.Blocks = nil, nil
		out = append(out, b)
	}
	writeJSON(w, http.StatusOK, out)
}

// apiOwnChannelID reads the path's ID.
func apiOwnChannelID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		apiError(w, http.StatusNotFound, "no_such_channel", "There is no such channel.")
		return 0, false
	}
	return id, true
}

// apiOwnChannel answers with an own channel, its picks and what it plays
// over the next hours.
func (a *Admin) apiOwnChannel(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	id, ok := apiOwnChannelID(w, r)
	if !ok {
		return
	}
	a.apiOwnAnswer(w, r, id, http.StatusOK)
}

// apiOwnAnswer answers with an own channel, as apiOwnChannel does.
func (a *Admin) apiOwnAnswer(w http.ResponseWriter, r *http.Request, id int64, status int) {
	c, err := a.store.OwnChannel(r.Context(), id)
	if err != nil {
		a.apiOwnError(w, err)
		return
	}
	b := ownBody(c)
	list, err := a.store.OwnProgrammes(r.Context(), id, a.now(), a.now().Add(6*time.Hour))
	if err != nil {
		a.apiOwnError(w, err)
		return
	}
	for _, p := range list {
		b.Programmes = append(b.Programmes, apiOwnProgramme{Start: p.Start, Stop: p.Stop, Name: p.Name, Title: p.TitleID,
			Episode: p.EpisodeID})
	}
	writeJSON(w, status, b)
}

// apiOwnSettings is what the API takes of an own channel's settings.
type apiOwnSettings struct {
	Name      *string      `json:"name"`
	Logo      *string      `json:"logo"`
	Number    *int         `json:"number"`
	Profile   *string      `json:"profile"`
	FrameRate *string      `json:"frame_rate"`
	Picks     []apiOwnPick `json:"picks"`
	Order     *string      `json:"order"`
}

// apply sets on c what s gives.
func (s apiOwnSettings) apply(c *store.OwnChannel) {
	if s.Name != nil {
		c.Name = *s.Name
	}
	if s.Logo != nil {
		c.Logo = *s.Logo
	}
	if s.Number != nil {
		c.Number = *s.Number
	}
	if s.Profile != nil {
		c.Profile = *s.Profile
	}
	if s.FrameRate != nil {
		c.Rate = *s.FrameRate
	}
}

// checkOwnLogo checks that a pack has the logo that a request gives an own
// channel, if it is a pack's.
func (a *Admin) checkOwnLogo(ctx context.Context, logo *string) error {
	if logo == nil || !store.IsPackPicture(*logo) {
		return nil
	}
	_, err := a.packLogo(ctx, *logo)
	var bad *editError
	if errors.As(err, &bad) {
		return badDevice(bad.status, "bad_channel", "%s", bad.text)
	}
	return err
}

// ownPicks turns the API's picks into the store's.
func ownPicks(list []apiOwnPick) []store.OwnPick {
	out := make([]store.OwnPick, 0, len(list))
	for _, p := range list {
		sp := store.OwnPick{Kind: p.Kind, CategoryID: p.Shelf, TitleID: p.Title, EpisodeID: p.Episode}
		if p.Season != nil {
			sp.Season = *p.Season
		} else if p.Kind == store.PickSeason {
			sp.Season = -1
		}
		out = append(out, sp)
	}
	return out
}

// apiAddOwnChannel makes an own channel, with what it plays if the body
// says.
func (a *Admin) apiAddOwnChannel(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	var body apiOwnSettings
	if !readJSON(w, r, &body) {
		return
	}
	c := store.OwnChannel{Rate: store.OwnRate24}
	body.apply(&c)
	var id int64
	err := a.checkOwnLogo(r.Context(), body.Logo)
	if err == nil {
		id, err = a.store.AddOwnChannel(r.Context(), c, a.now())
	}
	if err == nil && body.Picks != nil {
		err = a.store.SetOwnPicks(r.Context(), id, ownPicks(body.Picks), a.now())
	}
	if err == nil && body.Order != nil {
		err = a.store.SetOwnOrder(r.Context(), id, *body.Order, a.now())
	}
	if err != nil && id != 0 {
		_ = a.store.RemoveOwnChannel(r.Context(), id, a.now())
	}
	if err != nil {
		a.apiOwnError(w, err)
		return
	}
	a.log.Info("a channel of the household's own made through the API", "channel", c.Name, "profile", c.Profile,
		"frame_rate", c.Rate)
	a.ownChanged(r.Context(), id)
	a.apiOwnAnswer(w, r, id, http.StatusCreated)
}

// apiChangeOwnChannel changes an own channel's settings, and what it plays
// if the body says.
func (a *Admin) apiChangeOwnChannel(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	id, ok := apiOwnChannelID(w, r)
	if !ok {
		return
	}
	var body apiOwnSettings
	if !readJSON(w, r, &body) {
		return
	}
	c, err := a.store.OwnChannel(r.Context(), id)
	// The picks and the order are checked before the settings are saved, so
	// that a change that is refused changes nothing, and the playout and
	// the hub have nothing to be told.
	if err == nil && body.Picks != nil {
		err = a.store.CheckOwnPicks(r.Context(), ownPicks(body.Picks))
	}
	if err == nil && body.Order != nil {
		err = store.CheckOwnOrder(*body.Order)
	}
	if err == nil {
		err = a.checkOwnLogo(r.Context(), body.Logo)
	}
	if err == nil {
		body.apply(&c)
		err = a.store.ChangeOwnChannel(r.Context(), c, a.now())
	}
	if err == nil && body.Picks != nil {
		err = a.store.SetOwnPicks(r.Context(), id, ownPicks(body.Picks), a.now())
	}
	if err == nil && body.Order != nil {
		err = a.store.SetOwnOrder(r.Context(), id, *body.Order, a.now())
	}
	if err != nil {
		a.apiOwnError(w, err)
		return
	}
	a.log.Info("a channel of the household's own changed through the API", "channel", c.Name)
	a.ownChanged(r.Context(), id)
	a.apiOwnAnswer(w, r, id, http.StatusOK)
}

// apiSetOwnPicks replaces what an own channel plays.
func (a *Admin) apiSetOwnPicks(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	id, ok := apiOwnChannelID(w, r)
	if !ok {
		return
	}
	var picks []apiOwnPick
	if !readJSON(w, r, &picks) {
		return
	}
	if err := a.store.SetOwnPicks(r.Context(), id, ownPicks(picks), a.now()); err != nil {
		a.apiOwnError(w, err)
		return
	}
	a.ownChanged(r.Context(), id)
	a.apiOwnAnswer(w, r, id, http.StatusOK)
}

// apiRemoveOwnChannel removes an own channel.
func (a *Admin) apiRemoveOwnChannel(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	id, ok := apiOwnChannelID(w, r)
	if !ok {
		return
	}
	if err := a.store.RemoveOwnChannel(r.Context(), id, a.now()); err != nil {
		a.apiOwnError(w, err)
		return
	}
	if a.own != nil {
		a.own.Forget(id)
	}
	a.ownChanged(r.Context(), id)
	w.WriteHeader(http.StatusNoContent)
}

// apiOwnChoice is something that an own channel can play, as the API
// offers it.
type apiOwnChoice struct {
	ID     int64  `json:"id"`
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Year   int    `json:"year,omitempty"`
	Source string `json:"source"`
	Count  int    `json:"count,omitempty"`
}

func choiceBodies(list []store.OwnChoice) []apiOwnChoice {
	out := []apiOwnChoice{}
	for _, c := range list {
		out = append(out, apiOwnChoice{ID: c.ID, Kind: c.Kind, Name: c.Name, Year: c.Year, Source: c.Source, Count: c.Count})
	}
	return out
}

// apiOwnChoices answers with what own channels can play: the shelves of
// the library sources, the films and series whose names hold q, and, with
// series, that series' episodes.
func (a *Admin) apiOwnChoices(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	ctx := r.Context()
	var out struct {
		Shelves  []apiOwnChoice `json:"shelves"`
		Titles   []apiOwnChoice `json:"titles"`
		Episodes []struct {
			ID     int64  `json:"id"`
			Season int    `json:"season"`
			Number int    `json:"number"`
			Name   string `json:"name"`
		} `json:"episodes,omitempty"`
	}
	a.ownLists(ctx)
	shelves, err := a.store.OwnShelfChoices(ctx)
	if err != nil {
		a.apiOwnError(w, err)
		return
	}
	out.Shelves, out.Titles = choiceBodies(shelves), []apiOwnChoice{}
	if q := strings.TrimSpace(r.URL.Query().Get("q")); q != "" {
		titles, err := a.store.OwnTitleChoices(ctx, truncate(q, 100), 500)
		if err != nil {
			a.apiOwnError(w, err)
			return
		}
		out.Titles = choiceBodies(titles)
	}
	if v := r.URL.Query().Get("series"); v != "" {
		sid, err := strconv.ParseInt(v, 10, 64)
		if err == nil {
			_, err = a.store.OwnSeriesChoice(ctx, sid)
		}
		if err != nil {
			apiError(w, http.StatusNotFound, "no_such_series", "There is no such series of a library source.")
			return
		}
		var eps []store.Episode
		if a.own != nil {
			eps, err = a.own.Episodes(ctx, sid)
		} else {
			eps, err = a.store.Episodes(ctx, sid)
		}
		if err != nil {
			a.apiOwnError(w, err)
			return
		}
		for _, e := range eps {
			out.Episodes = append(out.Episodes, struct {
				ID     int64  `json:"id"`
				Season int    `json:"season"`
				Number int    `json:"number"`
				Name   string `json:"name"`
			}{e.ID, e.Season, e.Number, e.Name})
		}
	}
	writeJSON(w, http.StatusOK, out)
}
