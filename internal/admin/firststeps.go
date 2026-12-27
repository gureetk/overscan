// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
)

// The first steps (D200): on a new server, Home leads from where the TV
// comes from to the first TV that shows it, a step at a time. Each step is
// done once what it asks for is there, however it came there, and the steps
// go once the administrator is through with them or leaves them.

// The steps, in their order.
const (
	stepSource = 1 + iota
	stepTake
	stepTV
	stepPIN
)

// firstSteps is what the page of the first steps shows.
type firstSteps struct {
	Step int // the one that is open; those before it are done
	Now  time.Time

	Form sourceForm // where the TV comes from

	// Source is the source that is read, or whose categories are chosen, or
	// else the first one; nil until there is one. Names names them all.
	Source *sourcePage
	Names  string
	// Take are the categories of channels to choose from, once they are
	// read.
	Take *categoriesData

	Waiting  []deviceRow // the devices that wait to join
	Accounts []store.Account
	Portal   string // what a box takes as its portal
	Typed    peopleTyped
	Joined   string // who is in: devices, or a TV app's login
	PIN      bool
}

// Reads reports whether the page waits for a read of the source, so that it
// looks again soon.
func (d firstSteps) Reads() bool { return d.Step == stepTake && d.Take == nil }

// SourceText says what was added.
func (d firstSteps) SourceText() string {
	if d.Source == nil {
		return ""
	}
	if d.Names != d.Source.Name {
		return "From " + d.Names + "."
	}
	text := upperFirst(kindText(d.Source.Type)) + ", which Overscan calls " + d.Source.Name + "."
	if d.Source.EndsText() != "" {
		text += " " + d.Source.EndsText() + "."
	}
	return text
}

// TakenText says what the source brings, once that is settled.
func (d firstSteps) TakenText() string {
	if d.Source == nil {
		return ""
	}
	if d.Source.LibraryOnly() {
		return "Every film and series of " + d.Source.Name + ". TVs find them under Movies and Series."
	}
	for _, b := range d.Source.Brings {
		if b.Kind.Kind != store.KindLive {
			continue
		}
		n, text := d.Source.Channels, ""
		switch {
		case b.Items > n:
			text = count(n) + " of " + count(b.Items) + " channels"
		case n > 1:
			text = "All " + count(n) + " channels"
		case n == 1:
			text = "One channel"
		default:
			text = "No channels"
		}
		if b.In > 1 {
			text += ", in " + count(b.In) + " categories"
		}
		return text + "."
	}
	return ""
}

// firstSourceNames are what the first source is called, by its type.
var firstSourceNames = map[string]string{source.TypeJellyfin: "jellyfin", source.TypePlex: "plex", source.TypeFolder: "films"}

// firstStepsData reads how far the steps are; done reports whether all are.
func (a *Admin) firstStepsData(ctx context.Context) (d firstSteps, done bool, err error) {
	d.Now, d.Form = a.now(), newSourceForm()
	d.Form.First = true
	srcs, err := a.store.Sources(ctx)
	if err != nil {
		return d, false, err
	}
	// The source of the recordings is Overscan's own.
	srcs = slices.DeleteFunc(srcs, func(s store.Source) bool { return s.Type == source.TypeFolder && s.Name == recordingSourceName })
	taken := len(srcs) > 0
	var names []string
	for _, src := range srcs {
		names = append(names, src.Name)
		if !taken {
			continue // the page is about the one before
		}
		p, err := a.sourcePage(ctx, src.ID)
		if err != nil {
			return d, false, err
		}
		taken = p.LibraryOnly() || p.Channels > 0 || !p.Unread() && p.RefreshError == "" && !p.ChooseFirst()
		if d.Source == nil || !taken {
			d.Source = &p
		}
	}
	d.Names = andList(names)
	if p := d.Source; p != nil && p.ChooseFirst() {
		k, _ := kindOf(p.Source, "live")
		take, err := a.categoriesData(ctx, p.Source, k)
		if err != nil {
			return d, false, err
		}
		d.Take = &take
	}

	devices, err := a.store.Devices(ctx)
	if err != nil {
		return d, false, err
	}
	var in []string
	for _, dev := range devices {
		switch {
		case dev.State == store.DevicePending || dev.PairingCode != "":
			d.Waiting = append(d.Waiting, deviceRow{Device: dev, Now: d.Now})
		case dev.State == store.DeviceApproved:
			in = append(in, cmp.Or(dev.Label, dev.MAC))
		}
	}
	slices.SortStableFunc(d.Waiting, func(a, b deviceRow) int { return b.LastSeen.Compare(a.LastSeen) })
	d.Waiting = d.Waiting[:min(len(d.Waiting), shownWaiting)]
	if d.Accounts, err = a.store.Accounts(ctx); err != nil {
		return d, false, err
	}
	for _, acct := range d.Accounts {
		if acct.ID == householdAccount {
			d.PIN = acct.PINHash != ""
		}
		if len(in) == 0 && (acct.Username != "" || acct.HasToken) {
			d.Joined = "A TV app can sign in as " + acct.Name + "."
		}
	}
	if len(in) > 0 {
		d.Joined = shortList(in, 3) + map[bool]string{true: " is in.", false: " are in."}[len(in) == 1]
	}

	switch {
	case len(srcs) == 0:
		d.Step = stepSource
	case !taken:
		d.Step = stepTake
	case d.Joined == "":
		d.Step = stepTV
	default:
		d.Step = stepPIN
	}
	return d, d.Step == stepPIN && d.PIN, nil
}

