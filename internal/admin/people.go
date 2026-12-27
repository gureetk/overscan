// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"overscan.gureet.ca/internal/store"
)

// The People tab (D190): a page for each person, which the store calls an
// account, with their devices, what they get and what a TV app asks for; the
// device that is open at its right; adding a device or a person; messages to
// the TVs; the TV apps that are let in; and the devices that were turned
// away. The list at the side leads to them all.

// The pages of the People tab.
const (
	pagePerson   = "person"
	pageNew      = "new"      // adding a person
	pageAdd      = "add"      // adding a device
	pageMessages = "messages" // messages to the TVs
	pageApps     = "apps"     // which TV apps are let in
	pageAway     = "away"     // the devices turned away
)

// peopleView is what a page of the People tab shows. A form carries its
// address, so that the answer is the same page.
type peopleView struct {
	Page   string
	Person int64  // whose page, or whom a device is added for; 0 for none
	Device string // the MAC address of the device open at the page's right
	App    bool   // on the page that adds a device: a TV app
}

// peoplePaths are the pages that are nobody's in particular.
var peoplePaths = map[string]string{
	pageNew: "/admin/accounts/new", pageAdd: "/admin/devices/new", pageMessages: "/admin/messages",
	pageApps: "/admin/accounts/outputs", pageAway: "/admin/devices/away",
}

// accountPath is the address of a person's page.
func accountPath(id int64) string { return "/admin/accounts/" + strconv.FormatInt(id, 10) }

// URL returns the view's address.
func (v peopleView) URL() string {
	q := url.Values{}
	path := accountPath(max(v.Person, householdAccount))
	if v.Page != pagePerson {
		path = peoplePaths[v.Page]
	}
	switch {
	case v.Page == pagePerson && v.Device != "":
		q.Set("device", v.Device)
	case v.Page == pageMessages && v.Device != "":
		q.Set("to", v.Device)
	case v.Page == pageAdd:
		if v.App {
			q.Set("app", "1")
		}
		if v.Person > 0 {
			q.Set("for", strconv.FormatInt(v.Person, 10))
		}
	}
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	return path
}

// PageURL returns the address of a page of the tab, for the templates.
func (v peopleView) PageURL(page string) string {
	next := peopleView{Page: page}
	if page == pageAdd {
		next.Person = v.Person
	}
	return next.URL()
}

// WayURL returns the address of the page that adds a device, with the way
// for a TV app or for a TV box.
func (v peopleView) WayURL(app bool) string {
	return peopleView{Page: pageAdd, Person: v.Person, App: app}.URL()
}

// Closed returns the address of the page with no device open.
func (v peopleView) Closed() string {
	v.Device = ""
	return v.URL()
}

// peopleViewOf reads a view from its address, as a form carries it; ok is
// false if it is none of the tab's.
func peopleViewOf(address string) (v peopleView, ok bool) {
	u, err := url.Parse(address)
	if err != nil {
		return v, false
	}
	return viewAt(u.Path, u.Query())
}

func viewAt(path string, q url.Values) (v peopleView, ok bool) {
	mac := func(key string) string {
		m, err := store.ParseMAC(q.Get(key))
		if err != nil {
			return ""
		}
		return m
	}
	for page, at := range peoplePaths {
		if at != path {
			continue
		}
		v.Page = page
		switch page {
		case pageAdd:
			v.App = q.Get("app") != ""
			if id, err := strconv.ParseInt(q.Get("for"), 10, 64); err == nil && id > 0 {
				v.Person = id
			}
		case pageMessages:
			v.Device = mac("to")
		}
		return v, true
	}
	id, err := strconv.ParseInt(strings.TrimPrefix(path, "/admin/accounts/"), 10, 64)
	if err != nil || id <= 0 {
		return peopleView{}, false
	}
	return peopleView{Page: pagePerson, Person: id, Device: mac("device")}, true
}

