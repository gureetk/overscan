// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"overscan.gureet.ca/internal/media"
	"overscan.gureet.ca/internal/store"
)

// Devices: the boxes and players that use Overscan (D23). The administrator
// approves a box that waits, by the six-digit code it shows (D39) or by its
// MAC address, labels devices, blocks them and removes them. These wrap the
// store's functions, which the command line uses too.

// maxLabelChars caps a device label, as the command line does.
const maxLabelChars = 100

// householdAccount is the account that devices are approved for unless
// another is named: the one a household starts with (D19).
const householdAccount = 1

// pairingCode matches the code a box shows while it waits to be paired.
var pairingCode = regexp.MustCompile(`^[0-9]{6}$`)

// deviceError is a mistake in a request about a device, which its sender can
// put right.
type deviceError struct {
	status int
	code   string
	text   string
}

func (e *deviceError) Error() string { return e.text }

func badDevice(status int, code, format string, args ...any) error {
	return &deviceError{status, code, fmt.Sprintf(format, args...)}
}

// checkLabel accepts a label of up to 100 printable characters.
func checkLabel(label string) error {
	switch {
	case !utf8.ValidString(label):
		return badDevice(http.StatusBadRequest, "bad_label", "A label must be text.")
	case utf8.RuneCountInString(label) > maxLabelChars:
		return badDevice(http.StatusBadRequest, "bad_label", "A label can have at most %d characters.", maxLabelChars)
	case strings.ContainsFunc(label, func(r rune) bool { return !unicode.IsPrint(r) }):
		return badDevice(http.StatusBadRequest, "bad_label", "A label cannot contain control characters.")
	}
	return nil
}

// checkAccount returns an error unless the account exists.
func (a *Admin) checkAccount(ctx context.Context, id int64) error {
	if _, err := a.store.Account(ctx, id); errors.Is(err, store.ErrNotFound) {
		return badDevice(http.StatusBadRequest, "no_account", "There is no account %d.", id)
	} else if err != nil {
		return err
	}
	return nil
}

// approveDevice approves a device by its MAC address, adding it if it has
// not connected yet. It pairs nothing (D165): a box under the address that
// waits with a code goes on waiting, for approveCode.
func (a *Admin) approveDevice(ctx context.Context, mac string, account int64, label string) (store.Device, error) {
	if err := checkLabel(label); err != nil {
		return store.Device{}, err
	}
	if err := a.checkAccount(ctx, account); err != nil {
		return store.Device{}, err
	}
	d, err := a.store.ApproveDevice(ctx, mac, account, strings.TrimSpace(label))
	if err != nil {
		return store.Device{}, deviceStoreError(err, mac)
	}
	a.log.Info("device approved in the admin", "mac", d.MAC, "account", d.AccountID, "label", d.Label, "paired", d.Paired(),
		"waits_with_a_code", d.PairingCode != "")
	return d, nil
}

// approvedNotice says that d was approved by its MAC address, and what
// that leaves to do for a box under the address that waits with a code.
func approvedNotice(d store.Device) string {
	notice := "Let " + deviceName(d) + " in."
	if d.PairingCode != "" && !d.Paired() {
		notice += " A box under this address waits with the code " + spacedCode(d.PairingCode) +
			": it joins once you let that code in as well."
	}
	return notice
}

// unpairDevice forgets a paired box's secret (D165): the box is let in no
// more and shows a code again, and its device waits for approval again.
func (a *Admin) unpairDevice(ctx context.Context, mac string) (store.Device, error) {
	d, err := a.store.UnpairDevice(ctx, mac)
	if errors.Is(err, store.ErrNotFound) {
		if known, derr := a.store.Device(ctx, mac); derr == nil {
			return store.Device{}, badDevice(http.StatusConflict, "not_paired", "%s is not paired.", deviceName(known))
		}
	}
	if err != nil {
		return store.Device{}, deviceStoreError(err, mac)
	}
	a.stopDevice(d.ID, "the device was unpaired")
	a.log.Info("device unpaired in the admin", "mac", d.MAC, "label", d.Label)
	return d, nil
}

