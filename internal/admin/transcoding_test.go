// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"overscan.gureet.ca/internal/hub"
	"overscan.gureet.ca/internal/streamprofile"
)

// The API's profiles and what is transcoded of live TV, a group and a
// channel (D147).
func TestTranscodingInTheAPI(t *testing.T) {
	ta := newTestAdmin(t)
	c, h := ta.withLineup()

	// At first, the fixed profiles only, and everything as needed.
	var list struct{ Profiles []apiTranscodeProfile }
	rec := ta.apiDo("GET", "transcode-profiles", "", c)
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list.Profiles) != 6 || !list.Profiles[0].Fixed ||
		list.Profiles[1].Name != "h264-720p" || list.Profiles[1].Codec != nil {
		t.Fatalf("profiles at first: %d %s", rec.Code, rec.Body)
	}
	chs, _ := ta.channels(c, "")
	if a := chs["Alpha"]; a.Transcode.Mode != "as_needed" || a.Transcode.SetBy != nil || a.TranscodeOwn.Mode != "as_needed" {
		t.Errorf("Alpha at first: %+v", a)
	}
	if g := ta.groups(c)["News"]; g.Transcode.Mode != "as_needed" || g.Transcode.Profile != nil {
		t.Errorf("News at first: %+v", g.Transcode)
	}

	// Make one; what is left out takes its default.
	rec = ta.apiDo("POST", "transcode-profiles", `{"name": "kitchen", "codec": "hevc", "max_lines": 720, "max_kbps": 3000}`, c, h...)
	var p apiTranscodeProfile
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || rec.Code != http.StatusCreated || p.Fixed || *p.Codec != "hevc" ||
		*p.MaxLines != 720 || *p.MaxKbps != 3000 || *p.Quality != "medium" || *p.FrameRate != "source" || !*p.Deinterlace ||
		!*p.HDRToSDR || *p.Sound != "aac" || p.Describes != "HEVC, up to 720p, medium quality, at most 3 Mbit/s, AAC in stereo" {
		t.Fatalf("made: %d %s", rec.Code, rec.Body)
	}
	apiErrorOf(t, ta.apiDo("POST", "transcode-profiles", `{"name": "kitchen"}`, c, h...), http.StatusConflict, "name_taken")
	apiErrorOf(t, ta.apiDo("POST", "transcode-profiles", `{"name": "Kitchen 2"}`, c, h...), http.StatusBadRequest, "bad_profile")
	apiErrorOf(t, ta.apiDo("POST", "transcode-profiles", `{"name": "source"}`, c, h...), http.StatusBadRequest, "bad_profile")
	apiErrorOf(t, ta.apiDo("POST", "transcode-profiles", `{"name": "big", "max_lines": 4320}`, c, h...), http.StatusBadRequest, "bad_profile")
	apiErrorOf(t, ta.apiDo("POST", "transcode-profiles", `{"name": "x", "sound": "dts"}`, c, h...), http.StatusBadRequest, "bad_profile")
	apiErrorOf(t, ta.apiDo("PATCH", "transcode-profiles/h264-720p", `{"quality": "low"}`, c, h...), http.StatusConflict, "fixed_profile")
	apiErrorOf(t, ta.apiDo("PATCH", "transcode-profiles/nobody", `{"quality": "low"}`, c, h...), http.StatusNotFound, "not_found")
	apiErrorOf(t, ta.apiDo("GET", "transcode-profiles/nobody", "", c), http.StatusNotFound, "not_found")

	// Live TV, a group and a channel name it, or never.
	rec = ta.apiDo("PATCH", "settings", `{"live_transcode": {"mode": "always", "profile": "kitchen"}}`, c, h...)
	var settings apiSettings
	if err := json.Unmarshal(rec.Body.Bytes(), &settings); err != nil || rec.Code != http.StatusOK ||
		settings.LiveTranscode.Mode != "always" || *settings.LiveTranscode.Profile != "kitchen" {
		t.Errorf("live TV: %d %s", rec.Code, rec.Body)
	}
	apiErrorOf(t, ta.apiDo("PATCH", "settings", `{"live_transcode": {"mode": "always", "profile": "source"}}`, c, h...), http.StatusBadRequest, "bad_transcode")
	apiErrorOf(t, ta.apiDo("PATCH", "settings", `{"live_transcode": {"mode": "always"}}`, c, h...), http.StatusBadRequest, "bad_transcode")
	apiErrorOf(t, ta.apiDo("PATCH", "settings", `{"live_transcode": {"mode": "sometimes"}}`, c, h...), http.StatusBadRequest, "bad_transcode")
	apiErrorOf(t, ta.apiDo("PATCH", "settings", `{"live_transcode": "never"}`, c, h...), http.StatusBadRequest, "bad_transcode")
	news := ta.groups(c)["News"]
	rec = ta.apiDo("PATCH", fmt.Sprintf("lineup/groups/%d", news.ID), `{"transcode": {"mode": "never"}}`, c, h...)
	var g apiGroup
	if err := json.Unmarshal(rec.Body.Bytes(), &g); err != nil || rec.Code != http.StatusOK || g.Transcode.Mode != "never" {
		t.Errorf("News: %d %s", rec.Code, rec.Body)
	}
	apiErrorOf(t, ta.apiDo("PATCH", fmt.Sprintf("lineup/groups/%d", news.ID), `{"transcode": {"mode": "always", "profile": "nobody"}}`, c, h...),
		http.StatusBadRequest, "bad_transcode")
	rec = ta.apiDo("PATCH", fmt.Sprintf("lineup/channels/%d", chs["Charlie"].ID), `{"transcode": {"mode": "always", "profile": "h264-1080p"}}`, c, h...)
	var e apiEntry
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil || rec.Code != http.StatusOK || e.TranscodeOwn.Mode != "always" ||
		*e.Transcode.Profile != "h264-1080p" || *e.Transcode.SetBy != "channel" {
		t.Errorf("Charlie: %d %s", rec.Code, rec.Body)
	}
	rec = ta.apiDo("PATCH", "lineup/channels", fmt.Sprintf(`{"ids": [%d], "transcode": {"mode": "never"}}`, chs["Delta"].ID), c, h...)
	if rec.Code != http.StatusOK {
		t.Errorf("Delta: %d %s", rec.Code, rec.Body)
	}
	apiErrorOf(t, ta.apiDo("PATCH", fmt.Sprintf("lineup/channels/%d", chs["Bravo"].ID), `{"transcode": {"mode": "always"}}`, c, h...),
		http.StatusBadRequest, "bad_json")
	chs, _ = ta.channels(c, "")
	for name, want := range map[string]string{"Alpha": "never group", "Bravo": "always live_tv", "Charlie": "always channel", "Delta": "never channel"} {
		got := chs[name].Transcode.Mode + " " + *chs[name].Transcode.SetBy
		if got != want {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
	}

	// In use, it stays; renamed, everything follows.
	apiErrorOf(t, ta.apiDo("DELETE", "transcode-profiles/kitchen", "", c, h...), http.StatusConflict, "profile_in_use")
	rec = ta.apiDo("PATCH", "transcode-profiles/kitchen", `{"name": "small", "quality": "low"}`, c, h...)
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || rec.Code != http.StatusOK || p.Name != "small" || *p.Quality != "low" ||
		!p.Uses.LiveTV || *p.Codec != "hevc" {
		t.Errorf("renamed: %d %s", rec.Code, rec.Body)
	}
	chs, _ = ta.channels(c, "")
	if b := chs["Bravo"]; *b.Transcode.Profile != "small" {
		t.Errorf("Bravo after the rename: %+v", b.Transcode)
	}
	rec = ta.apiDo("PATCH", "accounts/1", `{"output_profile": "small"}`, c, h...)
	if rec.Code != http.StatusOK {
		t.Errorf("the account takes it: %d %s", rec.Code, rec.Body)
	}
	apiErrorOf(t, ta.apiDo("PATCH", "accounts/1", `{"output_profile": "nobody"}`, c, h...), http.StatusBadRequest, "bad_output_profile")

	// Taken off everything, it goes.
	for _, call := range [][3]string{
		{"PATCH", "settings", `{"live_transcode": {"mode": "as_needed"}}`},
		{"PATCH", "accounts/1", `{"output_profile": "source"}`},
	} {
		if rec := ta.apiDo(call[0], call[1], call[2], c, h...); rec.Code != http.StatusOK {
			t.Fatalf("%v: %d %s", call, rec.Code, rec.Body)
		}
	}
	if rec := ta.apiDo("DELETE", "transcode-profiles/small", "", c, h...); rec.Code != http.StatusNoContent {
		t.Errorf("removed: %d %s", rec.Code, rec.Body)
	}
	apiErrorOf(t, ta.apiDo("DELETE", "transcode-profiles/h264-720p", "", c, h...), http.StatusConflict, "fixed_profile")
	apiErrorOf(t, ta.apiDo("DELETE", "transcode-profiles/small", "", c, h...), http.StatusNotFound, "not_found")
}