// peopleTyped is what was typed into a form that was refused, and what a form
// gives to show once.
type peopleTyped struct {
	Name        string // a person's, or a profile's
	Code        string
	MAC         string
	Label       string
	NewPerson   string
	Username    string
	Message     string
	MessageTo   string
	NewPassword string // of a login just saved
	Part        string // the part of a person's page that says what came of its form
}

// personLink is a person in the list at the side.
type personLink struct {
	ID       int64
	Name     string
	Watching int // how many of their devices and TV apps play
	Ended    bool
	Current  bool
}

// URL is the address of the person's page.
func (p personLink) URL() string { return accountPath(p.ID) }

// peopleSide is the list at the side of the tab's pages.
type peopleSide struct {
	View    peopleView
	People  []personLink
	Waiting []deviceRow
	Away    int // how many devices were turned away
}

// WaitingText names those that wait to join, for the pages that show no list
// at their side, "" if nobody does.
func (s peopleSide) WaitingText() string {
	switch n := len(s.Waiting); n {
	case 0:
		return ""
	case 1:
		if m := s.Waiting[0].Model; m != "" {
			return "A " + m + " wants to join"
		}
		return "A device wants to join"
	default:
		return upperFirst(inWords(n)) + " devices want to join"
	}
}

// peopleData is what the pages of the People tab show: the list at their
// side, and the one page that is open.
type peopleData struct {
	Side     peopleSide
	View     peopleView
	Accounts []store.Account
	Typed    peopleTyped
	Now      time.Time
	Panel    *devicePanel
	// Person is whose page it is, or whom a TV app is added for.
	Person *personData
	Add    *addDeviceData
	// Lineups are the playlists that a new person can start with.
	Lineups  []store.LineupInfo
	Messages *messagesData
	Apps     *appsData
	Away     []deviceRow

	devices []store.Device
	on      []onRow
}

// Waiting are the devices that wait to join.
func (d peopleData) Waiting() []deviceRow { return d.Side.Waiting }

// peopleData reads what every page of the tab shows.
func (a *Admin) peopleData(ctx context.Context, pv peopleView) (peopleData, error) {
	d := peopleData{View: pv, Now: a.now(), Side: peopleSide{View: pv}}
	var err error
	if d.Accounts, err = a.store.Accounts(ctx); err != nil {
		return d, err
	}
	if d.devices, err = a.store.Devices(ctx); err != nil {
		return d, err
	}
	names := map[int64]string{}
	for _, acct := range d.Accounts {
		names[acct.ID] = acct.Name
	}
	for _, dev := range d.devices {
		row := deviceRow{Device: dev, Account: names[dev.AccountID], Now: d.Now}
		if dev.State == store.DevicePending || dev.PairingCode != "" {
			d.Side.Waiting = append(d.Side.Waiting, row)
		}
		if dev.State == store.DeviceBlocked {
			d.Side.Away++
			d.Away = append(d.Away, row)
		}
	}
	// The one that asked last is most likely the one being set up.
	slices.SortStableFunc(d.Side.Waiting, func(a, b deviceRow) int { return b.LastSeen.Compare(a.LastSeen) })
	if d.on, err = a.onNow(ctx, newTimeline(d.Now.Add(-time.Hour), d.Now, 3), d.devices, d.Accounts); err != nil {
		return d, err
	}
	d.on = slices.DeleteFunc(d.on, func(r onRow) bool { return r.Record != 0 || r.Stream == "" })
	watching := map[int64]int{}
	for _, r := range d.on {
		watching[r.Account]++
	}
	for _, acct := range d.Accounts {
		d.Side.People = append(d.Side.People, personLink{ID: acct.ID, Name: acct.Name, Watching: watching[acct.ID],
			Ended: acct.Ended(d.Now), Current: pv.Page == pagePerson && pv.Person == acct.ID})
	}
	return d, nil
}