// approveCode approves, and pairs, the box that waits with the code.
func (a *Admin) approveCode(ctx context.Context, code string, account int64, label string) (store.Device, error) {
	code = strings.TrimSpace(code)
	if !pairingCode.MatchString(code) {
		return store.Device{}, badDevice(http.StatusBadRequest, "bad_code", "A code has six digits.")
	}
	if err := checkLabel(label); err != nil {
		return store.Device{}, err
	}
	if err := a.checkAccount(ctx, account); err != nil {
		return store.Device{}, err
	}
	d, err := a.store.ApprovePairing(ctx, code, account, strings.TrimSpace(label), a.now())
	if errors.Is(err, store.ErrNotFound) {
		return store.Device{}, badDevice(http.StatusNotFound, "no_such_code", "No box is waiting with the code %s.", code)
	}
	if err != nil {
		return store.Device{}, err
	}
	a.log.Info("device paired in the admin", "mac", d.MAC, "account", d.AccountID, "label", d.Label)
	return d, nil
}

// blockDevice blocks a device, adding it if it has not connected yet.
func (a *Admin) blockDevice(ctx context.Context, mac string) (store.Device, error) {
	d, err := a.store.BlockDevice(ctx, mac)
	if err != nil {
		return store.Device{}, deviceStoreError(err, mac)
	}
	a.stopDevice(d.ID, "the device was blocked")
	a.log.Info("device blocked in the admin", "mac", d.MAC)
	return d, nil
}

// stopDevice ends what a box plays when the administrator takes it away
// from the household or from its account, so that it does not play on.
func (a *Admin) stopDevice(id int64, reason string) {
	if a.streams != nil && id > 0 {
		a.streams.StopDevice(id, reason)
	}
}

// labelDevice sets a device's label; an empty one clears it.
func (a *Admin) labelDevice(ctx context.Context, mac, label string) (store.Device, error) {
	if err := checkLabel(label); err != nil {
		return store.Device{}, err
	}
	d, err := a.store.SetDeviceLabel(ctx, mac, strings.TrimSpace(label))
	if err != nil {
		return store.Device{}, deviceStoreError(err, mac)
	}
	return d, nil
}

// removeDevice forgets a device; if it connects again, it waits again.
func (a *Admin) removeDevice(ctx context.Context, mac string) error {
	d, lookErr := a.store.Device(ctx, mac)
	if err := a.store.RemoveDevice(ctx, mac); err != nil {
		return deviceStoreError(err, mac)
	}
	if lookErr == nil {
		a.stopDevice(d.ID, "the device was removed")
	}
	m, _ := store.ParseMAC(mac)
	a.log.Info("device removed in the admin", "mac", m)
	return nil
}

// forgetCheck forgets what a device's playback check found (D70): it plays
// films by its model's profile again, or as the last box of its model that
// was checked.
func (a *Admin) forgetCheck(ctx context.Context, mac string) (store.Device, error) {
	d, err := a.store.Device(ctx, mac)
	if err != nil {
		return store.Device{}, deviceStoreError(err, mac)
	}
	err = a.store.ForgetPlaybackCheck(ctx, d.ID)
	if errors.Is(err, store.ErrNotFound) {
		return store.Device{}, badDevice(http.StatusNotFound, "no_check", "%s has not been checked.", deviceName(d))
	}
	if err != nil {
		return store.Device{}, err
	}
	a.log.Info("a box's playback check forgotten in the admin", "mac", d.MAC, "label", d.Label)
	return d, nil
}

// deviceStoreError turns the store's errors about a device into mistakes
// that the request can put right.
func deviceStoreError(err error, mac string) error {
	switch {
	case errors.Is(err, store.ErrInvalidMAC):
		return badDevice(http.StatusBadRequest, "bad_mac", "%q is not a MAC address.", truncate(mac, 40))
	case errors.Is(err, store.ErrNotFound):
		return badDevice(http.StatusNotFound, "no_such_device", "There is no device %s.", truncate(mac, 40))
	}
	return err
}

// The pages.

// deviceRow is a device as the pages show it.
type deviceRow struct {
	store.Device
	Account string // the name of the account it belongs to, "" if none
	Now     time.Time
}

// checkView is what a playback check found, as a device's panel shows it.
type checkView struct {
	At       time.Time
	Firmware string
	// Plays and Not name what it found to play, and not to play.
	Plays, Not []string
	// By names the box of the same model whose check a device that was not
	// checked plays by; "" for a device's own.
	By string
}

// viewOf returns what c found, as the page shows it.
func viewOf(c store.PlaybackCheck) *checkView {
	v := &checkView{At: c.CheckedAt, Firmware: c.Firmware}
	for _, k := range media.Capabilities() {
		plays, ok := c.Findings[k]
		switch {
		case !ok:
		case plays:
			v.Plays = append(v.Plays, media.CapabilityLabel(k))
		default:
			v.Not = append(v.Not, media.CapabilityLabel(k))
		}
	}
	return v
}

