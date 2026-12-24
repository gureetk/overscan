// SPDX-License-Identifier: AGPL-3.0-or-later

package device

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"overscan.gureet.ca/internal/store"
)

type fakeRecorder struct {
	cancelled []int64
	woken     int
}

func (f *fakeRecorder) Cancel(id int64) bool {
	f.cancelled = append(f.cancelled, id)
	return true
}

func (f *fakeRecorder) Wake() { f.woken++ }

// A box schedules a programme to come, sees it, and calls it off; one that
// has ended, or a server that does not record, is refused (D89).
func TestRecordings(t *testing.T) {
	h := newHarness(t)
	ids := h.addGuide()
	h.approve(macA)
	token := h.session(macA).Token
	ctx := context.Background()
	ch := ids["Channel 0"]
	next := h.now.Add(1).Truncate(3600e9).Add(3600e9).Unix() // P3 begins at the next hour

	// A server without a recorder does not record, whatever the setting.
	if err := h.store.SetRecordingsCap(ctx, 10); err != nil {
		t.Fatal(err)
	}
	if code, e := h.errorCodeBody("POST", Prefix+"recordings", token, fmt.Sprintf(`{"channel":%d,"start":%d}`, ch, next)); code != http.StatusConflict || e != errRecordingOff {
		t.Errorf("no recorder: %d %s", code, e)
	}
	if err := h.store.SetRecordingsCap(ctx, 0); err != nil {
		t.Fatal(err)
	}
	rec := &fakeRecorder{}
	h.api.UseRecorder(rec)

	var list struct {
		On         bool
		Recordings []recording
	}
	h.call("GET", Prefix+"recordings", token, "", &list)
	if list.On || len(list.Recordings) != 0 {
		t.Errorf("at first %+v", list)
	}
	body := fmt.Sprintf(`{"channel":%d,"start":%d}`, ch, next)
	if code, e := h.errorCodeBody("POST", Prefix+"recordings", token, body); code != http.StatusConflict || e != errRecordingOff {
		t.Errorf("off: %d %s", code, e)
	}
	if err := h.store.SetRecordingsCap(ctx, 10); err != nil {
		t.Fatal(err)
	}
	var got recording
	if code := h.call("POST", Prefix+"recordings", token, body, &got); code != http.StatusOK || got.Title != "P3" ||
		got.State != store.RecordingScheduled || got.Channel != ch || got.Stop-got.Start != 3600 {
		t.Fatalf("scheduled: %d %+v", code, got)
	}
	// Asking again gives the same one.
	var again recording
	if h.call("POST", Prefix+"recordings", token, body, &again); again.ID != got.ID {
		t.Errorf("again %+v", again)
	}
	h.call("GET", Prefix+"recordings", token, "", &list)
	if !list.On || len(list.Recordings) != 1 || list.Recordings[0].ID != got.ID {
		t.Errorf("listed %+v", list)
	}
	// A programme that has ended, and one that is not in the guide.
	past := fmt.Sprintf(`{"channel":%d,"start":%d}`, ch, h.now.Add(-2*3600e9).Unix())
	if code, e := h.errorCodeBody("POST", Prefix+"recordings", token, past); code != http.StatusConflict || e != errEnded {
		t.Errorf("ended: %d %s", code, e)
	}
	if code, e := h.errorCodeBody("POST", Prefix+"recordings", token, fmt.Sprintf(`{"channel":%d,"start":%d}`, ch, next+60)); code != http.StatusNotFound || e != errNotFound {
		t.Errorf("no such programme: %d %s", code, e)
	}

	// Calling it off.
	var off recording
	if code := h.call("DELETE", fmt.Sprintf("%srecordings/%d", Prefix, got.ID), token, "", &off); code != http.StatusOK || off.State != store.RecordingCancelled {
		t.Errorf("called off: %d %+v", code, off)
	}
	h.call("GET", Prefix+"recordings", token, "", &list)
	if len(list.Recordings) != 0 {
		t.Errorf("after calling off %+v", list)
	}
	// One under way is ended by the recorder.
	if h.call("POST", Prefix+"recordings", token, body, &got); got.State != store.RecordingScheduled {
		t.Fatalf("scheduled again %+v", got)
	}
	if err := h.store.SetRecordingState(ctx, got.ID, store.RecordingRecording, "", "f.ts", 0, ""); err != nil {
		t.Fatal(err)
	}
	h.call("DELETE", fmt.Sprintf("%srecordings/%d", Prefix, got.ID), token, "", &off)
	if len(rec.cancelled) != 1 || rec.cancelled[0] != got.ID {
		t.Errorf("cancelled %v", rec.cancelled)
	}
	// What it wrote is kept, so the programme has been recorded.
	if err := h.store.SetRecordingState(ctx, got.ID, store.RecordingDone, "", "f.ts", 188, ""); err != nil {
		t.Fatal(err)
	}
	if code, e := h.errorCodeBody("POST", Prefix+"recordings", token, body); code != http.StatusConflict || e != errRecorded {
		t.Errorf("recorded: %d %s", code, e)
	}
	// A household may have a hundred recordings to come.
	for i := range maxUpcoming {
		if _, err := h.store.ScheduleRecording(ctx, store.Recording{AccountID: 1, EntryID: ch, Channel: "Channel 0",
			Title: "Many", Start: h.now.Add(time.Duration(48+i) * time.Hour), Stop: h.now.Add(time.Duration(49+i) * time.Hour),
			CreatedAt: h.now}); err != nil {
			t.Fatal(err)
		}
	}
	later := fmt.Sprintf(`{"channel":%d,"start":%d}`, ch, next+3600)
	if code, e := h.errorCodeBody("POST", Prefix+"recordings", token, later); code != http.StatusConflict || e != errTooMany {
		t.Errorf("too many: %d %s", code, e)
	}

	// An unknown recording.
	if code, e := h.errorCode("DELETE", fmt.Sprintf("%srecordings/%d", Prefix, 999), token); code != http.StatusNotFound || e != errNotFound {
		t.Errorf("unknown: %d %s", code, e)
	}
}