// personDevice is a device in the list of a person's page.
type personDevice struct {
	deviceRow
	On   *onRow // what it plays, nil for nothing
	Open bool
	View peopleView
}

// OpenURL is the address of the page with the device open.
func (d personDevice) OpenURL() string {
	return peopleView{Page: pagePerson, Person: d.AccountID, Device: d.MAC}.URL()
}

// Name is what the pages call the device: its label, or its MAC address.
func (r deviceRow) Name() string { return cmp.Or(r.Label, r.MAC) }

// What says what the device is, as it says itself.
func (r deviceRow) What() string { return cmp.Or(r.Model, "A device of unknown model") }

// seenOn is how long after its last request a device is taken to be on: a
// box asks for something every few minutes.
const seenOn = 10 * time.Minute

// SeenText says whether the device is on, or since when it is not.
func (r deviceRow) SeenText() string {
	switch {
	case r.LastSeen.IsZero():
		return "Has not connected yet"
	case r.Now.Sub(r.LastSeen) < seenOn:
		return "On, and playing nothing"
	}
	return "Off since " + sinceText(r.LastSeen, r.Now)
}

// sinceText names a time that is over, seen from now: a clock time today,
// else a day.
func sinceText(t, now time.Time) string {
	switch day := dayText(t, now); day {
	case "Today", "Tonight":
		return clockText(t)
	case "Yesterday":
		return "yesterday"
	default:
		return day
	}
}

// personData is what a person's page shows, but for the list of devices of
// the page that adds a TV app.
type personData struct {
	accountRow
	Devices  []personDevice
	Players  []onRow // what their TV apps play
	Profiles []store.Profile
	InUse    int // how many streams they play now
	Lineups  []store.LineupInfo
	Themes   []store.Theme
	// StreamChoices are the limits that the page offers.
	StreamChoices []int
	// OutputProfiles are the output profiles that the page offers (D110),
	// and TranscodeNote says why they would convert nothing now.
	OutputProfiles []profileOption
	TranscodeNote  string
	// Sources are the server's sources, which each person may have or not
	// (D114), and SourceText names those that they have.
	Sources    []sourceRow
	SourceText string
	// AppsOn says that TV apps are let in at all (D103).
	AppsOn bool
	// NewLogin suggests a password for a login that is made.
	NewLogin string
}

// AppsText says when their TV apps were last let in, "" while none has been.
func (p personData) AppsText(now time.Time) string {
	at := p.LoginUsed
	if p.LinksUsed.After(at) {
		at = p.LinksUsed
	}
	if at.IsZero() || !p.Outputs.M3U && !p.Outputs.Xtream {
		return ""
	}
	return "Last used " + usedText(at, now)
}

// LoginText and LinksText say when the login and the links were last used.
func (p personData) LoginText(now time.Time) string { return firstUse(p.LoginUsed, now) }

// LinksText is LoginText for the links.
func (p personData) LinksText(now time.Time) string { return firstUse(p.LinksUsed, now) }

func firstUse(at, now time.Time) string {
	if at.IsZero() {
		return "Not used yet."
	}
	return "Last used " + usedText(at, now) + "."
}

// usedText says when something was last used. Uses are noted ten minutes
// apart, so one within an hour says no more than that.
func usedText(at, now time.Time) string {
	if d := now.Sub(at); d < time.Hour {
		return "within the hour"
	}
	return whenText(at, now)
}

// LoginName suggests a user name for a login, from the person's name.
func (p personData) LoginName() string {
	var b strings.Builder
	for _, r := range strings.ToLower(p.Name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == ' ' && b.Len() > 0:
			b.WriteByte('.')
		}
	}
	return strings.Trim(b.String(), ".")
}

