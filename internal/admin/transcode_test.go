// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"overscan.gureet.ca/internal/hub"
)

// transcoder stands in for a hub whose ffmpeg can do what encoder says.
type transcoder struct {
	fakeStreams
	convert bool
	encoder hub.Encoder
}

func (f transcoder) CanConvert() bool     { return f.convert }
func (f transcoder) Encoder() hub.Encoder { return f.encoder }

func TestTranscodeSetting(t *testing.T) {
	ta := newTestAdmin(t)
	c, h := ta.withLineup()
	csrf := h[1]
	hx := []string{"HX-Request", "true"}
	playback := func() string { return ta.do("GET", "/admin/settings/playback", nil, c).Body.String() }
	converting := func() string { return ta.do("GET", "/admin/settings/converting", nil, c).Body.String() }

	// Without ffmpeg, or with one that lacks libx264, it cannot.
	mustContain(t, "Converting without ffmpeg", converting(), "<h1>Converting</h1>",
		"This server cannot convert pictures: it lacks an ffmpeg with libx264, so every stream plays as its source sends it.",
		`<select id="transcode" name="at_once" aria-describedby="transcode-text" disabled>`,
		`<option value="0" selected>None: it is off</option>`)
	mustContain(t, "Playback without ffmpeg", playback(), "There is no ffmpeg to run, so streams play as they are.",
		`<input class="switch" type="checkbox" role="switch" id="convert" name="convert" value="1" checked disabled aria-describedby="convert-text">`)
	// With ffmpeg and libx264 but no ffprobe, live channels can be
	// transcoded: the setting is open, and the Converting page does not
	// say that the server cannot. Films and episodes still need ffprobe.
	ta.UseStreams(transcoder{encoder: hub.Encoder{H264: true, ToneMap: true}})
	page := converting()
	mustContain(t, "Converting without ffprobe", page, "There is no ffprobe to run, so films and episodes go to boxes as they are.",
		`<select id="transcode" name="at_once" aria-describedby="transcode-text">`)
	if strings.Contains(page, "This server cannot convert") {
		t.Errorf("the Converting page, with ffmpeg but no ffprobe: %s", page)
	}
	ta.UseStreams(transcoder{convert: true})
	mustContain(t, "Converting without libx264", converting(), "it lacks an ffmpeg with libx264")
	mustContain(t, "Playback without libx264", playback(),
		`<input class="switch" type="checkbox" role="switch" id="convert" name="convert" value="1" checked aria-describedby="convert-text">`)
	ta.UseStreams(transcoder{convert: true, encoder: hub.Encoder{H264: true}})
	mustContain(t, "Converting without zscale", converting(), "This server's ffmpeg has no zscale filter, so HDR pictures that it converts come out washed out.",
		`<select id="transcode" name="at_once" aria-describedby="transcode-text">`)

	ta.UseStreams(transcoder{convert: true, encoder: hub.Encoder{H264: true, ToneMap: true}})
	rec := ta.do("POST", "/admin/settings/transcode", lineupForm(csrf, "", "at_once", "2"), c, hx...)
	mustContain(t, "turned on", rec.Body.String(), "This server converts up to 2 streams at a time with its processor.",
		"This server converts up to 2 streams at a time, with its processor", `<option value="2" selected>2</option>`)
	if n, err := ta.st.Transcodes(context.Background()); err != nil || n != 2 {
		t.Errorf("transcodes %d, %v", n, err)
	}
	for _, bad := range []string{"4", "-1", "two", ""} {
		rec := ta.do("POST", "/admin/settings/transcode", lineupForm(csrf, "", "at_once", bad), c, hx...)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%q: status %d", bad, rec.Code)
		}
		mustContain(t, "a bad choice", rec.Body.String(), "Choose how many streams at a time, from none to 3.")
	}
	rec = ta.do("POST", "/admin/settings/transcode", lineupForm(csrf, "", "at_once", "0"), c, hx...)
	mustContain(t, "turned off", rec.Body.String(), "Films whose video a box cannot play go to it as they are.")
	if rec = ta.do("POST", "/admin/settings/transcode", lineupForm(csrf, "", "at_once", "1"), c); rec.Code != http.StatusSeeOther {
		t.Errorf("without htmx: status %d", rec.Code)
	}

	// In the API.
	var got apiSettings
	rec = ta.apiDo("GET", "settings", "", c)
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.TranscodeVideo != 1 {
		t.Errorf("settings: status %d, %s", rec.Code, rec.Body)
	}
	rec = ta.apiDo("PATCH", "settings", `{"transcode_video": 3}`, c, h...)
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.TranscodeVideo != 3 {
		t.Errorf("set to 3: status %d, %s", rec.Code, rec.Body)
	}
	for _, bad := range []string{`{"transcode_video": 4}`, `{"transcode_video": -1}`, `{"transcode_video": 1.5}`, `{"transcode_video": true}`} {
		apiErrorOf(t, ta.apiDo("PATCH", "settings", bad, c, h...), http.StatusBadRequest, "bad_json")
	}
	if n, _ := ta.st.Transcodes(context.Background()); n != 3 {
		t.Errorf("transcodes %d after bad requests", n)
	}
}