// Profiles of a large size and at 10 bits, in the API and on the page, which
// says what they take (D206).
func TestLargeProfiles(t *testing.T) {
	ta := newTestAdmin(t)
	c, h := ta.withLineup()
	rec := ta.apiDo("POST", "transcode-profiles", `{"name": "cinema", "codec": "hevc", "max_lines": 2160, "ten_bit": true, "hdr_to_sdr": false}`, c, h...)
	var p apiTranscodeProfile
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || rec.Code != http.StatusCreated || *p.MaxLines != 2160 || !*p.TenBit ||
		p.Describes != "HEVC at 10 bits, up to 4K, medium quality, HDR kept, AAC in stereo" {
		t.Fatalf("made: %d %s", rec.Code, rec.Body)
	}
	apiErrorOf(t, ta.apiDo("PATCH", "transcode-profiles/cinema", `{"codec": "h264"}`, c, h...), http.StatusBadRequest, "bad_profile")
	rec = ta.apiDo("PATCH", "transcode-profiles/cinema", `{"codec": "h264", "ten_bit": false, "max_lines": 1440}`, c, h...)
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || rec.Code != http.StatusOK || *p.MaxLines != 1440 || *p.TenBit {
		t.Errorf("changed: %d %s", rec.Code, rec.Body)
	}
	for _, name := range []string{"hevc-1080p", "hevc-4k", "hevc-4k-10bit"} {
		apiErrorOf(t, ta.apiDo("POST", "transcode-profiles", `{"name": "`+name+`"}`, c, h...), http.StatusBadRequest, "bad_profile")
		apiErrorOf(t, ta.apiDo("PATCH", "transcode-profiles/"+name, `{"quality": "low"}`, c, h...), http.StatusConflict, "fixed_profile")
		apiErrorOf(t, ta.apiDo("DELETE", "transcode-profiles/"+name, "", c, h...), http.StatusConflict, "fixed_profile")
		if rec := ta.apiDo("PATCH", "accounts/1", `{"output_profile": "`+name+`"}`, c, h...); rec.Code != http.StatusOK {
			t.Errorf("the account takes %s: %d %s", name, rec.Code, rec.Body)
		}
	}

	hx := []string{"HX-Request", "true"}
	page := ta.do("GET", "/admin/settings/converting", nil, c).Body.String()
	mustContain(t, "the page", page, "4K is heavy.", "Nothing on this server makes HEVC at 10 bits",
		`<option value="2160">4K</option>`, `<option value="1440">1440p</option>`, `name="ten_bit"`,
		"HEVC at 10 bits, up to 4K, HDR kept, with AAC in stereo", `<option value="always:hevc-4k">Always, HEVC, up to 4K</option>`)
	ta.UseStreams(transcoder{convert: true, encoder: hub.Encoder{H264: true, HEVC: true, HEVC10: true}})
	mustNotContain(t, "with 10 bits", ta.do("GET", "/admin/settings/converting", nil, c).Body.String(), "Nothing on this server makes HEVC at 10 bits")
	form := func(name, lines string) string {
		return ta.do("POST", "/admin/transcoding", lineupForm(h[1], "", "name", name, "codec", "hevc", "max_lines", lines, "ten_bit", "1"), c, hx...).Body.String()
	}
	mustContain(t, "after making one", form("film-night", "2160"), "Made film-night: HEVC at 10 bits, up to 4K,", "few processors make 4K as fast as it plays")
	mustNotContain(t, "after making a small one", form("small", "720"), "few processors make 4K as fast as it plays")
	mustContain(t, "its page", ta.do("GET", "/admin/transcoding/profiles/film-night", nil, c).Body.String(),
		`<option value="2160" selected>4K</option>`, `name="ten_bit" value="1" checked`)
}

