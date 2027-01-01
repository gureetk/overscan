// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"overscan.gureet.ca/internal/hub"
	"overscan.gureet.ca/internal/store"
)

// A person's page and the API choose their output profile; a device's panel
// offers its own once this server converts (D110).
func TestOutputProfiles(t *testing.T) {
	ta := newTestAdmin(t)
	var logs bytes.Buffer
	ta.log = slog.New(slog.NewTextHandler(&logs, nil))
	c, h := ta.withLineup()
	csrf := h[1]
	hx := []string{"HX-Request", "true"}
	ctx := context.Background()
	if _, err := ta.st.ApproveDevice(ctx, "00:1A:79:00:00:01", store.HouseholdAccount, "Lounge"); err != nil {
		t.Fatal(err)
	}

	open := "/admin/accounts/1?device=" + url.QueryEscape("00:1A:79:00:00:01")
	// Without ffmpeg: the page offers it, and says why it would do nothing.
	page := ta.do("GET", "/admin/accounts/1", nil, c).Body.String()
	mustContain(t, "the account's page", page, `<label for="live">Live channels</label>`, `<option value="source" selected>As the source sends it</option>`,
		`<option value="h264-720p">H.264, up to 720p</option>`, "This server cannot convert: it lacks an ffmpeg with libx264")
	mustNotContain(t, "a device, while the server cannot convert", ta.do("GET", open, nil, c).Body.String(), `id="d-live"`)

	rec := ta.do("POST", "/admin/accounts/1/live", lineupForm(csrf, "", "output_profile", "h264-720p"), c, hx...)
	mustContain(t, "after choosing", rec.Body.String(),
		"Household gets live channels made H.264, up to 720p by this server, from the next channel that starts.", `<option value="h264-720p" selected>`)
	if !strings.Contains(logs.String(), `msg="an account's output profile set in the admin" account=Household output_profile=h264-720p`) {
		t.Errorf("logs:\n%s", logs.String())
	}
	if rec := ta.do("POST", "/admin/accounts/1/live", lineupForm(csrf, "", "output_profile", "8k"), c, hx...); rec.Code != http.StatusBadRequest ||
		!strings.Contains(rec.Body.String(), "Choose an output profile: source, h264-720p, h264-1080p, hevc-1080p, hevc-4k, hevc-4k-10bit, or one made under Converting, in Settings.") {
		t.Errorf("an unknown profile: status %d", rec.Code)
	}

	// With transcoding on, the devices offer their own.
	ta.UseStreams(transcoder{convert: true, encoder: hub.Encoder{H264: true}})
	if err := ta.st.SetTranscodes(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if page := ta.do("GET", "/admin/accounts/1", nil, c).Body.String(); strings.Contains(page, "This server cannot convert") ||
		strings.Contains(page, "Converting is off") {
		t.Error("the account's page still says that it would do nothing")
	}
	page = ta.do("GET", open, nil, c).Body.String()
	mustContain(t, "a device", page, `<label for="d-live">Live channels</label>`, `<option value="" selected>As the rest of Household</option>`)
	form := lineupForm(csrf, "", "output_profile", "source")
	form.Set("back", open)
	form.Set("label", "Lounge")
	rec = ta.do("POST", "/admin/devices/00:1A:79:00:00:01/save", form, c, hx...)
	mustContain(t, "a device's own", rec.Body.String(), "Saved.", `<option value="source" selected>As the source sends it</option>`)
	if d, _ := ta.st.Device(ctx, "00:1A:79:00:00:01"); d.OutputProfile != "source" {
		t.Errorf("the device: %+v", d)
	}

	// The API.
	rec = ta.apiDo("PATCH", "accounts/1", `{"output_profile": "h264-1080p"}`, c, h...)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"output_profile": "h264-1080p"`) {
		t.Errorf("PATCH the account: status %d, %s", rec.Code, rec.Body)
	}
	rec = ta.apiDo("PATCH", "devices/00:1A:79:00:00:01", `{"output_profile": ""}`, c, h...)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"output_profile": ""`) {
		t.Errorf("PATCH the device: status %d, %s", rec.Code, rec.Body)
	}
	for path, body := range map[string]string{"accounts/1": `{"output_profile": ""}`, "devices/00:1A:79:00:00:01": `{"output_profile": "4k"}`} {
		if rec := ta.apiDo("PATCH", path, body, c, h...); rec.Code != http.StatusBadRequest ||
			!strings.Contains(rec.Body.String(), `"bad_output_profile"`) {
			t.Errorf("PATCH %s %s: status %d, %s", path, body, rec.Code, rec.Body)
		}
	}
}
