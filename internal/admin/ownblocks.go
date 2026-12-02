// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"overscan.gureet.ca/internal/store"
)

// Orders, and blocks by time of day, of the channels of the household's
// own (D163): a channel's page chooses the order of its main list and
// lists its blocks, and each block has a page of its own, where what it
// plays is picked and its settings changed.

// ownChoice is a choice that a form offers: its value and what the page
// calls it.
type ownChoice struct {
	Value string
	Label string
}

// ownOrders are the orders that a list can play in.
var ownOrders = []ownChoice{
	{store.OrderListed, "In the order listed"},
	{store.OrderShuffled, "Shuffled"},
	{store.OrderMixed, "Shows mixed"},
}

// orderText says how a list plays, after "It plays what is picked".
func orderText(order string) string {
	switch order {
	case store.OrderShuffled:
		return "shuffled, every item once before any comes again"
	case store.OrderMixed:
		return "with its shows mixed, each show's episodes in their order"
	}
	return "in order, and then from the top again"
}

// ownDays are the days of the week, with their bits in a block's days.
var ownDays = []ownChoice{
	{"1", "Monday"}, {"2", "Tuesday"}, {"4", "Wednesday"}, {"8", "Thursday"}, {"16", "Friday"},
	{"32", "Saturday"}, {"64", "Sunday"},
}

// dayNames are the API's names of the days, by bit.
var dayNames = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}