// A box records a channel now: to the end of the programme that the guide
// shows, or until it is stopped when the household says so or no guide
// shows one; a channel that records already gives that recording, and one
// stopped early can record the rest of its programme (D98).
func TestRecordingNow(t *testing.T) {
	h := newHarness(t)
	ids := h.addGuide()
	h.approve(macA)
	token := h.session(macA).Token
	ctx := context.Background()
	if err := h.store.SetRecordingsCap(ctx, 10); err != nil {
		t.Fatal(err)
	}
	rec := &fakeRecorder{}
	h.api.UseRecorder(rec)
	var bare int64 // a channel that no guide shows
	for name, id := range ids {
		if name != "Channel 0" && name != "Channel 1" {
			bare = id
		}
	}
	if bare == 0 {
		t.Fatalf("no channel without a guide in %v", ids)
	}
	now := h.now.Unix()
	start := func(ch int64) recording {
		t.Helper()
		var got recording
		if code := h.call("POST", Prefix+"recordings", token, fmt.Sprintf(`{"channel":%d,"now":true}`, ch), &got); code != http.StatusOK {
			t.Fatalf("channel %d: %d", ch, code)
		}
		return got
	}

	// The programme on now ends it, as at first.
	match := start(ids["Channel 1"])
	if match.Title != "Match" || match.Start != now || match.Stop != now+60 || match.UntilStopped || match.State != store.RecordingScheduled {
		t.Errorf("to the programme's end: %+v", match)
	}
	if rec.woken != 1 {
		t.Errorf("woken %d times", rec.woken)
	}
	// Asking again, or for the programme from the guide, gives the same one.
	if again := start(ids["Channel 1"]); again.ID != match.ID {
		t.Errorf("again %+v", again)
	}
	var fromGuide recording
	h.call("POST", Prefix+"recordings", token, fmt.Sprintf(`{"channel":%d,"start":%d}`, ids["Channel 1"], now-60), &fromGuide)
	if fromGuide.ID != match.ID {
		t.Errorf("from the guide %+v", fromGuide)
	}

	// Without a guide, until it is stopped, for the household's most hours.
	bareRec := start(bare)
	if !bareRec.UntilStopped || bareRec.Stop != now+4*3600 || bareRec.Title == "" {
		t.Errorf("without a guide: %+v", bareRec)
	}
	// The household can record until stopped while the guide shows a
	// programme too: it keeps the programme's title.
	if err := h.store.SetRecordUntil(ctx, store.RecordUntilStopped); err != nil {
		t.Fatal(err)
	}
	if err := h.store.SetRecordingHours(ctx, 2); err != nil {
		t.Fatal(err)
	}
	p2 := start(ids["Channel 0"])
	if !p2.UntilStopped || p2.Stop != now+2*3600 || p2.Title != "P2" {
		t.Errorf("until stopped: %+v", p2)
	}
	var list struct{ Recordings []recording }
	h.call("GET", Prefix+"recordings", token, "", &list)
	if len(list.Recordings) != 3 {
		t.Errorf("listed %+v", list.Recordings)
	}

	// Stopping one under way keeps what it recorded; the rest of its
	// programme is a recording of its own.
	if err := h.store.SetRecordingState(ctx, match.ID, store.RecordingRecording, "", "m.ts", 0, ""); err != nil {
		t.Fatal(err)
	}
	var stopped recording
	h.call("DELETE", fmt.Sprintf("%srecordings/%d", Prefix, match.ID), token, "", &stopped)
	if len(rec.cancelled) != 1 || rec.cancelled[0] != match.ID {
		t.Errorf("stopped %v", rec.cancelled)
	}
	if err := h.store.SetRecordingState(ctx, match.ID, store.RecordingDone, "", "m.ts", 188, ""); err != nil {
		t.Fatal(err)
	}
	h.now = h.now.Add(30 * time.Second)
	var rest recording
	h.call("POST", Prefix+"recordings", token, fmt.Sprintf(`{"channel":%d,"start":%d}`, ids["Channel 1"], now-60), &rest)
	if rest.ID == match.ID || rest.Stop != now+60 || rest.Title != "Match" || rest.State != store.RecordingScheduled {
		t.Errorf("the rest %+v", rest)
	}
	// The programme from the guide, recorded and stopped early in turn:
	// what is left of it starts now.
	if err := h.store.SetRecordingState(ctx, rest.ID, store.RecordingDone, "", "r.ts", 188, ""); err != nil {
		t.Fatal(err)
	}
	h.now = h.now.Add(10 * time.Second)
	var last recording
	h.call("POST", Prefix+"recordings", token, fmt.Sprintf(`{"channel":%d,"start":%d}`, ids["Channel 1"], now-60), &last)
	if last.ID == rest.ID || last.Start != now+40 || last.Stop != now+60 || last.State != store.RecordingScheduled {
		t.Errorf("what is left %+v", last)
	}

	// A bad request.
	if code, e := h.errorCodeBody("POST", Prefix+"recordings", token, `{"channel":0,"now":true}`); code != http.StatusBadRequest || e != errBadRequest {
		t.Errorf("no channel: %d %s", code, e)
	}
}

