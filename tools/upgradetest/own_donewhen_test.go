// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/tsinfo"
)

// M12's Done when (the plan, section 14), as far as its first phase goes,
// walked end to end with a folder of fictional clips that ffmpeg makes in
// different forms: a household that makes no channel has no built-in
// source and its lineup as before; a channel of a series and three films
// gets a schedule from the clips' lengths, and joins the lineup and every
// output; nothing runs while nobody watches; two players share one
// transcode, and get one MPEG-TS stream in one form through its joins,
// whose clock never goes back, from the programme that the schedule names
// for the moment they tuned in; a box, a Stalker client and HLS play it in
// the profile's size; it ends after its last screen leaves; and a channel
// that finds the transcodes full does not start, and says so.
//
// The rest is walked elsewhere: the joins themselves, with ffmpeg as a
// player and HLS cut from them, in internal/playout's
// TestProgrammesJoinWithFFmpeg; screens sharing one playout, and its end,
// in internal/hub's TestOwnChannelPlaysThroughJoins; the schedule's
// layout in internal/playout's tests, with its orders and its blocks, and
// a restart that keeps them (TestShuffledPlaysEachOnceARound,
// TestMixedKeepsEachShowsOrder, the TestBlock tests and
// TestManagerLaysOutBlocks); and an upgrade, with a channel of the
// household's own, shuffled and with a block, in this tool's household.
func TestOwnChannelsDoneWhen(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg to make the clips with")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("no ffprobe to read what is sent")
	}
	w := startWalk(t)
	base, a := w.base, w.a
	call := func(method, path string, body, out any) {
		t.Helper()
		w.call(t, method, path, body, out)
	}

	// The household's account plays through its playlist, its Xtream
	// login, a box and a Stalker client.
	call("PATCH", "settings", map[string]any{"outputs": true, "transcode_video": 1}, nil)
	call("PATCH", "accounts/1", map[string]any{"outputs": map[string]bool{"m3u": true, "xtream": true}}, nil)
	call("PUT", "accounts/1/login", map[string]any{"username": guestUser, "password": guestPassword}, nil)
	var token struct {
		Token string `json:"token"`
	}
	call("POST", "accounts/1/token", nil, &token)
	login := "username=" + guestUser + "&password=" + url.QueryEscape(guestPassword)
	b := newBox(base, boxMAC)
	s, err := b.session()
	if err != nil {
		t.Fatal(err)
	}
	code, _ := s["code"].(string)
	call("POST", "pairings/"+code+"/approve", map[string]any{"label": "Den"}, nil)
	if _, err := b.session(); err != nil || b.token == "" {
		t.Fatalf("the box: %v", err)
	}
	client := newStalker(base, clientMAC)
	_ = client.handshake()
	call("POST", "devices/"+url.PathEscape(clientMAC)+"/approve", map[string]any{"label": "Tablet"}, nil)
	if err := client.handshake(); err != nil {
		t.Fatal(err)
	}

	// A household that makes no channel: no built-in source, and no
	// channel of its own.
	sourceNames := func() []string {
		t.Helper()
		var list struct {
			Sources []idName `json:"sources"`
		}
		call("GET", "sources", nil, &list)
		var out []string
		for _, s := range list.Sources {
			out = append(out, s.Name)
		}
		return out
	}
	before := entriesOf(t, a, "")
	var none []map[string]any
	call("GET", "own-channels", nil, &none)
	if got := sourceNames(); len(none) != 0 || slices.Contains(got, "overscan") {
		t.Fatalf("before any channel: %v, sources %v", none, got)
	}

	// A folder of clips in different forms: a series of two episodes and
	// three films.
	media := filepath.Join(t.TempDir(), "media")
	for _, c := range []struct {
		path  string
		video string
		sound []string // ffmpeg's arguments for the sound; none for none
	}{
		{"Coastline (2019)/Season 1/Coastline S01E01.mkv", "testsrc2=size=1280x720:rate=25:duration=3", []string{"-c:a", "aac", "-ac", "2"}},
		{"Coastline (2019)/Season 1/Coastline S01E02.mkv", "testsrc2=size=1280x720:rate=25:duration=3", []string{"-c:a", "aac", "-ac", "2"}},
		{"Quiet Harbour (2020)/Quiet Harbour (2020).mkv", "testsrc2=size=1920x1080:rate=24000/1001:duration=4", []string{"-c:a", "ac3", "-ac", "6"}},
		{"Long Field (2018).mkv", "testsrc2=size=720x576:rate=30000/1001:duration=4", []string{"-c:a", "mp2", "-ac", "1"}},
		{"Old Reel (1950).mkv", "testsrc=size=640x480:rate=25:duration=4", nil},
	} {
		path := filepath.Join(media, c.path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		args := []string{"-hide_banner", "-loglevel", "error", "-nostdin", "-f", "lavfi", "-i", c.video}
		if c.sound != nil {
			args = append(args, "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000")
			args = append(args, c.sound...)
			args = append(args, "-shortest")
		}
		args = append(args, "-c:v", "libx264", "-preset", "veryfast", "-crf", "32", "-g", "25", "-pix_fmt", "yuv420p", path)
		cmd := exec.Command(ffmpeg, args...)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("making %s: %v: %s", c.path, err, stderr.String())
		}
	}
	call("POST", "sources", map[string]any{"name": "films", "type": "folder", "url": media}, nil)
	call("POST", "transcode-profiles", map[string]any{"name": "small", "max_lines": 576, "quality": "low"}, nil)
	titles := map[string]int64{}
	for deadline := time.Now().Add(time.Minute); len(titles) < 4; time.Sleep(500 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the folder's titles after a minute: %v", titles)
		}
		for _, q := range []string{"Coastline", "Quiet Harbour", "Long Field", "Old Reel"} {
			var choices struct {
				Titles []idName `json:"titles"`
			}
			call("GET", "own-channels/choices?q="+url.QueryEscape(q), nil, &choices)
			for _, c := range choices.Titles {
				titles[c.Name] = c.ID
			}
		}
	}

	// The channel: the series, then the three films, at 25 pictures a
	// second with the small profile.
	var made struct {
		ID        int64 `json:"id"`
		ChannelID int64 `json:"channel_id"`
	}
	call("POST", "own-channels", map[string]any{"name": "Evening Films", "number": 801, "profile": "small", "frame_rate": "25"}, &made)
	call("PUT", fmt.Sprintf("own-channels/%d/picks", made.ID), []map[string]any{
		{"kind": "series", "title": titles["Coastline"]},
		{"kind": "film", "title": titles["Quiet Harbour"]},
		{"kind": "film", "title": titles["Long Field"]},
		{"kind": "film", "title": titles["Old Reel"]},
	}, nil)

	// Its schedule follows from the clips' lengths, once the folder's
	// files are measured: laid out again as each is.
	type programme struct {
		Start time.Time `json:"start"`
		Stop  time.Time `json:"stop"`
		Name  string    `json:"name"`
	}
	schedule := func() []programme {
		t.Helper()
		var c struct {
			Programmes []programme `json:"programmes"`
		}
		call("GET", fmt.Sprintf("own-channels/%d", made.ID), nil, &c)
		return c.Programmes
	}
	var progs []programme
	names := map[string]bool{}
	for deadline := time.Now().Add(time.Minute); len(names) < 5; time.Sleep(500 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the channel's schedule after a minute: %+v", progs)
		}
		progs = schedule()
		clear(names)
		for _, p := range progs {
			names[p.Name] = true
		}
	}
	for i, p := range progs {
		if i > 0 && !p.Start.Equal(progs[i-1].Stop) {
			t.Errorf("a gap or an overlap between %+v and %+v", progs[i-1], p)
		}
		if l := p.Stop.Sub(p.Start); l < 2500*time.Millisecond || l > 4500*time.Millisecond {
			t.Errorf("%s lasts %v", p.Name, l)
		}
	}
	for _, want := range []string{"Quiet Harbour", "Long Field", "Old Reel"} {
		if !names[want] {
			t.Errorf("the schedule has no %s: %v", want, names)
		}
	}

	// The channel joins the lineup, with the built-in source, and every
	// output; what was there stays as it was.
	after := entriesOf(t, a, "")
	own, ok := after["Evening Films"]
	if !ok || len(after) != len(before)+1 {
		t.Fatalf("the lineup after the channel: %d channels, own %v", len(after), ok)
	}
	for name, e := range before {
		if after[name].ID != e.ID {
			t.Errorf("%s moved from %d to %d", name, e.ID, after[name].ID)
		}
	}
	if got := sourceNames(); !slices.Equal(got, []string{"films", "main"}) && !slices.Equal(got, []string{"main", "films"}) {
		t.Errorf("the Sources page lists %v, the built-in source among them", got)
	}
	var boxChannels struct {
		Channels []struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
		} `json:"channels"`
	}
	if err := b.call("GET", "channels", nil, &boxChannels); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range boxChannels.Channels {
		found = found || c.ID == own.ID && c.Name == "Evening Films"
	}
	if !found {
		t.Errorf("the box does not list the channel")
	}
	var all struct {
		Data []struct {
			Name string `json:"name"`
		} `json:"data"`
	}
	if err := client.call("itv", "get_all_channels", nil, &all); err != nil {
		t.Fatal(err)
	}
	found = false
	for _, c := range all.Data {
		found = found || c.Name == "Evening Films"
	}
	if !found {
		t.Errorf("the Stalker client does not list the channel")
	}
	var live []struct {
		Name     string `json:"name"`
		StreamID int64  `json:"stream_id"`
	}
	if err := get(base, "/player_api.php?"+login+"&action=get_live_streams", &live); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(live, func(c struct {
		Name     string `json:"name"`
		StreamID int64  `json:"stream_id"`
	}) bool {
		return c.StreamID == own.ID
	}) {
		t.Errorf("the Xtream login does not list the channel")
	}

	// The guide: every output shows the schedule's programmes, a film by
	// its name and an episode by its series' name, with its season and
	// number under it, without gaps (D162).
	checkGuide(t, w, b, client, made.ID, own.ID, token.Token, login)

	// Nothing runs while nobody watches.
	streams := func() (n int, programmes []string) {
		t.Helper()
		var list struct {
			Streams []struct {
				Own       bool   `json:"own"`
				Programme string `json:"programme"`
				Profile   string `json:"profile"`
			} `json:"streams"`
		}
		call("GET", "streams", nil, &list)
		for _, s := range list.Streams {
			if s.Own {
				n++
				programmes = append(programmes, s.Programme)
				if s.Profile != "small" {
					t.Errorf("a screen of the channel says its profile is %q", s.Profile)
				}
			}
		}
		return n, programmes
	}
	logText := func() string {
		b, _ := os.ReadFile(w.log)
		return string(b)
	}
	if n, _ := streams(); n != 0 || strings.Contains(logText(), "a channel of the household's own plays") {
		t.Fatal("the channel runs before anyone watches")
	}

	// Two players, through the Xtream login and the playlist, share one
	// transcode.
	xtream := fmt.Sprintf("%s/live/%s/%s/%d.ts", base, guestUser, url.PathEscape(guestPassword), own.ID)
	var playlist []byte
	if err := get(base, "/playlist/"+token.Token+".m3u", &playlist); err != nil {
		t.Fatal(err)
	}
	var second string
	lines := strings.Split(string(playlist), "\n")
	for i, line := range lines {
		if strings.Contains(line, fmt.Sprintf(`tvg-id="%d"`, own.ID)) && i+1 < len(lines) {
			second = strings.TrimSpace(lines[i+1])
		}
	}
	if second == "" {
		t.Fatal("the playlist has no channel of the household's own")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tunedIn := time.Now()
	first, err := openStream(ctx, xtream)
	if err != nil {
		t.Fatal(err)
	}
	answered := time.Now()
	var stream bytes.Buffer
	read := make(chan error, 1)
	go func() {
		// Twelve seconds of the stream: three joins or more.
		deadline := time.AfterFunc(12*time.Second, func() { first.Close() })
		defer deadline.Stop()
		_, err := io.Copy(&stream, first)
		read <- err
	}()
	time.Sleep(time.Second)
	other, err := openStream(ctx, second)
	if err != nil {
		t.Fatal(err)
	}
	go io.Copy(io.Discard, other)
	time.Sleep(2 * time.Second)
	n, playing := streams()
	if n != 2 {
		t.Errorf("%d screens of the channel, want 2", n)
	}
	now := schedule()
	at := func(t time.Time) string {
		for _, p := range progs {
			if !t.Before(p.Start) && t.Before(p.Stop) {
				return p.Name
			}
		}
		for _, p := range now {
			if !t.Before(p.Start) && t.Before(p.Stop) {
				return p.Name
			}
		}
		return ""
	}
	// What it plays now, as the Overview says, is the schedule's, a few
	// seconds ahead at most.
	right := false
	for d := -time.Second; d <= 4*time.Second; d += 500 * time.Millisecond {
		right = right || len(playing) > 0 && playing[0] == at(time.Now().Add(d))
	}
	if !right {
		t.Errorf("the Overview says the channel plays %q", playing)
	}
	<-read
	other.Close()
	cancel()
	text := logText()
	if c := strings.Count(text, "a channel of the household's own plays, made by one transcode"); c != 1 {
		t.Errorf("the log shows %d transcodes for the two players, want 1", c)
	}
	waitLog(t, w.log, "a channel of the household's own plays, made by one transcode", `channel="Evening Films"`,
		`form="1024x576 at 25"`, "profile=small", "on=software")

	// The first programme is the one that the schedule names for the
	// moment the first player tuned in, at the place it had reached. The
	// playout starts at some moment between the player's request and its
	// answer, and passes over a programme that has less than a second
	// left. So the first programme is one that the schedule names between
	// the request and a second after the answer: measured from the request
	// alone, a programme that ended a second and a few milliseconds later
	// was still expected after the playout had passed over it.
	var plays []string
	for line := range strings.Lines(text) {
		if strings.Contains(line, "a channel of the household's own plays a programme") {
			plays = append(plays, line)
		}
	}
	if len(plays) < 4 {
		t.Fatalf("%d programmes played in twelve seconds, want four or more", len(plays))
	}
	fits := false
	for _, p := range slices.Concat(progs, now) {
		fits = fits || p.Stop.After(tunedIn) && p.Start.Before(answered.Add(time.Second+100*time.Millisecond)) &&
			strings.Contains(plays[0], fmt.Sprintf("title=%q", p.Name))
	}
	if !fits {
		t.Errorf("the first programme played: %s; the schedule names %q for the request and %q for a second after the answer",
			plays[0], at(tunedIn), at(answered.Add(time.Second)))
	}

	// One stream in one form, whose clock never goes back, through every
	// join.
	if stream.Len() < 100<<10 {
		t.Fatalf("the player got %d bytes in twelve seconds", stream.Len())
	}
	info := tsinfo.New(func() time.Duration { return 0 })
	info.Write(stream.Bytes())
	rep := info.Report()
	if !rep.TS || rep.Lost != 0 || rep.SyncLosses != 0 || rep.Discontinuities != 0 {
		t.Errorf("tsinfo: ts %v, lost %d, sync losses %d, discontinuities %d", rep.TS, rep.Lost, rep.SyncLosses, rep.Discontinuities)
	}
	if rep.Clock == nil || len(rep.Clock.Jumps) != 0 {
		t.Errorf("tsinfo's clock: %+v", rep.Clock)
	}
	path := filepath.Join(t.TempDir(), "own.ts")
	if err := os.WriteFile(path, stream.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("ffprobe", "-v", "error", "-show_entries",
		"stream=codec_name,width,height,r_frame_rate,sample_rate,channels:packet=stream_index,dts", "-of", "json", path).Output()
	if err != nil {
		t.Fatal(err)
	}
	var probed struct {
		Streams []struct {
			Codec      string `json:"codec_name"`
			Width      int    `json:"width"`
			Height     int    `json:"height"`
			Rate       string `json:"r_frame_rate"`
			SampleRate string `json:"sample_rate"`
			Channels   int    `json:"channels"`
		} `json:"streams"`
		Packets []struct {
			Stream int    `json:"stream_index"`
			DTS    *int64 `json:"dts"`
		} `json:"packets"`
	}
	if err := json.Unmarshal(out, &probed); err != nil {
		t.Fatal(err)
	}
	if len(probed.Streams) != 2 {
		t.Fatalf("ffprobe found %d streams, want 2", len(probed.Streams))
	}
	v, snd := probed.Streams[0], probed.Streams[1]
	if v.Codec != "h264" || v.Width != 1024 || v.Height != 576 || v.Rate != "25/1" || snd.Codec != "aac" ||
		snd.SampleRate != "48000" || snd.Channels != 2 {
		t.Errorf("the stream's form: %+v", probed.Streams)
	}
	last := map[int]int64{}
	for _, p := range probed.Packets {
		if p.DTS == nil {
			continue
		}
		if prev, ok := last[p.Stream]; ok && *p.DTS <= prev {
			t.Errorf("stream %d's clock goes from %d back to %d", p.Stream, prev, *p.DTS)
			break
		}
		last[p.Stream] = *p.DTS
	}

	// It ends after its last screen leaves, once the screens have waited
	// their half a minute for their players to come back.
	gone := func(why string) {
		t.Helper()
		for deadline := time.Now().Add(75 * time.Second); ; time.Sleep(250 * time.Millisecond) {
			if n, _ := streams(); n == 0 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("the channel still plays 75 seconds after %s", why)
			}
		}
		waitLog(t, w.log, "a shared channel's stream ended", `channel="Evening Films"`, `reason="no screen plays it any more"`)
	}
	gone("its players left")

	// A box, a Stalker client and HLS play it in the profile's size.
	var pl struct {
		URL string `json:"url"`
	}
	if err := b.call("POST", fmt.Sprintf("channels/%d/play", own.ID), nil, &pl); err != nil {
		t.Fatal(err)
	}
	if got := videoOf(t, pl.URL); got != "h264 1024x576" {
		t.Errorf("the box: %s", got)
	}
	var l struct{ Cmd, Error string }
	if err := client.call("itv", "create_link", url.Values{"cmd": {fmt.Sprintf("ffrt http://localhost/ch/%d", own.ID)}}, &l); err != nil || l.Error != "" {
		t.Fatalf("create_link: %v %q", err, l.Error)
	}
	f := strings.Fields(l.Cmd)
	if got := videoOf(t, f[len(f)-1]); got != "h264 1024x576" {
		t.Errorf("the Stalker client: %s", got)
	}
	call("PATCH", "accounts/1", map[string]any{"outputs": map[string]bool{"m3u": true, "xtream": true, "hls": true}}, nil)
	fetch := func(address string) (*http.Response, []byte) {
		t.Helper()
		resp, err := http.Get(address)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp, body
	}
	resp, master := fetch(strings.TrimSuffix(xtream, ".ts") + ".m3u8")
	rendition := strings.Split(strings.TrimSpace(string(master)), "\n")
	if resp.StatusCode != http.StatusOK || len(rendition) != 4 {
		t.Fatalf("the HLS playlist of renditions: %s %q", resp.Status, master)
	}
	if resp, media := fetch(base + rendition[3]); resp.StatusCode != http.StatusOK || !strings.Contains(string(media), "\n0.ts\n") {
		t.Fatalf("the HLS media playlist: %s %q", resp.Status, media)
	}
	resp, seg := fetch(base + strings.TrimSuffix(rendition[3], "hls.m3u8") + "0.ts")
	segPath := filepath.Join(t.TempDir(), "0.ts")
	if err := os.WriteFile(segPath, seg, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err = exec.Command("ffprobe", "-v", "error", "-select_streams", "v:0", "-show_entries",
		"stream=codec_name,width,height", "-of", "csv=p=0", segPath).Output()
	if first, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n"); resp.StatusCode != http.StatusOK || err != nil ||
		first != "h264,1024,576" {
		t.Errorf("the first HLS segment: %s, %q, %v", resp.Status, out, err)
	}
	call("PATCH", "accounts/1", map[string]any{"outputs": map[string]bool{"m3u": true, "xtream": true, "hls": false}}, nil)
	gone("the box, the Stalker client and HLS left")

	// With no transcode free, the channel does not start, and says so.
	call("PATCH", "settings", map[string]any{"transcode_video": 0}, nil)
	if resp, _ := fetch(xtream); resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("with no transcode free: %s", resp.Status)
	}
	waitLog(t, w.log, "a channel of the household's own cannot start", `channel="Evening Films"`)
}