// checkFor returns what the playback check that a device plays by found: its
// own, or else the latest of a box of its model, or nil.
func checkFor(d store.Device, devices []store.Device, checks map[int64]store.PlaybackCheck) *checkView {
	if c, ok := checks[d.ID]; ok {
		return viewOf(c)
	}
	var latest *store.PlaybackCheck
	for _, c := range checks {
		if d.Model == "" || c.Model != d.Model {
			continue
		}
		if latest == nil || c.CheckedAt.After(latest.CheckedAt) || c.CheckedAt.Equal(latest.CheckedAt) && c.DeviceID > latest.DeviceID {
			latest = &c
		}
	}
	if latest == nil {
		return nil
	}
	v := viewOf(*latest)
	v.By = "another box"
	for _, other := range devices {
		if other.ID == latest.DeviceID {
			v.By = deviceRow{Device: other}.Name()
		}
	}
	return v
}

// Code is its pairing code as its screen shows it, in two groups of three
// digits.
func (r deviceRow) Code() string { return spacedCode(r.PairingCode) }

// Asks says what a request to pair that waits under its address would do,
// for the words beside it (D165): "new" for a device that waits for its
// first approval, "pair" for one that is approved and not paired, as a
// Stalker client is, "replace" for a paired box, and "" when no request
// waits.
func (r deviceRow) Asks() string {
	switch {
	case r.PairingCode == "":
		return ""
	case r.State != store.DeviceApproved:
		return "new"
	case r.Paired():
		return "replace"
	}
	return "pair"
}

// JoinTitle says what the device that waits asks for.
func (r deviceRow) JoinTitle() string {
	switch r.Asks() {
	case "replace":
		return cmp.Or(r.Label, "A paired box") + " asks to pair again"
	case "pair":
		return "A box asks to be paired under the address of " + cmp.Or(r.Label, "a TV app that is let in")
	case "new":
		return "A new box wants to join"
	}
	return "A TV app wants to join"
}

// spacedCode is a pairing code as a box's screen shows it, in two groups
// of three digits.
func spacedCode(code string) string {
	if len(code) == 6 {
		return code[:3] + " " + code[3:]
	}
	return code
}

// deviceAction serves the forms about devices: the action is fixed, or the
// path's last part. After a change, a browser without htmx is sent back to
// the page that the form was on; with htmx, the page comes back at once,
// with what was done.
func (a *Admin) deviceAction(fixed string) signedInFn {
	return func(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
		action := fixed
		if action == "" {
			action = r.PathValue("action")
		}
		a.doDeviceAction(w, r, s, action)
	}
}

func (a *Admin) doDeviceAction(w http.ResponseWriter, r *http.Request, s store.AdminSession, action string) {
	ctx := r.Context()
	mac := r.PathValue("mac")
	if mac == "" {
		mac = strings.TrimSpace(r.PostFormValue("mac"))
	}
	back := peopleBack(r, peopleView{Page: pageAdd})
	typed := peopleTyped{Code: truncate(r.PostFormValue("code"), 6), Label: truncate(r.PostFormValue("label"), 400),
		NewPerson: truncate(r.PostFormValue("new_person"), 400)}
	if r.PathValue("mac") == "" {
		typed.MAC = truncate(mac, 40)
	}

	var d store.Device
	var notice string
	var err error
	joined := false // the device was let in, so its person's page is next
	switch action {
	case "approve", "pair":
		d, notice, err = a.letIn(ctx, r, mac, action == "pair")
		joined = err == nil
		if id, perr := strconv.ParseInt(r.PostFormValue("account"), 10, 64); perr == nil && id > 0 && back.Page == pageAdd {
			back.Person = id // still chosen after a mistake
		}
	case "unpair":
		if d, err = a.unpairDevice(ctx, mac); err == nil {
			notice = "Unpaired " + deviceName(d) + ". It waits to join again: its TV shows a code."
			back.Device = ""
		}
	case "block":
		if d, err = a.blockDevice(ctx, mac); err == nil {
			notice = "Turned " + deviceName(d) + " away."
			back.Device = ""
		}
	case "save":
		if d, err = a.saveDevice(ctx, r, mac); err == nil {
			notice = "Saved."
			if back.Page == pagePerson && back.Person != d.AccountID {
				back.Device = ""
				notice = deviceName(d) + " is with " + a.accountName(ctx, d.AccountID) + " now, and plays as the first profile there."
			}
		}
	case "remove":
		if err = a.removeDevice(ctx, mac); err == nil {
			m, _ := store.ParseMAC(mac)
			notice = "Removed " + m + "."
			back.Device = ""
		}
	case "forget-check":
		if d, err = a.forgetCheck(ctx, mac); err == nil {
			notice = "Forgot what the playback check of " + deviceName(d) + " found."
		}
	default:
		a.notFound(w, r)
		return
	}

	switch {
	case fromHome(r):
		a.homeDone(w, r, s, err, notice)
	case joined:
		a.personMove(w, r, s, d.AccountID, notice)
	default:
		a.peopleDone(w, r, s, back, err, notice, typed)
	}
}