// showFirstSteps shows the first steps in place of Home, with v's alerts,
// and reports whether it did: a server whose steps are done shows Home. Form
// is what step 1 sent and could not be used, nil for an empty one.
func (a *Admin) showFirstSteps(w http.ResponseWriter, r *http.Request, s store.AdminSession, status int, form *sourceForm, v view) (bool, error) {
	ctx := r.Context()
	if first, err := a.store.FirstSteps(ctx); err != nil || !first {
		return false, err
	}
	d, done, err := a.firstStepsData(ctx)
	if err != nil {
		return false, err
	}
	if done {
		return false, a.store.EndFirstSteps(ctx)
	}
	if form != nil {
		d.Form = *form
	}
	if d.Step == stepTV {
		if base := portalBase(r.Host, a.support.Listen); base != "" {
			d.Portal = base + "/c/"
		}
		d.Typed = peopleTyped{Code: truncate(r.PostFormValue("code"), 6), Label: truncate(r.PostFormValue("label"), 400)}
	}
	v.Title, v.Section, v.Session, v.Data = "Home", "home", &s, d
	a.render(w, r, status, "first-steps", v)
	return true, nil
}

// firstSourceForm is step 1: it tests the source that the form describes,
// and adds it if it can be read. Of its channels, it brings those of the
// categories that step 2 has ticked.
func (a *Admin) firstSourceForm(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	ctx := r.Context()
	form := newSourceForm()
	err := a.parseUploadForm(r, playlistFiles)
	if err == nil {
		form.Settings, err = formSettings(r, form.Settings)
		form.Upload, err = a.sourceUpload(r, &form.Settings, err)
	}
	form.First = true
	if err == nil {
		form.Settings.Name = firstSourceName(form.Settings.Type)
		_, err = a.testSource(ctx, 0, form.Settings)
	}
	if err == nil {
		var kinds []categoryKind
		if form.Settings.HasChannels() {
			kinds = categoryKinds[:1]
		}
		_, err = a.addSourceTicked(ctx, form.Settings, kinds)
	}
	if err != nil {
		status, text := a.sourceMistake(err, "a source")
		a.firstStepsDone(w, r, s, status, &form, view{Error: text})
		return
	}
	a.homeDone(w, r, s, nil, "Added. Overscan can read it.")
}

// firstSourceName is what the first source of a type is called.
func firstSourceName(kind string) string {
	if name := firstSourceNames[kind]; name != "" {
		return name
	}
	return "main"
}

// firstStepsDone shows the steps with what went wrong, or Home where they
// are over.
func (a *Admin) firstStepsDone(w http.ResponseWriter, r *http.Request, s store.AdminSession, status int, form *sourceForm, v view) {
	shown, err := a.showFirstSteps(w, r, s, status, form, v)
	switch {
	case err != nil:
		a.homeFailed(w, r, s, err)
	case !shown:
		a.showHome(w, r, s, status, v)
	}
}

// firstTakeForm is step 2: the source brings the channels of the ticked
// categories, or of every one.
func (a *Admin) firstTakeForm(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	ctx := r.Context()
	id, err := strconv.ParseInt(r.PostFormValue("source"), 10, 64)
	if err != nil {
		a.notFound(w, r)
		return
	}
	src, err := a.store.Source(ctx, id)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			a.log.Error("cannot read a source", "error", err)
		}
		a.notFound(w, r)
		return
	}
	k, ok := kindOf(src, "live")
	if !ok {
		a.notFound(w, r)
		return
	}
	only := r.PostFormValue("every") == ""
	change := apiCategoriesChange{OnlyTicked: &only}
	if only {
		change.Ticked = formTicks(r.PostForm)
		if !slices.Contains(slices.Collect(maps.Values(change.Ticked)), true) {
			a.homeDone(w, r, s, badEdit(http.StatusBadRequest, "no_categories", "Tick at least one category, or take them all."), "")
			return
		}
	}
	if _, err = a.changeCategories(ctx, src, k, change); err == nil {
		_, _, err = a.readCategories(ctx, src, k)
	}
	a.homeDone(w, r, s, err, "")
}

// formTicks reads which of the categories that a form listed are ticked.
func formTicks(form url.Values) map[string]bool {
	ticks := map[string]bool{}
	for _, key := range form["listed"] {
		ticks[key] = false
	}
	for _, key := range form["tick"] {
		if _, ok := ticks[key]; ok {
			ticks[key] = true
		}
	}
	return ticks
}

// endFirstSteps leaves the first steps for Home.
func (a *Admin) endFirstSteps(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	a.homeDone(w, r, s, a.store.EndFirstSteps(r.Context()), "")
}