// checkGuide checks that the guide of a channel of the household's own, as
// the XMLTV guide, the Xtream login, the Stalker client and the box give
// it, holds the programmes of its schedule, without gaps.
func checkGuide(t *testing.T, w *walk, b *box, client *stalkerClient, ownID, entryID int64, token, login string) {
	t.Helper()
	// The schedule, by the second each programme starts: what the guide's
	// title and line under it should be.
	type want struct{ title, sub string }
	var c struct {
		Programmes []struct {
			Start time.Time `json:"start"`
			Name  string    `json:"name"`
		} `json:"programmes"`
	}
	w.call(t, "GET", fmt.Sprintf("own-channels/%d", ownID), nil, &c)
	episode := regexp.MustCompile(`^(.*) (S\d+ E\d+)$`)
	schedule := map[int64]want{}
	for _, p := range c.Programmes {
		if m := episode.FindStringSubmatch(p.Name); m != nil {
			schedule[p.Start.Unix()] = want{m[1], m[2]}
		} else {
			schedule[p.Start.Unix()] = want{p.Name, ""}
		}
	}
	matches := func(output string, start int64, title, sub string, withSub bool) bool {
		t.Helper()
		w, ok := schedule[start]
		if !ok {
			return false
		}
		if title != w.title || withSub && sub != w.sub {
			t.Errorf("%s: the programme at %d is %q, %q; the schedule has %q, %q", output, start, title, sub, w.title, w.sub)
		}
		return true
	}

	// XMLTV, once the guide is written.
	id := strconv.FormatInt(entryID, 10)
	programme := regexp.MustCompile(`<programme start="([0-9]{14}) \+0000" stop="([0-9]{14}) \+0000" channel="` + id +
		`"><title[^>]*>([^<]*)</title>(?:<sub-title[^>]*>([^<]*)</sub-title>)?`)
	var found [][]string
	for deadline := time.Now().Add(30 * time.Second); len(found) < 5; time.Sleep(500 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the XMLTV guide has %d programmes of the channel after half a minute", len(found))
		}
		var guide []byte
		if err := get(w.base, "/epg/"+token+".xml", &guide); err != nil {
			t.Fatal(err)
		}
		found = programme.FindAllStringSubmatch(string(guide), -1)
	}
	at := func(s string) int64 {
		v, err := time.Parse("20060102150405", s)
		if err != nil {
			t.Fatal(err)
		}
		return v.Unix()
	}
	matched := 0
	for i, m := range found {
		if matches("XMLTV", at(m[1]), html.UnescapeString(m[3]), html.UnescapeString(m[4]), true) {
			matched++
		}
		if i > 0 && at(m[1]) != at(found[i-1][2]) {
			t.Errorf("XMLTV: a gap or an overlap between %s and %s", found[i-1][2], m[1])
		}
	}
	if matched < 5 {
		t.Errorf("XMLTV: %d of the channel's programmes are the schedule's, want 5 or more", matched)
	}

	// The Xtream login.
	var short struct {
		Listings []struct {
			Title string `json:"title"`
			Start string `json:"start_timestamp"`
		} `json:"epg_listings"`
	}
	if err := get(w.base, "/player_api.php?"+login+"&action=get_short_epg&stream_id="+id+"&limit=4", &short); err != nil {
		t.Fatal(err)
	}
	matched = 0
	for _, l := range short.Listings {
		title, _ := base64.StdEncoding.DecodeString(l.Title)
		start, _ := strconv.ParseInt(l.Start, 10, 64)
		if matches("Xtream", start, string(title), "", false) {
			matched++
		}
	}
	if matched < 3 {
		t.Errorf("Xtream: %d of %d listings are the schedule's", matched, len(short.Listings))
	}

	// The Stalker client.
	var epg []struct {
		Name  string `json:"name"`
		Start string `json:"start_timestamp"`
	}
	if err := client.call("itv", "get_short_epg", url.Values{"ch_id": {id}, "size": {"4"}}, &epg); err != nil {
		t.Fatal(err)
	}
	matched = 0
	for _, p := range epg {
		start, _ := strconv.ParseInt(p.Start, 10, 64)
		if matches("Stalker", start, p.Name, "", false) {
			matched++
		}
	}
	if matched < 3 {
		t.Errorf("Stalker: %d of %d programmes are the schedule's", matched, len(epg))
	}

	// The box.
	var g struct {
		Channels map[string][]boxProgramme `json:"channels"`
	}
	if err := b.call("GET", "guide?ids="+id, nil, &g); err != nil {
		t.Fatal(err)
	}
	matched = 0
	for _, p := range g.Channels[id] {
		if matches("box", p.Start, p.Title, "", false) {
			matched++
		}
	}
	if matched < 5 {
		t.Errorf("the box: %d of %d programmes are the schedule's", matched, len(g.Channels[id]))
	}
}
