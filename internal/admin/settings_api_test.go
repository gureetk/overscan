// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// A change of several settings with one that is refused changes none of
// them, whichever it is.
func TestSettingsChangeTogether(t *testing.T) {
	ta := newTestAdmin(t)
	c, h := ta.withLineup()
	good := map[string]string{
		"live_transcode": `{"mode": "never"}`, "vod_transcode": `{"mode": "never"}`, "gpu_transcodes": "3",
		"repair_default": "true", "repair_hls": "true", "transcode_video": "2", "convert_sound": "false",
		"server_transcodes": "false", "adult_marks": `"hide"`, "radio_apart": "true", "tmdb_language": `"en-GB"`,
		"recordings_until": `"stopped"`, "recordings_max_hours": "3", "timeshift_minutes": "45", "shared_tuner": "false",
		"outputs": "true", "outputs_anywhere": "true", "tmdb_pictures": "true", "guide_placeholders": "60",
	}
	bad := map[string]string{
		"live_transcode": `{"mode": "always", "profile": "none"}`, "vod_transcode": `{"mode": "always", "profile": "none"}`,
		"gpu_transcodes": "-1", "repair_default": `"on"`, "repair_hls": "1", "transcode_video": "-1", "convert_sound": "1",
		"server_transcodes": "1", "adult_marks": `"loud"`, "radio_apart": "1", "tmdb_language": `"English"`,
		"tmdb_key": `"two words"`, "recordings_cap": "-1", "recordings_until": `"dawn"`, "recordings_max_hours": "0",
		"timeshift_minutes": "241", "shared_tuner": "1", "outputs": "1", "outputs_anywhere": "1", "tmdb_pictures": "1",
		"guide_placeholders": "45", "volume": "11",
	}
	body := func(values map[string]string) string {
		var fields []string
		for _, name := range slices.Sorted(maps.Keys(values)) {
			fields = append(fields, `"`+name+`": `+values[name])
		}
		return "{" + strings.Join(fields, ", ") + "}"
	}
	before := ta.apiDo("GET", "settings", "", c, h...).Body.String()
	for name, value := range bad {
		values := maps.Clone(good)
		values[name] = value
		if rec := ta.apiDo("PATCH", "settings", body(values), c, h...); rec.Code != http.StatusBadRequest {
			t.Errorf("%s %s: status %d, %s", name, value, rec.Code, rec.Body)
		}
		if after := ta.apiDo("GET", "settings", "", c, h...).Body.String(); after != before {
			t.Fatalf("%s %s was refused, and the settings became\n%s\nfrom\n%s", name, value, after, before)
		}
	}

	rec := ta.apiDo("PATCH", "settings", body(good), c, h...)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, %s", rec.Code, rec.Body)
	}
	for _, want := range []string{`"adult_marks":"hide"`, `"guide_placeholders":60`, `"outputs_anywhere":true`,
		`"recordings_until":"stopped"`, `"timeshift_minutes":45`, `"tmdb_language":"en-GB"`} {
		if !strings.Contains(strings.ReplaceAll(rec.Body.String(), `": `, `":`), want) {
			t.Errorf("no %s in %s", want, rec.Body)
		}
	}
}