// madeUpPassword makes a password that is easy to read out and to type with a
// remote: twelve letters and digits that look like no others, in groups of
// four. They hold 59 random bits.
func madeUpPassword() string {
	const from = "abcdefghjkmnpqrstuvwxyz23456789"
	raw := make([]byte, 64)
	_, _ = rand.Read(raw)
	var b strings.Builder
	n := 0
	for _, c := range raw {
		if int(c) >= 256-256%len(from) || n == 12 {
			continue // which would favour the first letters
		}
		if n > 0 && n%4 == 0 {
			b.WriteByte('-')
		}
		b.WriteByte(from[int(c)%len(from)])
		n++
	}
	return b.String()
}

// personData reads what a person's page shows, or returns the store's
// ErrNotFound if there is no such account. base is the server's address as
// TV apps reach it.
func (a *Admin) personData(ctx context.Context, d peopleData, id int64, base string) (*personData, error) {
	i := slices.IndexFunc(d.Accounts, func(acct store.Account) bool { return acct.ID == id })
	if i < 0 {
		return nil, store.ErrNotFound
	}
	p := &personData{accountRow: a.accountRow(ctx, d.Accounts[i], base), StreamChoices: []int{1, 2, 3, 4, 5, 6, 8, 10}, OutputProfiles: a.profileOptions(ctx)}
	for _, dev := range d.devices {
		if dev.State != store.DeviceApproved || dev.AccountID != id {
			continue
		}
		pd := personDevice{deviceRow: deviceRow{Device: dev, Account: p.Name, Now: d.Now}, Open: d.View.Device == dev.MAC, View: d.View}
		if i := slices.IndexFunc(d.on, func(r onRow) bool { return r.Device == dev.ID }); i >= 0 {
			pd.On = &d.on[i]
		}
		p.Devices = append(p.Devices, pd)
	}
	slices.SortStableFunc(p.Devices, func(a, b personDevice) int {
		return cmp.Or(cmp.Compare(strings.ToLower(a.Name()), strings.ToLower(b.Name())), cmp.Compare(a.MAC, b.MAC))
	})
	for _, r := range d.on {
		if r.Account == id {
			p.InUse++
			if r.Player {
				p.Players = append(p.Players, r)
			}
		}
	}
	var err error
	if p.Profiles, err = a.store.Profiles(ctx, id); err != nil {
		return nil, err
	}
	if p.Lineups, err = a.store.Lineups(ctx); err != nil {
		return nil, err
	}
	if p.Themes, err = a.store.Themes(ctx); err != nil {
		return nil, err
	}
	if p.TranscodeNote, err = a.transcodeNote(ctx); err != nil {
		return nil, err
	}
	sources, err := a.accountSources(ctx)
	if err != nil {
		return nil, err
	}
	for _, src := range sources {
		p.Sources = append(p.Sources, sourceRow{Source: src})
	}
	if p.SourceText, err = a.sourceNames(ctx, p.accountRow.Sources); err != nil {
		return nil, err
	}
	p.SourceText = upperFirst(p.SourceText)
	if p.AppsOn, err = a.store.Outputs(ctx); err != nil {
		return nil, err
	}
	if p.Username == "" {
		p.NewLogin = madeUpPassword()
	}
	return p, nil
}

// devicePanel is the device open at the right of a person's page.
type devicePanel struct {
	personDevice
	CSRF     string
	Accounts []store.Account
	// Profiles are its person's, which it can play as (D94).
	Profiles []store.Profile
	// OutputProfiles are the output profiles that it can have of its own
	// (D110); none while this server converts nothing and it has none.
	OutputProfiles []profileOption
	// Check is what a playback check found that the device plays films by
	// (D70); nil if none.
	Check *checkView
	// Error and Notice say what came of its form.
	Error, Notice string
}