// TestRecordingChoiceOfTheBox checks that a box's own choice of how a
// recording it starts on a channel ends wins over the household's, and that
// a box that keeps the household's follows it (D99).
func TestRecordingChoiceOfTheBox(t *testing.T) {
	h := newHarness(t)
	ids := h.addGuide()
	h.approve(macA)
	h.approve(macB)
	own, keeps := h.session(macA).Token, h.session(macB).Token
	ctx := context.Background()
	if err := h.store.SetRecordingsCap(ctx, 10); err != nil {
		t.Fatal(err)
	}
	h.api.UseRecorder(&fakeRecorder{})
	now := h.now.Unix()
	start := func(token string, ch int64) recording {
		t.Helper()
		var got recording
		if code := h.call("POST", Prefix+"recordings", token, fmt.Sprintf(`{"channel":%d,"now":true}`, ch), &got); code != http.StatusOK {
			t.Fatalf("channel %d: %d", ch, code)
		}
		// Called off at once, so that the channel can record again.
		if err := h.store.SetRecordingState(ctx, got.ID, store.RecordingCancelled, "", "", 0, ""); err != nil {
			t.Fatal(err)
		}
		return got
	}
	choose := func(token, choice string) {
		t.Helper()
		var s settings
		if code := h.call("PATCH", Prefix+"settings", token, `{"record":"`+choice+`"}`, &s); code != http.StatusOK || s.Record != choice {
			t.Fatalf("choose %s: %d %+v", choice, code, s)
		}
	}
	household := func() (string, int) {
		t.Helper()
		var list struct {
			Until    string `json:"until"`
			MaxHours int    `json:"max_hours"`
		}
		h.call("GET", Prefix+"recordings", keeps, "", &list)
		return list.Until, list.MaxHours
	}

	// At first, every box keeps the household's: to the programme's end.
	if until, hours := household(); until != store.RecordUntilProgramme || hours != store.DefaultRecordingHours {
		t.Errorf("the household's: %s, %d hours", until, hours)
	}
	if got := start(keeps, ids["Channel 1"]); got.UntilStopped || got.Stop != now+60 {
		t.Errorf("as the household's: %+v", got)
	}
	// A box that chooses until stopped records past the programme.
	choose(own, store.RecordUntilStopped)
	if got := start(own, ids["Channel 1"]); !got.UntilStopped || got.Stop != now+4*3600 || got.Title != "Match" {
		t.Errorf("the box's until stopped: %+v", got)
	}
	if got := start(keeps, ids["Channel 1"]); got.UntilStopped {
		t.Errorf("the other box: %+v", got)
	}

	// With the household's until stopped, a box can still stop at the
	// programme's end; the household's hours stay the limit for the others.
	if err := h.store.SetRecordUntil(ctx, store.RecordUntilStopped); err != nil {
		t.Fatal(err)
	}
	if err := h.store.SetRecordingHours(ctx, 3); err != nil {
		t.Fatal(err)
	}
	if until, hours := household(); until != store.RecordUntilStopped || hours != 3 {
		t.Errorf("the household's: %s, %d hours", until, hours)
	}
	choose(own, store.RecordUntilProgramme)
	if got := start(own, ids["Channel 0"]); got.UntilStopped || got.Title != "P2" {
		t.Errorf("the box's programme's end: %+v", got)
	}
	if got := start(keeps, ids["Channel 0"]); !got.UntilStopped || got.Stop != now+3*3600 {
		t.Errorf("the household's until stopped: %+v", got)
	}
	// Back to the household's.
	choose(own, "household")
	if got := start(own, ids["Channel 0"]); !got.UntilStopped {
		t.Errorf("as the household's again: %+v", got)
	}
}