// A profile that a household had by a name that is now a fixed one's stays
// as it was, and can be changed, renamed and removed; the fixed one then
// shows (D206).
func TestOwnProfileBeforeAFixedOne(t *testing.T) {
	ta := newTestAdmin(t)
	c, h := ta.withLineup()
	// The admin refuses the name now, so the store takes it, as a database
	// from before D206 has it.
	before, err := streamprofile.Check(streamprofile.Profile{Name: "before", Codec: streamprofile.HEVC, MaxLines: 1080, Quality: streamprofile.Low})
	if err != nil {
		t.Fatal(err)
	}
	before.Name = "hevc-1080p"
	if err := ta.st.AddTranscodeProfile(t.Context(), before); err != nil {
		t.Fatal(err)
	}
	of := func(name string) (found []apiTranscodeProfile) {
		var list struct{ Profiles []apiTranscodeProfile }
		if err := json.Unmarshal(ta.apiDo("GET", "transcode-profiles", "", c).Body.Bytes(), &list); err != nil {
			t.Fatal(err)
		}
		for _, p := range list.Profiles {
			if p.Name == name {
				found = append(found, p)
			}
		}
		return found
	}
	if got := of("hevc-1080p"); len(got) != 1 || got[0].Fixed || *got[0].Quality != "low" {
		t.Errorf("listed %+v", got)
	}
	if rec := ta.apiDo("PATCH", "accounts/1", `{"output_profile": "hevc-1080p"}`, c, h...); rec.Code != http.StatusOK {
		t.Fatalf("the account takes it: %d %s", rec.Code, rec.Body)
	}
	if rec := ta.apiDo("PATCH", "transcode-profiles/hevc-1080p", `{"quality": "medium"}`, c, h...); rec.Code != http.StatusOK {
		t.Errorf("changed: %d %s", rec.Code, rec.Body)
	}
	if rec := ta.do("GET", "/admin/transcoding/profiles/hevc-1080p", nil, c); rec.Code != http.StatusOK {
		t.Errorf("its page: %d", rec.Code)
	}
	if rec := ta.apiDo("PATCH", "transcode-profiles/hevc-1080p", `{"name": "living-room"}`, c, h...); rec.Code != http.StatusOK {
		t.Errorf("renamed: %d %s", rec.Code, rec.Body)
	}
	if p, err := ta.st.AccountOutputProfile(t.Context(), 1); err != nil || p.Name != "living-room" || p.Quality != "medium" {
		t.Errorf("the account's: %+v, %v", p, err)
	}
	if got := of("hevc-1080p"); len(got) != 1 || !got[0].Fixed {
		t.Errorf("listed after the rename %+v", got)
	}
}