// devicePanel reads what the panel of a device shows, nil if the person has
// no such device.
func (a *Admin) devicePanel(ctx context.Context, d peopleData, csrf string) (*devicePanel, error) {
	if d.Person == nil {
		return nil, nil
	}
	i := slices.IndexFunc(d.Person.Devices, func(dev personDevice) bool { return dev.MAC == d.View.Device })
	if i < 0 {
		return nil, nil
	}
	p := &devicePanel{personDevice: d.Person.Devices[i], CSRF: csrf, Accounts: d.Accounts, Profiles: d.Person.Profiles}
	converts, err := a.liveTranscodes(ctx)
	if err != nil {
		return nil, err
	}
	if converts || p.OutputProfile != "" {
		p.OutputProfiles = d.Person.OutputProfiles
	}
	checks, err := a.store.PlaybackChecks(ctx)
	if err != nil {
		return nil, err
	}
	p.Check = checkFor(p.Device, d.devices, checks)
	return p, nil
}

// addDeviceData is what the page that adds a device shows.
type addDeviceData struct {
	// Portal is the address that a MAG box takes as its portal, and
	// AppPortal the one for apps that work as one.
	Portal, AppPortal string
	Found             *deviceRow // the box that shows the code typed
}

// messagesData is what the page of messages shows (D96).
type messagesData struct {
	Boxes []deviceRow // the approved devices that run Overscan's page
	Sent  []messageRow
	To    string
}

// appsData is what the page of TV apps shows (D103).
type appsData struct {
	On, Anywhere bool
	People       []personData
}

// showPeople renders a page of the People tab, with v's error or notice.
func (a *Admin) showPeople(w http.ResponseWriter, r *http.Request, s store.AdminSession, status int, pv peopleView, v view, typed peopleTyped) {
	d, page, title, err := a.peoplePage(r, pv, s.CSRFToken, typed)
	switch {
	case errors.Is(err, store.ErrNotFound):
		a.notFound(w, r)
		return
	case err != nil:
		a.log.Error("cannot show the people", "error", err)
		a.message(w, r, http.StatusInternalServerError, "Something went wrong", "The server's log says what.", &s)
		return
	}
	if d.Panel != nil {
		// What came of the form is said where it was sent from.
		d.Panel.Error, d.Panel.Notice, v.Error, v.Notice = v.Error, v.Notice, "", ""
	}
	if r.Method == http.MethodPost && r.Header.Get("HX-Request") == "true" && w.Header().Get("HX-Push-Url") == "" {
		w.Header().Set("HX-Replace-Url", d.View.URL())
	}
	v.Title, v.Section, v.Session, v.Data = title, "people", &s, d
	a.render(w, r, status, page, v)
}

// peoplePage reads what a page of the tab shows, and returns its template and
// its title.
func (a *Admin) peoplePage(r *http.Request, pv peopleView, csrf string, typed peopleTyped) (d peopleData, page, title string, err error) {
	ctx := r.Context()
	base := portalBase(r.Host, a.support.Listen)
	if d, err = a.peopleData(ctx, pv); err != nil {
		return d, "", "", err
	}
	d.Typed = typed
	switch pv.Page {
	case pageNew:
		d.Lineups, err = a.store.Lineups(ctx)
		return d, "person-new", "Add a person", err
	case pageAdd:
		d.Add = &addDeviceData{Portal: base + "/c/", AppPortal: base + "/stalker_portal/c/"}
		if base == "" {
			d.Add.Portal, d.Add.AppPortal = "", ""
		}
		if typed.Code != "" {
			d.Add.Found = d.waitingWith(typed.Code)
		}
		if pv.App {
			if pv.Person == 0 {
				d.View.Person = householdAccount
				d.Side.View = d.View
			}
			d.Person, err = a.personData(ctx, d, d.View.Person, base)
		}
		return d, "device-new", "Add a device", err
	case pageMessages:
		d.Messages = &messagesData{To: cmp.Or(typed.MessageTo, pv.Device)}
		names := map[int64]string{}
		for _, acct := range d.Accounts {
			names[acct.ID] = acct.Name
		}
		for _, dev := range d.devices {
			if dev.State == store.DeviceApproved && dev.Paired() {
				d.Messages.Boxes = append(d.Messages.Boxes, deviceRow{Device: dev, Account: names[dev.AccountID], Now: d.Now})
			}
		}
		d.Messages.Sent, err = a.messageRows(ctx)
		return d, "messages", "Message the TVs", err
	case pageApps:
		d.Apps, err = a.appsData(ctx, d, base)
		return d, "apps", "TV apps", err
	case pageAway:
		return d, "devices-away", "Turned away", nil
	}
	if d.Person, err = a.personData(ctx, d, pv.Person, base); err != nil {
		return d, "", "", err
	}
	if d.Panel, err = a.devicePanel(ctx, d, csrf); err != nil {
		return d, "", "", err
	}
	if d.Panel == nil {
		d.View.Device = ""
		d.Side.View = d.View
	}
	return d, "person", d.Person.Name, nil
}