// TestRecordingsOfTheLastDay checks that GET recordings lists the
// recordings of the last day that are done or failed, with their size
// (D100).
func TestRecordingsOfTheLastDay(t *testing.T) {
	h := newHarness(t)
	ids := h.addGuide()
	h.approve(macA)
	token := h.session(macA).Token
	ctx := context.Background()
	if err := h.store.SetRecordingsCap(ctx, 10); err != nil {
		t.Fatal(err)
	}
	h.api.UseRecorder(&fakeRecorder{})
	var made recording
	if code := h.call("POST", Prefix+"recordings", token, fmt.Sprintf(`{"channel":%d,"now":true}`, ids["Channel 1"]), &made); code != http.StatusOK {
		t.Fatalf("record: %d", code)
	}
	type list struct {
		Recordings []recording `json:"recordings"`
		Recent     []recording `json:"recent"`
	}
	var got list
	if h.call("GET", Prefix+"recordings", token, "", &got); len(got.Recordings) != 1 || got.Recent == nil || len(got.Recent) != 0 {
		t.Errorf("under way: %+v", got)
	}
	if err := h.store.SetRecordingState(ctx, made.ID, store.RecordingDone, "", "m.ts", 1880, ""); err != nil {
		t.Fatal(err)
	}
	got = list{}
	h.call("GET", Prefix+"recordings", token, "", &got)
	if len(got.Recordings) != 0 || len(got.Recent) != 1 || got.Recent[0].ID != made.ID || got.Recent[0].Size != 1880 ||
		got.Recent[0].State != store.RecordingDone {
		t.Errorf("done: %+v", got)
	}
	// A day later, it is no longer listed.
	h.now = h.now.Add(25 * time.Hour)
	got = list{}
	if h.call("GET", Prefix+"recordings", token, "", &got); len(got.Recent) != 0 {
		t.Errorf("a day later: %+v", got.Recent)
	}
}