// accountName returns the name of an account, for the words of a notice.
func (a *Admin) accountName(ctx context.Context, id int64) string {
	acct, err := a.store.Account(ctx, id)
	if err != nil {
		return "nobody"
	}
	return acct.Name
}

// letIn approves the device that a form names by its MAC address, or pairs
// the box that waits with the code that it gives, for the account that it
// chooses: one of the server's, or a new one with the name that it gives.
func (a *Admin) letIn(ctx context.Context, r *http.Request, mac string, byCode bool) (d store.Device, notice string, err error) {
	code := strings.Join(strings.Fields(r.PostFormValue("code")), "")
	account := int64(householdAccount)
	made := false
	switch v := r.PostFormValue("account"); v {
	case "":
	case "new":
		// Nobody is added for a device that cannot be let in.
		if byCode {
			err = a.checkCode(ctx, code)
		} else if _, perr := store.ParseMAC(mac); perr != nil {
			err = deviceStoreError(perr, mac)
		}
		if err == nil {
			err = checkLabel(r.PostFormValue("label"))
		}
		if err != nil {
			return d, "", err
		}
		acct, err := a.addAccount(ctx, r.PostFormValue("new_person"))
		if err != nil {
			return d, "", err
		}
		account, made = acct.ID, true
	default:
		if account, err = strconv.ParseInt(v, 10, 64); err != nil {
			return d, "", badDevice(http.StatusBadRequest, "no_account", "Choose whose it is.")
		}
	}
	if byCode {
		if d, err = a.approveCode(ctx, code, account, r.PostFormValue("label")); err == nil {
			notice = "Let " + deviceName(d) + " in. It starts by itself in a moment."
		}
	} else if d, err = a.approveDevice(ctx, mac, account, r.PostFormValue("label")); err == nil {
		notice = approvedNotice(d)
	}
	if err != nil && made {
		if rerr := a.store.RemoveAccount(ctx, account); rerr != nil {
			a.log.Warn("cannot take back the account added for a device", "account", account, "error", rerr)
		}
	}
	return d, notice, err
}

// checkCode returns an error unless a box waits with the code.
func (a *Admin) checkCode(ctx context.Context, code string) error {
	if !pairingCode.MatchString(code) {
		return badDevice(http.StatusBadRequest, "bad_code", "A code has six digits.")
	}
	devices, err := a.store.Devices(ctx)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(devices, func(d store.Device) bool { return d.PairingCode == code }) {
		return badDevice(http.StatusNotFound, "no_such_code", "No box is waiting with the code %s.", code)
	}
	return nil
}

// deviceChange is what to change of a device: nil leaves it as it is.
type deviceChange struct {
	Label   *string
	Account *int64
	Profile *int64
	Output  *string
}

// changeDevice changes a device. Everything is checked as it comes, the
// label first, so that a label which cannot be kept changes nothing.
func (a *Admin) changeDevice(ctx context.Context, mac string, c deviceChange) (d store.Device, err error) {
	if c.Label != nil {
		if err = checkLabel(*c.Label); err != nil {
			return d, err
		}
	}
	if c.Account != nil {
		if d, _, err = a.moveDevice(ctx, mac, *c.Account); err != nil {
			return d, err
		}
	}
	if c.Profile != nil {
		if d, _, err = a.setDeviceProfile(ctx, mac, *c.Profile); err != nil {
			return d, err
		}
	}
	if c.Output != nil {
		if d, err = a.setDeviceOutputProfile(ctx, mac, *c.Output); err != nil {
			return d, err
		}
	}
	if c.Label != nil {
		return a.labelDevice(ctx, mac, *c.Label)
	}
	return d, nil
}