// daysText says on which days a block plays.
func daysText(days int) string {
	switch days {
	case store.AllDays:
		return "every day"
	case 31:
		return "Monday to Friday"
	case 96:
		return "Saturday and Sunday"
	}
	var names []string
	for i, d := range ownDays {
		if days&(1<<i) != 0 {
			names = append(names, d.Label)
		}
	}
	switch len(names) {
	case 0:
		return "no day"
	case 1:
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// clock writes minutes after midnight as a time of day, such as "07:30".
func clock(m int) string { return fmt.Sprintf("%02d:%02d", m/60, m%60) }

// parseClock reads a time of day such as "07:30" as minutes after midnight.
func parseClock(s string) (int, bool) {
	h, m, ok := strings.Cut(strings.TrimSpace(s), ":")
	hh, err1 := strconv.Atoi(h)
	mm, err2 := strconv.Atoi(m)
	if !ok || err1 != nil || err2 != nil || len(m) != 2 || hh < 0 || hh > 23 || mm < 0 || mm > 59 {
		return 0, false
	}
	return hh*60 + mm, true
}

// ownBlockView is a block as the pages show it.
type ownBlockView struct {
	store.OwnBlock
	DaysText, StartText, StopText, OrderText string
	// Overnight says that it ends the next day.
	Overnight bool
}

func blockView(b store.OwnBlock) ownBlockView {
	return ownBlockView{OwnBlock: b, DaysText: daysText(b.Days), StartText: clock(b.Start), StopText: clock(b.Stop),
		OrderText: orderText(b.Order), Overnight: b.Stop <= b.Start}
}

// HasDay reports whether the block plays on the day whose bit is bit, as
// the form gives it.
func (b ownBlockView) HasDay(bit string) bool {
	n, _ := strconv.Atoi(bit)
	return b.Days&n != 0
}

// blockPath is the path of a block's page.
func blockPath(id, block int64) string {
	return ownPath(id) + "/blocks/" + strconv.FormatInt(block, 10)
}

// blockForm reads a block's settings from a form.
func blockForm(r *http.Request) (store.OwnBlock, error) {
	b := store.OwnBlock{Name: strings.TrimSpace(r.PostFormValue("name")), OnTime: r.PostFormValue("on_time") != "",
		Order: r.PostFormValue("order")}
	if b.Order == "" {
		b.Order = store.OrderListed
	}
	if err := r.ParseForm(); err != nil {
		return b, badDevice(http.StatusBadRequest, "bad_block", "The form could not be read.")
	}
	for _, d := range r.PostForm["day"] {
		n, err := strconv.Atoi(d)
		if err != nil || n <= 0 || n > store.AllDays {
			return b, badDevice(http.StatusBadRequest, "bad_block", "Choose the days of the week.")
		}
		b.Days |= n
	}
	var ok1, ok2 bool
	b.Start, ok1 = parseClock(r.PostFormValue("start"))
	b.Stop, ok2 = parseClock(r.PostFormValue("stop"))
	if !ok1 || !ok2 {
		return b, badDevice(http.StatusBadRequest, "bad_block", "A block starts and ends at a time of day, such as 07:00.")
	}
	return b, nil
}

// blockError turns the store's errors about a block into mistakes that the
// request can put right: no such block, rather than no such channel, once
// the channel was found.
func blockError(err error) error {
	if errors.Is(err, store.ErrNotFound) {
		return badDevice(http.StatusNotFound, "no_such_block", "There is no such block.")
	}
	return ownError(err)
}

// ownBlockIDs reads the channel's and the block's IDs of the path.
func ownBlockIDs(r *http.Request) (int64, int64, bool) {
	id, err1 := strconv.ParseInt(r.PathValue("id"), 10, 64)
	block, err2 := strconv.ParseInt(r.PathValue("block"), 10, 64)
	return id, block, err1 == nil && err2 == nil && id > 0 && block > 0
}

func (a *Admin) ownBlockPage(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	id, block, ok := ownBlockIDs(r)
	if !ok {
		a.notFound(w, r)
		return
	}
	a.showOwnList(w, r, s, id, block, http.StatusOK, view{})
}

// ownBlockAction answers the forms of a block's page: its settings,
// removing it, and adding, moving and taking away its picks.
func (a *Admin) ownBlockAction(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	ctx := r.Context()
	id, block, ok := ownBlockIDs(r)
	if !ok {
		a.notFound(w, r)
		return
	}
	c, err := a.store.OwnChannel(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		a.notFound(w, r)
		return
	}
	var b *store.OwnBlock
	for i := range c.Blocks {
		if c.Blocks[i].ID == block {
			b = &c.Blocks[i]
		}
	}
	if err == nil && b == nil {
		a.notFound(w, r)
		return
	}
	var notice string
	back := blockPath(id, block)
	if err == nil {
		switch action := r.PathValue("action"); action {
		case "save":
			var typed store.OwnBlock
			if typed, err = blockForm(r); err == nil {
				typed.ID = block
				if err = a.store.ChangeOwnBlock(ctx, id, typed, a.now()); err == nil {
					notice = "Saved " + typed.Name + ". The schedule is laid out again from the end of what plays now."
					a.log.Info("a block of a channel of the household's own changed in the admin", "channel", c.Name,
						"block", typed.Name)
				}
			}
		case "remove":
			if err = a.store.RemoveOwnBlock(ctx, id, block, a.now()); err == nil {
				a.log.Info("a block of a channel of the household's own removed in the admin", "channel", c.Name, "block", b.Name)
				a.ownChanged(ctx, id)
				moveTo(w, r, ownPath(id), func() {
					a.showOwnChannel(w, r, s, id, http.StatusOK, view{Notice: "Removed the block " + b.Name + "."})
				})
				return
			}
		default:
			var picks []store.OwnPick
			var ok bool
			if picks, notice, ok, err = listAction(r, action, b.Picks); !ok {
				a.notFound(w, r)
				return
			}
			if err == nil {
				err = a.store.SetOwnBlockPicks(ctx, id, block, picks, a.now())
			}
			if action == "pick" {
				back += "?" + pickerQuery(r)
			}
		}
	}
	if err == nil {
		a.ownChanged(ctx, id)
	}
	a.ownDone(w, r, s, id, block, blockError(err), notice, back)
}

// The API's paths of blocks: own-channels/{id}/blocks.

// apiOwnBlockSettings is what the API takes of a block's settings.
type apiOwnBlockSettings struct {
	Name   *string      `json:"name"`
	Days   []string     `json:"days"`
	Start  *string      `json:"start"`
	Stop   *string      `json:"stop"`
	OnTime *bool        `json:"on_time"`
	Order  *string      `json:"order"`
	Picks  []apiOwnPick `json:"picks"`
}

// apply sets on b what s gives, or says what is wrong with it.
func (s apiOwnBlockSettings) apply(b *store.OwnBlock) error {
	bad := func(text string) error { return badDevice(http.StatusBadRequest, "bad_block", "%s", text) }
	if s.Name != nil {
		b.Name = *s.Name
	}
	if s.Days != nil {
		b.Days = 0
		for _, d := range s.Days {
			i := 0
			for i < len(dayNames) && dayNames[i] != strings.ToLower(d) {
				i++
			}
			if i == len(dayNames) {
				return bad("A day is one of mon, tue, wed, thu, fri, sat and sun.")
			}
			b.Days |= 1 << i
		}
	}
	for _, t := range []struct {
		v  *string
		to *int
	}{{s.Start, &b.Start}, {s.Stop, &b.Stop}} {
		if t.v == nil {
			continue
		}
		m, ok := parseClock(*t.v)
		if !ok {
			return bad("A block starts and ends at a time of day, such as 07:00.")
		}
		*t.to = m
	}
	if s.OnTime != nil {
		b.OnTime = *s.OnTime
	}
	if s.Order != nil {
		b.Order = *s.Order
	}
	return nil
}

// apiOwnBlockError answers an error about a block, once its channel was
// found.
func (a *Admin) apiOwnBlockError(w http.ResponseWriter, err error) {
	a.apiOwnError(w, blockError(err))
}

// apiBlockOf returns the path's channel and block, or answers that there
// is none.
func (a *Admin) apiBlockOf(w http.ResponseWriter, r *http.Request) (store.OwnChannel, store.OwnBlock, bool) {
	id, ok := apiOwnChannelID(w, r)
	if !ok {
		return store.OwnChannel{}, store.OwnBlock{}, false
	}
	c, err := a.store.OwnChannel(r.Context(), id)
	if err != nil {
		a.apiOwnError(w, err)
		return store.OwnChannel{}, store.OwnBlock{}, false
	}
	block, err := strconv.ParseInt(r.PathValue("block"), 10, 64)
	for _, b := range c.Blocks {
		if err == nil && b.ID == block {
			return c, b, true
		}
	}
	apiError(w, http.StatusNotFound, "no_such_block", "There is no such block.")
	return store.OwnChannel{}, store.OwnBlock{}, false
}

// apiBlockAnswer answers with a block of a channel as it is now.
func (a *Admin) apiBlockAnswer(w http.ResponseWriter, r *http.Request, id, block int64, status int) {
	c, err := a.store.OwnChannel(r.Context(), id)
	if err != nil {
		a.apiOwnError(w, err)
		return
	}
	for _, b := range c.Blocks {
		if b.ID == block {
			writeJSON(w, status, blockBody(b))
			return
		}
	}
	apiError(w, http.StatusNotFound, "no_such_block", "There is no such block.")
}

func (a *Admin) apiOwnBlock(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	if _, b, ok := a.apiBlockOf(w, r); ok {
		writeJSON(w, http.StatusOK, blockBody(b))
	}
}

// apiAddOwnBlock adds a block to an own channel, with what it plays if the
// body says.
func (a *Admin) apiAddOwnBlock(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	id, ok := apiOwnChannelID(w, r)
	if !ok {
		return
	}
	var body apiOwnBlockSettings
	if !readJSON(w, r, &body) {
		return
	}
	if _, err := a.store.OwnChannel(r.Context(), id); err != nil {
		a.apiOwnError(w, err)
		return
	}
	b := store.OwnBlock{Order: store.OrderListed}
	if err := body.apply(&b); err != nil {
		a.apiOwnError(w, err)
		return
	}
	block, err := a.store.AddOwnBlock(r.Context(), id, b, a.now())
	if err == nil && body.Picks != nil {
		if err = a.store.SetOwnBlockPicks(r.Context(), id, block, ownPicks(body.Picks), a.now()); err != nil {
			_ = a.store.RemoveOwnBlock(r.Context(), id, block, a.now())
		}
	}
	if err != nil {
		a.apiOwnBlockError(w, err)
		return
	}
	a.log.Info("a block of a channel of the household's own added through the API", "channel_id", id, "block", b.Name)
	a.ownChanged(r.Context(), id)
	a.apiBlockAnswer(w, r, id, block, http.StatusCreated)
}

// apiChangeOwnBlock changes a block's settings, and what it plays if the
// body says.
func (a *Admin) apiChangeOwnBlock(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	c, b, ok := a.apiBlockOf(w, r)
	if !ok {
		return
	}
	var body apiOwnBlockSettings
	if !readJSON(w, r, &body) {
		return
	}
	err := body.apply(&b)
	if err == nil {
		err = a.store.ChangeOwnBlock(r.Context(), c.ID, b, a.now())
	}
	if err == nil && body.Picks != nil {
		err = a.store.SetOwnBlockPicks(r.Context(), c.ID, b.ID, ownPicks(body.Picks), a.now())
	}
	if err != nil {
		a.apiOwnBlockError(w, err)
		return
	}
	a.ownChanged(r.Context(), c.ID)
	a.apiBlockAnswer(w, r, c.ID, b.ID, http.StatusOK)
}

// apiSetOwnBlockPicks replaces what a block plays.
func (a *Admin) apiSetOwnBlockPicks(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	c, b, ok := a.apiBlockOf(w, r)
	if !ok {
		return
	}
	var picks []apiOwnPick
	if !readJSON(w, r, &picks) {
		return
	}
	if err := a.store.SetOwnBlockPicks(r.Context(), c.ID, b.ID, ownPicks(picks), a.now()); err != nil {
		a.apiOwnBlockError(w, err)
		return
	}
	a.ownChanged(r.Context(), c.ID)
	a.apiBlockAnswer(w, r, c.ID, b.ID, http.StatusOK)
}

// apiRemoveOwnBlock removes a block.
func (a *Admin) apiRemoveOwnBlock(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	c, b, ok := a.apiBlockOf(w, r)
	if !ok {
		return
	}
	if err := a.store.RemoveOwnBlock(r.Context(), c.ID, b.ID, a.now()); err != nil {
		a.apiOwnBlockError(w, err)
		return
	}
	a.ownChanged(r.Context(), c.ID)
	w.WriteHeader(http.StatusNoContent)
}