// waitingWith returns the box that waits with a pairing code, nil if none
// does.
func (d peopleData) waitingWith(code string) *deviceRow {
	for i, w := range d.Side.Waiting {
		if w.PairingCode != "" && w.PairingCode == code {
			return &d.Side.Waiting[i]
		}
	}
	return nil
}

func (a *Admin) appsData(ctx context.Context, d peopleData, base string) (*appsData, error) {
	out := &appsData{}
	var err error
	if out.On, err = a.store.Outputs(ctx); err != nil {
		return nil, err
	}
	if out.Anywhere, err = a.store.OutputsAnywhere(ctx); err != nil {
		return nil, err
	}
	for _, acct := range d.Accounts {
		out.People = append(out.People, personData{accountRow: a.accountRow(ctx, acct, base)})
	}
	return out, nil
}

// The pages.

// peoplePageAt serves a page of the tab at its own address.
func (a *Admin) peoplePageAt(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	pv, ok := viewAt(r.URL.Path, r.URL.Query())
	if !ok {
		a.notFound(w, r)
		return
	}
	a.showPeople(w, r, s, http.StatusOK, pv, view{}, peopleTyped{})
}

// devicesWaiting shows the devices that wait, for the page that adds one to
// refresh that part of itself.
func (a *Admin) devicesWaiting(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	a.peopleFragment(w, r, s, "device-new", "waiting-refresh", peopleView{Page: pageAdd}, peopleTyped{})
}

// deviceFound says which box shows the code that is being typed.
func (a *Admin) deviceFound(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	code := strings.Join(strings.Fields(r.URL.Query().Get("code")), "")
	a.peopleFragment(w, r, s, "device-new", "found", peopleView{Page: pageAdd}, peopleTyped{Code: truncate(code, 6)})
}

// devicePanelPage serves a device's panel, for htmx to put beside its
// person's page.
func (a *Admin) devicePanelPage(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	d, err := a.store.Device(r.Context(), r.PathValue("mac"))
	if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrInvalidMAC) || err == nil && d.State != store.DeviceApproved {
		a.notFound(w, r)
		return
	}
	if err != nil {
		a.log.Error("cannot show a device", "error", err)
		http.Error(w, "Something went wrong; the server's log says what.", http.StatusInternalServerError)
		return
	}
	a.peopleFragment(w, r, s, "person", "device-panel-fragment", peopleView{Page: pagePerson, Person: d.AccountID, Device: d.MAC}, peopleTyped{})
}

func (a *Admin) peopleFragment(w http.ResponseWriter, r *http.Request, s store.AdminSession, page, part string, pv peopleView, typed peopleTyped) {
	d, _, _, err := a.peoplePage(r, pv, s.CSRFToken, typed)
	if errors.Is(err, store.ErrNotFound) {
		a.notFound(w, r)
		return
	}
	if err != nil {
		a.log.Error("cannot show the people", "error", err)
		http.Error(w, "Something went wrong; the server's log says what.", http.StatusInternalServerError)
		return
	}
	a.fragment(w, r, http.StatusOK, page, part, view{Section: "people", Session: &s, Data: d})
}