// TestRecordingByTime checks that a box records a channel at a time it
// sets: exactly from its start, or from now, to its stop, titled from the
// guide where a programme fills half of the time, and refused where the
// channel records already (D101).
func TestRecordingByTime(t *testing.T) {
	h := newHarness(t)
	ids := h.addGuide()
	h.approve(macA)
	token := h.session(macA).Token
	ctx := context.Background()
	if err := h.store.SetRecordingsCap(ctx, 10); err != nil {
		t.Fatal(err)
	}
	rec := &fakeRecorder{}
	h.api.UseRecorder(rec)
	var bare int64
	for name, id := range ids {
		if name != "Channel 0" && name != "Channel 1" {
			bare = id
		}
	}
	now := h.now.Unix()
	set := func(ch, start, stop int64) (int, recording, string) {
		t.Helper()
		var got recording
		body := fmt.Sprintf(`{"channel":%d,"start":%d,"stop":%d}`, ch, start, stop)
		code := h.call("POST", Prefix+"recordings", token, body, &got)
		var e struct{ Error string }
		if code != http.StatusOK {
			h.call("POST", Prefix+"recordings", token, body, &e)
		}
		return code, got, e.Error
	}

	// An hour, an hour from now, on a channel without a guide.
	code, later, _ := set(bare, now+3600, now+7200)
	if code != http.StatusOK || !later.Timed || later.UntilStopped || later.Start != now+3600 || later.Stop != now+7200 ||
		later.State != store.RecordingScheduled || later.Title == "" {
		t.Fatalf("an hour from now: %d %+v", code, later)
	}
	if rec.woken != 0 {
		t.Errorf("woken %d times for one to come", rec.woken)
	}
	// The same channel, at a time that overlaps it, is refused; right after
	// it is not.
	if code, _, e := set(bare, now+5400, now+9000); code != http.StatusConflict || e != errOverlaps {
		t.Errorf("overlapping: %d %s", code, e)
	}
	if code, after, _ := set(bare, now+7200, now+9000); code != http.StatusOK || after.ID == later.ID {
		t.Errorf("right after: %d %+v", code, after)
	}
	// A start that has passed records from now, at once.
	code, fromNow, _ := set(ids["Channel 1"], now-600, now+1800)
	if code != http.StatusOK || fromNow.Start != now || fromNow.Stop != now+1800 || rec.woken != 1 {
		t.Errorf("from now: %d %+v, woken %d", code, fromNow, rec.woken)
	}

	// Titles come from a programme that fills half of the time or more.
	for _, c := range []struct {
		start, stop int64
		title       string
	}{
		{now + 4200, now + 6600, "P3"},   // inside P3
		{now + 6000, now + 8400, "P3"},   // half in P3, half in P4
		{now + 10200, now + 15000, "P5"}, // ten minutes of P4, an hour of P5, ten minutes of P6
		{now + 18000, now + 28800, "Channel 0"},
	} {
		if code, got, _ := set(ids["Channel 0"], c.start, c.stop); code != http.StatusOK || got.Title != c.title {
			t.Errorf("%d to %d: %d %q", c.start-now, c.stop-now, code, got.Title)
		} else if err := h.store.SetRecordingState(ctx, got.ID, store.RecordingCancelled, "", "", 0, ""); err != nil {
			t.Fatal(err)
		}
	}

	// Refused: a time that has passed, too short, too long, too far ahead.
	if code, _, e := set(bare, now-7200, now-3600); code != http.StatusConflict || e != errEnded {
		t.Errorf("passed: %d %s", code, e)
	}
	for _, c := range [][2]int64{
		{now + 20000, now + 20030},
		{now + 20000, now + 20000 + 25*3600},
		{now + 8*24*3600, now + 8*24*3600 + 3600},
		{now + 20000, now + 19000},
	} {
		if code, _, e := set(bare, c[0], c[1]); code != http.StatusBadRequest || e != errBadRequest {
			t.Errorf("%d to %d: %d %s", c[0]-now, c[1]-now, code, e)
		}
	}
	// The list says which are set by time.
	var list struct{ Recordings []recording }
	h.call("GET", Prefix+"recordings", token, "", &list)
	timed := 0
	for _, r := range list.Recordings {
		if r.Timed {
			timed++
		}
	}
	if timed != 3 {
		t.Errorf("listed %+v", list.Recordings)
	}
}