// TestConversionSwitches turns off, and on again, the conversion of films
// whose sound a box cannot play, and Jellyfin's transcoding of those whose
// video it cannot (D78), from the Playback and Converting pages and in the API.
func TestConversionSwitches(t *testing.T) {
	ta := newTestAdmin(t)
	c, h := ta.withLineup()
	csrf := h[1]
	hx := []string{"HX-Request", "true"}
	ta.UseStreams(transcoder{convert: true, encoder: hub.Encoder{H264: true, ToneMap: true}})
	ctx := context.Background()

	mustContain(t, "Playback at first", ta.do("GET", "/admin/settings/playback", nil, c).Body.String(),
		`<input class="switch" type="checkbox" role="switch" id="convert" name="convert" value="1" checked aria-describedby="convert-text">`,
		"the sound becomes Dolby Digital, and the picture stays as it is.")
	mustContain(t, "Converting at first", ta.do("GET", "/admin/settings/converting", nil, c).Body.String(),
		`<input class="switch" type="checkbox" role="switch" id="server-transcode" name="server" value="1" checked aria-describedby="server-transcode-text">`)

	rec := ta.do("POST", "/admin/settings/convert", lineupForm(csrf, ""), c, hx...)
	mustContain(t, "convert off", rec.Body.String(), "Films whose sound or file a box cannot play go to it as they are, from their next start.",
		`<input class="switch" type="checkbox" role="switch" id="convert" name="convert" value="1" aria-describedby="convert-text">`)
	rec = ta.do("POST", "/admin/settings/server-transcode", lineupForm(csrf, ""), c, hx...)
	mustContain(t, "server off", rec.Body.String(), "Films of Jellyfin servers whose picture a box cannot play go to it as they are, from their next start.",
		`id="server-transcode" name="server" value="1" aria-describedby`)
	if on, err := ta.st.ConvertsSound(ctx); err != nil || on {
		t.Errorf("converts %v, %v", on, err)
	}
	if on, err := ta.st.ServerTranscodes(ctx); err != nil || on {
		t.Errorf("server transcodes %v, %v", on, err)
	}
	rec = ta.do("POST", "/admin/settings/convert", lineupForm(csrf, "", "convert", "1"), c, hx...)
	mustContain(t, "convert on", rec.Body.String(), "Films whose sound or file a box cannot play go through ffmpeg, which converts them, from their next start.")

	// In the API.
	var got apiSettings
	rec = ta.apiDo("GET", "settings", "", c)
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || !got.ConvertSound || got.ServerTranscodes {
		t.Errorf("settings: status %d, %s", rec.Code, rec.Body)
	}
	rec = ta.apiDo("PATCH", "settings", `{"convert_sound": false, "server_transcodes": true}`, c, h...)
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.ConvertSound || !got.ServerTranscodes {
		t.Errorf("set: status %d, %s", rec.Code, rec.Body)
	}
	for _, bad := range []string{`{"convert_sound": 1}`, `{"server_transcodes": "no"}`} {
		apiErrorOf(t, ta.apiDo("PATCH", "settings", bad, c, h...), http.StatusBadRequest, "bad_json")
	}
}