// peopleBack returns the page that a form of the tab was sent from, or or if
// it does not say.
func peopleBack(r *http.Request, or peopleView) peopleView {
	if v, ok := peopleViewOf(r.PostFormValue("back")); ok {
		return v
	}
	return or
}

// pageText is a mistake in the words of the pages, which speak of people. The
// API speaks of accounts, and shares the rest.
func pageText(e *deviceError) string {
	switch e.code {
	case "bad_name":
		if strings.HasPrefix(e.text, "A profile") {
			return e.text
		}
		return fmt.Sprintf("A name has 1 to %d characters, and is not somebody else's.", store.MaxAccountName)
	case "no_such_account":
		return "There is no such person any more."
	case "no_account":
		return "Choose whose it is."
	case "too_many_accounts":
		return fmt.Sprintf("A server can have at most %d people.", store.MaxAccounts)
	case "household":
		return "The first person cannot be removed."
	case "has_devices":
		return "They have devices: give those to someone else, or remove them, first."
	case "username_taken":
		return "Someone else has this user name."
	case "bad_streams":
		return fmt.Sprintf("Choose from 1 to %d streams at once, or no limit.", store.MaxAccountStreams)
	case "too_many_profiles":
		return fmt.Sprintf("A person can have at most %d profiles.", store.MaxProfiles)
	case "last_profile":
		return "The only profile of a person cannot be removed."
	}
	return e.text
}

// peopleDone answers a form of the tab: with htmx, the page at once with what
// was done; without, a redirect to it; after a mistake, the page with what
// went wrong and what was typed.
func (a *Admin) peopleDone(w http.ResponseWriter, r *http.Request, s store.AdminSession, pv peopleView, err error, notice string, typed peopleTyped) {
	var bad *deviceError
	var badEditErr *editError
	switch {
	case errors.As(err, &bad) && bad.code == "no_such_account":
		// Removed meanwhile, as from another tab: the page has gone.
		a.showPeople(w, r, s, bad.status, peopleView{Page: pagePerson, Person: householdAccount}, view{Error: pageText(bad)}, peopleTyped{})
	case errors.As(err, &bad):
		a.showPeople(w, r, s, bad.status, pv, view{Error: pageText(bad)}, typed)
	case errors.As(err, &badEditErr):
		a.showPeople(w, r, s, badEditErr.status, pv, view{Error: badEditErr.text}, typed)
	case err != nil:
		a.log.Error("cannot make a change on People", "error", err)
		a.showPeople(w, r, s, http.StatusInternalServerError, pv, view{Error: "Something went wrong; the server's log says what."}, typed)
	case r.Header.Get("HX-Request") == "true":
		a.showPeople(w, r, s, http.StatusOK, pv, view{Notice: notice}, peopleTyped{Part: typed.Part, NewPassword: typed.NewPassword})
	default:
		http.Redirect(w, r, pv.URL(), http.StatusSeeOther)
	}
}

// moveTo answers a form after which another page is the one to see, at
// path: with htmx, show writes that page and the address bar takes its
// path; without, the browser is sent there.
func moveTo(w http.ResponseWriter, r *http.Request, path string, show func()) {
	if r.Header.Get("HX-Request") != "true" {
		http.Redirect(w, r, path, http.StatusSeeOther)
		return
	}
	w.Header().Set("HX-Push-Url", path)
	show()
}

// personMove shows the page of a person that a form leads to.
func (a *Admin) personMove(w http.ResponseWriter, r *http.Request, s store.AdminSession, id int64, notice string) {
	pv := peopleView{Page: pagePerson, Person: id}
	moveTo(w, r, pv.URL(), func() { a.showPeople(w, r, s, http.StatusOK, pv, view{Notice: notice}, peopleTyped{}) })
}