// twoAccounts is a harness with a recorder and two boxes: A's, of the
// household's account, and B's, of another account that uses the same
// lineup. It returns the channels' IDs and the boxes' tokens.
func twoAccounts(t *testing.T) (h *harness, ids map[string]int64, tokenA, tokenB string) {
	t.Helper()
	h = newHarness(t)
	ids = h.addGuide()
	h.approve(macA)
	h.approve(macB)
	ctx := context.Background()
	guests, err := h.store.AddAccount(ctx, "guests")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.SetDeviceAccount(ctx, macB, guests.ID); err != nil {
		t.Fatal(err)
	}
	if err := h.store.SetRecordingsCap(ctx, 10); err != nil {
		t.Fatal(err)
	}
	h.api.UseRecorder(&fakeRecorder{})
	return h, ids, h.session(macA).Token, h.session(macB).Token
}

// The server records a programme once, for everyone who uses the lineup: a
// box of another account that asks for what an account has recorded or
// scheduled already is told so, and is handed nothing of it (D173).
func TestAnotherAccountsRecordingIsNotHandedOver(t *testing.T) {
	h, ids, tokenA, tokenB := twoAccounts(t)
	ch := ids["Channel 0"]
	next := h.now.Add(1).Truncate(3600e9).Add(3600e9).Unix() // P3 begins at the next hour
	// The answer holds the error and nothing of the recording.
	refused := func(what, token, body string) {
		t.Helper()
		var got map[string]any
		if code := h.call("POST", Prefix+"recordings", token, body, &got); code != http.StatusConflict ||
			len(got) != 1 || got["error"] != errTaken {
			t.Errorf("%s: %d %v", what, code, got)
		}
	}
	listed := func(token string) []recording {
		var list struct{ Recordings []recording }
		h.call("GET", Prefix+"recordings", token, "", &list)
		return list.Recordings
	}

	// A programme to come, which the first account scheduled.
	body := fmt.Sprintf(`{"channel":%d,"start":%d}`, ch, next)
	var first recording
	if code := h.call("POST", Prefix+"recordings", tokenA, body, &first); code != http.StatusOK || first.State != store.RecordingScheduled {
		t.Fatalf("scheduled: %d %+v", code, first)
	}
	refused("the same programme", tokenB, body)
	if got := listed(tokenB); len(got) != 0 {
		t.Errorf("the second account lists %+v", got)
	}
	if got := listed(tokenA); len(got) != 1 || got[0].ID != first.ID || got[0].State != store.RecordingScheduled {
		t.Errorf("the first account lists %+v", got)
	}

	// Called off, it is free: the second account's is a recording of its own.
	h.call("DELETE", fmt.Sprintf("%srecordings/%d", Prefix, first.ID), tokenA, "", &first)
	var second recording
	if code := h.call("POST", Prefix+"recordings", tokenB, body, &second); code != http.StatusOK || second.State != store.RecordingScheduled {
		t.Fatalf("scheduled after it was called off: %d %+v", code, second)
	}
	if got := listed(tokenA); len(got) != 0 {
		t.Errorf("the first account lists %+v", got)
	}
	h.call("DELETE", fmt.Sprintf("%srecordings/%d", Prefix, second.ID), tokenB, "", &second)

	// The channel from now on, and at a time that overlaps it.
	var now recording
	if code := h.call("POST", Prefix+"recordings", tokenA, fmt.Sprintf(`{"channel":%d,"now":true}`, ch), &now); code != http.StatusOK {
		t.Fatalf("now: %d %+v", code, now)
	}
	refused("the channel now", tokenB, fmt.Sprintf(`{"channel":%d,"now":true}`, ch))
	refused("the programme on now", tokenB, fmt.Sprintf(`{"channel":%d,"start":%d}`, ch, h.now.Unix()))
	refused("a time inside it", tokenB, fmt.Sprintf(`{"channel":%d,"start":%d,"stop":%d}`, ch, h.now.Add(time.Minute).Unix(), h.now.Add(10*time.Minute).Unix()))
	if got := listed(tokenA); len(got) != 1 || got[0].ID != now.ID {
		t.Errorf("the first account lists %+v", got)
	}
	// The same account's other box is given what the account has.
	var again recording
	if code := h.call("POST", Prefix+"recordings", tokenA, fmt.Sprintf(`{"channel":%d,"now":true}`, ch), &again); code != http.StatusOK || again.ID != now.ID {
		t.Errorf("again: %d %+v", code, again)
	}
}

