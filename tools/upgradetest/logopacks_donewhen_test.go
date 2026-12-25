// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Logo packs (D178), walked end to end with this tool's fictional provider:
// a made-up pack, uploaded on the Logos page as a browser uploads it, gives
// a box, a Stalker client, the playlist and the Xtream login the right
// logo of each channel that it has one for, and no wrong one of the names
// that are nearly the same; the choice of which logos come first, a logo
// set by hand and a pack turned off are followed; and the matches come
// back after a restart. A logo chosen from the pack by hand (D179) follows
// its picture into the pack's new file and goes with the pack, and a logo
// that ten channels share gives way to the pack's once shared logos come
// last. That an upgrade changes no logo is the rest of this tool's work.
func TestLogoPacksDoneWhen(t *testing.T) {
	w := startWalk(t)
	p, a := w.p, w.a
	call := func(method, path string, body, out any) {
		t.Helper()
		w.call(t, method, path, body, out)
	}

	// Channels of the same name in two countries and in none, names that
	// are nearly the same, and a logo that is not there.
	for i, c := range []fakeChannel{
		{name: "UK: Meridian One HD", noLogo: true},
		{name: "US: Meridian One", noLogo: true},
		{name: "CA: Meridian One", noLogo: true},
		{name: "Meridian One", noLogo: true},
		{name: "UK: Meridian One +1", noLogo: true},
		{name: "UK: Meridian Sport 2", noLogo: true},
		{name: "Ferry TV", guide: "FerryTelevision.uk", noLogo: true},
		{key: "broken-tw", name: "UK: Tidal Weather"},
	} {
		if c.key == "" {
			c.key = "lp" + strconv.Itoa(i)
		}
		if c.group == "" {
			c.group = "Variety"
		}
		p.add("three", c)
	}
	for i := 1; i <= 10; i++ {
		p.add("three", fakeChannel{key: "quarry" + strconv.Itoa(i), name: "UK: Quarry " + strconv.Itoa(i), group: "Variety", sharedLogo: "stand-in"})
	}
	var three idName
	call("POST", "sources", map[string]any{"name": "three", "type": "m3u", "url": p.url + "/three.m3u", "max_connections": 2}, &three)
	if err := waitForSources(a, w.srv.started); err != nil {
		t.Fatal(err)
	}

	// The household's account, through everything that shows logos.
	call("PATCH", "settings", map[string]any{"outputs": true}, nil)
	call("PATCH", "accounts/1", map[string]any{"outputs": map[string]bool{"m3u": true, "xtream": true}}, nil)
	call("PUT", "accounts/1/login", map[string]any{"username": guestUser, "password": guestPassword}, nil)
	var token struct{ Token string }
	call("POST", "accounts/1/token", nil, &token)
	b := newBox(w.base, boxMAC)
	s, err := b.session()
	if err != nil {
		t.Fatal(err)
	}
	code, _ := s["code"].(string)
	call("POST", "pairings/"+code+"/approve", map[string]any{"label": "Den"}, nil)
	client := newStalker(w.base, clientMAC)
	_ = client.handshake()
	call("POST", "devices/"+url.PathEscape(clientMAC)+"/approve", map[string]any{"label": "Tablet"}, nil)

	// The pictures: the provider's logo and each of the pack's have a colour
	// of their own, so that what an output serves says which it is.
	const provider = "the provider's"
	colours := map[color.RGBA]string{{0x3d, 0xd9, 0xc1, 0xff}: provider}
	pack := func(names ...string) []byte {
		t.Helper()
		data, of, err := makePack(names...)
		if err != nil {
			t.Fatal(err)
		}
		maps.Copy(colours, of)
		return data
	}
	picture := func(address string) string {
		t.Helper()
		if address == "" {
			return ""
		}
		resp, err := http.Get(address)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Sprintf("status %d", resp.StatusCode)
		}
		img, _, err := image.Decode(resp.Body)
		if err != nil {
			t.Fatalf("%s: %v", address, err)
		}
		r, g, bl, al := img.At(img.Bounds().Dx()/2, img.Bounds().Dy()/2).RGBA()
		c := color.RGBA{uint8(r >> 8), uint8(g >> 8), uint8(bl >> 8), uint8(al >> 8)}
		if name, ok := colours[c]; ok {
			return name
		}
		return fmt.Sprintf("a picture of %v", c)
	}

	// Which picture each channel shows on each output, by its name.
	extinf := regexp.MustCompile(`(?m)^#EXTINF:.*$`)
	attrs := regexp.MustCompile(`tvg-name="([^"]*)"|tvg-logo="([^"]*)"`)
	outputs := map[string]func() map[string]string{
		"the box": func() map[string]string {
			var lineup struct {
				Channels []struct{ Name, Logo string }
			}
			if _, err := b.session(); err != nil {
				t.Fatal(err)
			}
			if err := b.call("GET", "channels", nil, &lineup); err != nil {
				t.Fatal(err)
			}
			out := map[string]string{}
			for _, c := range lineup.Channels {
				if c.Logo != "" {
					c.Logo = w.base + c.Logo
				}
				out[c.Name] = c.Logo
			}
			return out
		},
		"Stalker": func() map[string]string {
			if err := client.handshake(); err != nil {
				t.Fatal(err)
			}
			var all struct {
				Data []struct{ Name, Logo string }
			}
			if err := client.call("itv", "get_all_channels", nil, &all); err != nil {
				t.Fatal(err)
			}
			out := map[string]string{}
			for _, c := range all.Data {
				out[c.Name] = c.Logo
			}
			return out
		},
		"M3U": func() map[string]string {
			var playlist []byte
			if err := get(w.base, "/playlist/"+token.Token+".m3u", &playlist); err != nil {
				t.Fatal(err)
			}
			out := map[string]string{}
			for _, line := range extinf.FindAllString(string(playlist), -1) {
				name, logo := "", ""
				for _, m := range attrs.FindAllStringSubmatch(line, -1) {
					name, logo = name+m[1], logo+m[2]
				}
				out[name] = logo
			}
			return out
		},
		"Xtream": func() map[string]string {
			var live []struct {
				Name string `json:"name"`
				Icon string `json:"stream_icon"`
			}
			if err := get(w.base, "/player_api.php?username="+guestUser+"&password="+url.QueryEscape(guestPassword)+"&action=get_live_streams", &live); err != nil {
				t.Fatal(err)
			}
			out := map[string]string{}
			for _, c := range live {
				out[c.Name] = c.Icon
			}
			return out
		},
	}
	check := func(when string, want map[string]string) {
		t.Helper()
		// Logos are checked in the background.
		deadline := time.Now().Add(30 * time.Second)
		for {
			var wrong []string
			for _, output := range slices.Sorted(maps.Keys(outputs)) {
				got := outputs[output]()
				for name, picked := range want {
					address, ok := got[name]
					if !ok {
						t.Fatalf("%s, %s has no %s", when, output, name)
					}
					if shows := picture(address); shows != picked {
						wrong = append(wrong, fmt.Sprintf("%s: %s shows %q, want %q", output, name, shows, picked))
					}
				}
			}
			if len(wrong) == 0 {
				return
			}
			if time.Now().After(deadline) {
				slices.Sort(wrong)
				t.Errorf("%s:\n%s", when, strings.Join(wrong, "\n"))
				return
			}
			time.Sleep(250 * time.Millisecond)
		}
	}

	// Without a pack, channels show their provider's logos.
	want := map[string]string{"Granite News": provider, "Copper News": provider, "Summit News": provider,
		"UK: Meridian One HD": "", "US: Meridian One": "", "CA: Meridian One": "", "Meridian One": "", "UK: Meridian One +1": "",
		"UK: Meridian Sport 2": "", "Ferry TV": "", "UK: Quarry 1": provider, "UK: Quarry 3": provider}
	check("without a pack", want)

	// A pack that comes last fills only what is missing or does not load.
	pictures := []string{"united-kingdom/meridian-one-uk.png", "united-states/meridian-one-us.png",
		"united-kingdom/meridian-sport-uk.png", "united-kingdom/meridian-uk.png", "FerryTelevision.uk.png", "united-kingdom/tidal-weather-uk.png",
		"united-kingdom/granite-news-uk.png", "united-kingdom/copper-news-uk.png", "united-kingdom/quarry-3-uk.png"}
	id, err := a.uploadPack("Made up", "provider", pack(pictures...))
	if err != nil {
		t.Fatal(err)
	}
	want["UK: Meridian One HD"] = "united-kingdom/meridian-one-uk.png"
	want["US: Meridian One"] = "united-states/meridian-one-us.png"
	want["Ferry TV"] = "FerryTelevision.uk.png"
	want["UK: Tidal Weather"] = "united-kingdom/tidal-weather-uk.png"
	check("with the provider's first", want)

	// A country ticked: names without a country take its logos; and the
	// pack first.
	path := fmt.Sprintf("logo-packs/%d", id)
	call("PATCH", path, map[string]any{"countries": []string{"gb"}}, nil)
	want["Meridian One"] = "united-kingdom/meridian-one-uk.png"
	check("with a country ticked", want)

	// A logo that ten channels share comes last, once it may.
	call("PATCH", "settings", map[string]any{"logo_placeholders": true}, nil)
	want["UK: Quarry 3"] = "united-kingdom/quarry-3-uk.png"
	check("with shared logos last", want)
	call("PATCH", "settings", map[string]any{"logo_source": "pack"}, nil)
	want["Granite News"] = "united-kingdom/granite-news-uk.png"
	want["Copper News"] = "united-kingdom/copper-news-uk.png"
	check("with the pack's first", want)

	// A logo set by hand still wins, and the matches outlast a restart and
	// a read of the source.
	copper := entriesBySource(t, a, "")[sourced{"main", "Copper News"}]
	call("PATCH", fmt.Sprintf("lineup/channels/%d", copper.ID), map[string]any{"logo": p.url + "/logo/by-hand.png"}, nil)
	want["Copper News"] = provider
	check("with one by hand", want)

	// A logo chosen from the pack by hand, for a channel that has none; and
	// the pack's new file, where the picture has another name.
	logo, err := a.packLogo("meridian uk", "united-kingdom/meridian-uk.png")
	if err != nil {
		t.Fatal(err)
	}
	canada := entriesBySource(t, a, "")[sourced{"three", "CA: Meridian One"}]
	call("PATCH", fmt.Sprintf("lineup/channels/%d", canada.ID), map[string]any{"logo": logo}, nil)
	want["CA: Meridian One"] = "united-kingdom/meridian-uk.png"
	check("with one of the pack by hand", want)
	pictures[3] = "marks/meridian-mark.png"
	if err := a.sendPack(fmt.Sprintf("/admin/logos/packs/%d", id), pack(pictures...), map[string]string{"name": "Made up"}); err != nil {
		t.Fatal(err)
	}
	want["CA: Meridian One"] = "marks/meridian-mark.png"
	check("with the pack's new file", want)
	w.srv.stop()
	if w.srv, err = start(t.Context(), w.bin, w.cfg, w.base, w.log); err != nil {
		t.Fatal(err)
	}
	call("POST", fmt.Sprintf("sources/%d/refresh", three.ID), nil, nil)
	check("after a restart", want)

	// Off, the pack gives nothing but what was chosen by hand; gone, not
	// even that.
	call("PATCH", path, map[string]any{"enabled": false}, nil)
	for name, shows := range want {
		if strings.HasSuffix(shows, ".png") && name != "CA: Meridian One" {
			want[name] = ""
		}
	}
	want["Granite News"], want["UK: Quarry 3"] = provider, provider
	delete(want, "UK: Tidal Weather") // its own does not load
	check("with the pack off", want)
	call("DELETE", path, nil, nil)
	want["CA: Meridian One"] = ""
	check("without the pack again", want)
}