// saveDevice makes the changes of a device's panel: its label, whose it is,
// the profile that it plays as and how it gets live channels. A device that
// goes to another account plays as that account's first profile.
func (a *Admin) saveDevice(ctx context.Context, r *http.Request, mac string) (store.Device, error) {
	old, err := a.store.Device(ctx, mac)
	if err != nil {
		return store.Device{}, deviceStoreError(err, mac)
	}
	label := r.PostFormValue("label")
	c := deviceChange{Label: &label}
	if v := r.PostFormValue("account"); v != "" {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return store.Device{}, badDevice(http.StatusBadRequest, "no_account", "Choose whose it is.")
		}
		if id != old.AccountID {
			c.Account = &id
		}
	}
	if v := r.PostFormValue("profile"); v != "" && c.Account == nil {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return store.Device{}, badDevice(http.StatusBadRequest, "no_such_profile", "Choose a profile.")
		}
		if id != old.ProfileID {
			c.Profile = &id
		}
	}
	if r.PostForm.Has("output_profile") {
		if v := r.PostFormValue("output_profile"); v != old.OutputProfile {
			c.Output = &v
		}
	}
	return a.changeDevice(ctx, mac, c)
}

// deviceName is what the pages call a device: its label and MAC address.
func deviceName(d store.Device) string {
	if d.Label == "" {
		return d.MAC
	}
	return d.Label + " (" + d.MAC + ")"
}

// ago says how long ago t was, roughly; "never" for the zero time.
func ago(t, now time.Time) string {
	if t.IsZero() {
		return "never"
	}
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		n := int(d / time.Minute)
		return fmt.Sprintf("%d %s ago", n, plural(n, "minute"))
	case d < 24*time.Hour:
		n := int(d / time.Hour)
		return fmt.Sprintf("%d %s ago", n, plural(n, "hour"))
	case d < 30*24*time.Hour:
		n := int(d / (24 * time.Hour))
		return fmt.Sprintf("%d %s ago", n, plural(n, "day"))
	}
	return t.Format("2 January 2006")
}

// The API.

// apiDevice is a device as the API describes it.
type apiDevice struct {
	MAC                string     `json:"mac"`
	State              string     `json:"state"`
	Label              string     `json:"label"`
	Model              string     `json:"model"`
	AccountID          *int64     `json:"account_id"`
	ProfileID          *int64     `json:"profile_id"`
	Paired             bool       `json:"paired"`
	PairingCode        *string    `json:"pairing_code"`
	PairingRequestedAt *time.Time `json:"pairing_requested_at"`
	LastSeen           *time.Time `json:"last_seen"`
	CreatedAt          time.Time  `json:"created_at"`
	PlaybackCheck      *apiCheck  `json:"playback_check"`
	// OutputProfile names its own output profile (D110), "" for its
	// account's.
	OutputProfile string `json:"output_profile"`
}

// apiCheck is what a device's playback check found (D70).
type apiCheck struct {
	CheckedAt   time.Time `json:"checked_at"`
	Firmware    string    `json:"firmware"`
	Plays       []string  `json:"plays"`
	DoesNotPlay []string  `json:"does_not_play"`
}

// deviceBody returns d as the API describes it, with what its playback
// check found, if it was checked.
func deviceBody(d store.Device, c *store.PlaybackCheck) apiDevice {
	out := apiDevice{
		MAC: d.MAC, State: string(d.State), Label: d.Label, Model: d.Model,
		Paired: d.Paired(), CreatedAt: d.CreatedAt, OutputProfile: d.OutputProfile,
	}
	if c != nil {
		v := viewOf(*c)
		out.PlaybackCheck = &apiCheck{CheckedAt: c.CheckedAt, Firmware: c.Firmware,
			Plays: append([]string{}, v.Plays...), DoesNotPlay: append([]string{}, v.Not...)}
	}
	if d.AccountID != 0 {
		out.AccountID = &d.AccountID
	}
	if d.ProfileID != 0 && d.State == store.DeviceApproved {
		out.ProfileID = &d.ProfileID
	}
	if d.PairingCode != "" {
		out.PairingCode = &d.PairingCode
		out.PairingRequestedAt = &d.PairingAt
	}
	if !d.LastSeen.IsZero() {
		out.LastSeen = &d.LastSeen
	}
	return out
}