// A recording that is under way is the first account's still; one that was
// stopped, which kept what it had written, leaves the rest of the programme
// to whoever asks next, as a recording of its own (D173).
func TestAnotherAccountsRecordingUnderWayAndStopped(t *testing.T) {
	h, ids, tokenA, tokenB := twoAccounts(t)
	ctx := context.Background()
	ch := ids["Channel 0"]
	onNow := fmt.Sprintf(`{"channel":%d,"start":%d}`, ch, h.now.Unix()) // P2 is on now
	var first recording
	if code := h.call("POST", Prefix+"recordings", tokenA, onNow, &first); code != http.StatusOK {
		t.Fatalf("the first account's: %d %+v", code, first)
	}
	if err := h.store.SetRecordingState(ctx, first.ID, store.RecordingRecording, "", "", 0, ""); err != nil {
		t.Fatal(err)
	}
	for what, body := range map[string]string{"the programme on now": onNow, "the channel from now on": fmt.Sprintf(`{"channel":%d,"now":true}`, ch)} {
		var got map[string]any
		if code := h.call("POST", Prefix+"recordings", tokenB, body, &got); code != http.StatusConflict || len(got) != 1 || got["error"] != errTaken {
			t.Errorf("%s, while it is under way: %d %v", what, code, got)
		}
	}
	// Stopped a minute in: what it wrote is kept, and the rest is the second
	// account's.
	h.now = h.now.Add(time.Minute)
	if err := h.store.SetRecordingState(ctx, first.ID, store.RecordingDone, "", "", 0, ""); err != nil {
		t.Fatal(err)
	}
	var rest recording
	if code := h.call("POST", Prefix+"recordings", tokenB, onNow, &rest); code != http.StatusOK || rest.ID == first.ID {
		t.Errorf("the rest of the programme: %d %+v", code, rest)
	}
	var list struct{ Recordings []recording }
	h.call("GET", Prefix+"recordings", tokenB, "", &list)
	if len(list.Recordings) != 1 || list.Recordings[0].ID != rest.ID {
		t.Errorf("the second account lists %+v", list.Recordings)
	}
}

// A recording that failed part-way through a programme on now keeps its
// part: whoever asks for the programme again, the same account or another,
// records the rest of it as a recording of its own, and the part stays the
// first account's (D173).
func TestRecordingAgainKeepsTheFirstPart(t *testing.T) {
	h, ids, tokenA, tokenB := twoAccounts(t)
	ctx := context.Background()
	onNow := fmt.Sprintf(`{"channel":%d,"start":%d}`, ids["Channel 0"], h.now.Unix()) // P2 is on now
	var first recording
	if code := h.call("POST", Prefix+"recordings", tokenA, onNow, &first); code != http.StatusOK {
		t.Fatalf("the first: %d %+v", code, first)
	}
	fail := func(id int64) {
		t.Helper()
		h.now = h.now.Add(time.Minute)
		if err := h.store.SetRecordingState(ctx, id, store.RecordingFailed, "", fmt.Sprintf("part %d.ts", id), 188,
			"the recordings folder is full"); err != nil {
			t.Fatal(err)
		}
	}
	fail(first.ID)
	ended := []int64{first.ID}
	for what, token := range map[string]string{"the same account": tokenA, "another account": tokenB} {
		var rest recording
		if code := h.call("POST", Prefix+"recordings", token, onNow, &rest); code != http.StatusOK || rest.State != store.RecordingScheduled ||
			rest.Start != h.now.Unix() || rest.Stop != first.Stop || rest.Title != first.Title {
			t.Fatalf("%s: %d %+v", what, code, rest)
		}
		var list struct{ Recordings []recording }
		h.call("GET", Prefix+"recordings", token, "", &list)
		if len(list.Recordings) != 1 || list.Recordings[0].ID != rest.ID {
			t.Errorf("%s lists %+v", what, list.Recordings)
		}
		fail(rest.ID)
		ended = append(ended, rest.ID)
	}
	for _, id := range ended {
		if rec, err := h.store.RecordingByID(ctx, id); err != nil || rec.State != store.RecordingFailed || rec.File != fmt.Sprintf("part %d.ts", id) || rec.Size != 188 {
			t.Errorf("a part %+v, %v", rec, err)
		}
	}
	if rec, _ := h.store.RecordingByID(ctx, first.ID); rec.AccountID != 1 {
		t.Errorf("the first part is account %d's", rec.AccountID)
	}

	// The channel from now on, within the second that the last one failed in.
	if code := h.call("POST", Prefix+"recordings", tokenA, fmt.Sprintf(`{"channel":%d,"now":true}`, ids["Channel 0"]), &first); code != http.StatusOK {
		t.Fatalf("now: %d %+v", code, first)
	}
	if err := h.store.SetRecordingState(ctx, first.ID, store.RecordingFailed, "", "short.ts", 188, "the recordings folder is full"); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{fmt.Sprintf(`{"channel":%d,"now":true}`, ids["Channel 0"]),
		fmt.Sprintf(`{"channel":%d,"start":%d,"stop":%d}`, ids["Channel 0"], h.now.Unix(), h.now.Add(10*time.Minute).Unix())} {
		if code, e := h.errorCodeBody("POST", Prefix+"recordings", tokenA, body); code != http.StatusConflict || e != errRecorded {
			t.Errorf("in the same second, %s: %d %s", body, code, e)
		}
	}
}