// apiDevices lists the devices: those that wait first, then by MAC address.
func (a *Admin) apiDevices(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	ds, err := a.store.Devices(r.Context())
	if err != nil {
		a.apiInternal(w, "cannot list the devices", err)
		return
	}
	checks, err := a.store.PlaybackChecks(r.Context())
	if err != nil {
		a.apiInternal(w, "cannot list the devices", err)
		return
	}
	out := make([]apiDevice, len(ds))
	for i, d := range ds {
		var c *store.PlaybackCheck
		if found, ok := checks[d.ID]; ok {
			c = &found
		}
		out[i] = deviceBody(d, c)
	}
	writeJSON(w, http.StatusOK, struct {
		Devices []apiDevice `json:"devices"`
	}{out})
}

// approvalBody is what an approval may say. With no body, the device is
// approved for the household account, keeping its label.
type approvalBody struct {
	AccountID *int64 `json:"account_id"`
	Label     string `json:"label"`
}

func (a *Admin) readApproval(w http.ResponseWriter, r *http.Request) (int64, string, bool) {
	var body approvalBody
	if r.ContentLength != 0 && !readJSON(w, r, &body) {
		return 0, "", false
	}
	account := int64(householdAccount)
	if body.AccountID != nil {
		account = *body.AccountID
	}
	return account, body.Label, true
}

func (a *Admin) apiApproveDevice(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	account, label, ok := a.readApproval(w, r)
	if !ok {
		return
	}
	d, err := a.approveDevice(r.Context(), r.PathValue("mac"), account, label)
	a.deviceAnswer(w, r, d, err)
}

func (a *Admin) apiApproveCode(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	account, label, ok := a.readApproval(w, r)
	if !ok {
		return
	}
	d, err := a.approveCode(r.Context(), r.PathValue("code"), account, label)
	a.deviceAnswer(w, r, d, err)
}

func (a *Admin) apiUnpairDevice(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	d, err := a.unpairDevice(r.Context(), r.PathValue("mac"))
	a.deviceAnswer(w, r, d, err)
}

func (a *Admin) apiBlockDevice(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	d, err := a.blockDevice(r.Context(), r.PathValue("mac"))
	a.deviceAnswer(w, r, d, err)
}

func (a *Admin) apiChangeDevice(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	var body struct {
		Label     *string `json:"label"`
		AccountID *int64  `json:"account_id"`
		ProfileID *int64  `json:"profile_id"`
		Output    *string `json:"output_profile"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	if body.Label == nil && body.ProfileID == nil && body.AccountID == nil && body.Output == nil {
		apiError(w, http.StatusBadRequest, "bad_json",
			"Say what to change: label, account_id, profile_id, output_profile, or more than one.")
		return
	}
	d, err := a.changeDevice(r.Context(), r.PathValue("mac"),
		deviceChange{Label: body.Label, Account: body.AccountID, Profile: body.ProfileID, Output: body.Output})
	a.deviceAnswer(w, r, d, err)
}

func (a *Admin) apiRemoveDevice(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	if err := a.removeDevice(r.Context(), r.PathValue("mac")); err != nil {
		a.deviceAnswer(w, r, store.Device{}, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *Admin) apiForgetCheck(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	if _, err := a.forgetCheck(r.Context(), r.PathValue("mac")); err != nil {
		a.deviceAnswer(w, r, store.Device{}, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// deviceAnswer answers with the device, or with what went wrong.
func (a *Admin) deviceAnswer(w http.ResponseWriter, r *http.Request, d store.Device, err error) {
	var bad *deviceError
	switch {
	case errors.As(err, &bad):
		apiError(w, bad.status, bad.code, bad.text)
		return
	case err != nil:
		a.apiInternal(w, "cannot change a device", err)
		return
	}
	var check *store.PlaybackCheck
	switch c, err := a.store.PlaybackCheck(r.Context(), d.ID); {
	case err == nil:
		check = &c
	case !errors.Is(err, store.ErrNotFound):
		a.apiInternal(w, "cannot read a playback check", err)
		return
	}
	writeJSON(w, http.StatusOK, deviceBody(d, check))
}

// apiInternal answers for a failure of the server's own, which it logs.
func (a *Admin) apiInternal(w http.ResponseWriter, what string, err error) {
	a.log.Error(what, "error", err)
	apiError(w, http.StatusInternalServerError, "internal", "Something went wrong; the server's log says what.")
}
