// SPDX-License-Identifier: AGPL-3.0-or-later

package m3u

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/store"
)

// shortGuideOverSmallBuffers gives a channel a guide of some megabytes, less
// than longGuide's, and serves it over connections that buffer much less, so
// that a player that takes nothing holds it up.
func (h *harness) shortGuideOverSmallBuffers() {
	h.t.Helper()
	small := httptest.NewUnstartedServer(h.front.Config.Handler)
	small.Config.ConnContext = func(ctx context.Context, c net.Conn) context.Context {
		_ = c.(*net.TCPConn).SetWriteBuffer(32 << 10)
		return ctx
	}
	small.Start()
	h.t.Cleanup(small.Close)
	h.front = small
	ctx := context.Background()
	sources, err := h.store.Sources(ctx)
	if err != nil || len(sources) == 0 {
		h.t.Fatal(sources, err)
	}
	channels, err := h.store.LineupChannels(ctx, store.DefaultLineupID)
	if err != nil {
		h.t.Fatal(err)
	}
	gw, err := h.store.BeginGuide(ctx, sources[0].ID)
	if err != nil {
		h.t.Fatal(err)
	}
	text := strings.Repeat("A made-up programme. ", 1000)
	for i := range 160 {
		at := h.now.Add(time.Duration(i) * time.Hour)
		if err := gw.Add(ctx, store.GuideProgramme{ChannelID: channels[0].ChannelID, Start: at, Stop: at.Add(time.Hour),
			Title: fmt.Sprintf("Programme %d", i), Description: text}); err != nil {
			h.t.Fatal(err)
		}
	}
	if err := gw.Commit(ctx, h.now, "test"); err != nil {
		h.t.Fatal(err)
	}
}

// open asks for a path as a player that has taken only the start of the
// answer.
func (h *harness) open(path string) *http.Response {
	h.t.Helper()
	client := &http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		ReadBufferSize:    4 << 10,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			c, err := (&net.Dialer{}).DialContext(ctx, network, addr)
			if err == nil {
				_ = c.(*net.TCPConn).SetReadBuffer(32 << 10)
			}
			return c, err
		},
	}, Timeout: time.Minute}
	resp, err := client.Get(h.front.URL + path)
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(func() { resp.Body.Close() })
	if resp.StatusCode != http.StatusOK {
		h.t.Fatal(resp.Status)
	}
	return resp
}

// A player that stops taking its guide loses its request after a while, as
// one that stops taking a stream does, and one that goes on taking it reads
// all of it, however slowly (D172).
func TestAPlayerThatTakesNothingOfItsGuide(t *testing.T) {
	h := newHarness(t)
	h.shortGuideOverSmallBuffers()
	h.out.down.Stall = 500 * time.Millisecond
	path := "/epg/" + h.token + ".xml"

	resp := h.open(path)
	time.Sleep(4 * h.out.down.Stall)
	// What was on its way is still there, and then the answer breaks off.
	rest, err := io.ReadAll(resp.Body)
	if err == nil || strings.Contains(string(rest), "</tv>") {
		t.Errorf("a player that took nothing for a while still had its request: %d bytes, %v", len(rest), err)
	}

	if body := h.slowly(path); !strings.HasSuffix(body, "</tv>\n") {
		t.Errorf("a player that takes its guide slowly read %d bytes", len(body))
	}
}

// slowly returns the answer that a player reads that never stops, and takes
// much longer for all of it than a player may take nothing.
func (h *harness) slowly(path string) string {
	h.t.Helper()
	resp := h.open(path)
	var body strings.Builder
	start := time.Now()
	var err error
	for ; err == nil; time.Sleep(20 * time.Millisecond) {
		_, err = io.CopyN(&body, resp.Body, 48<<10)
	}
	if !errors.Is(err, io.EOF) {
		h.t.Errorf("after %d bytes: %v", body.Len(), err)
	}
	if took := time.Since(start); took < 2*h.out.down.Stall {
		h.t.Errorf("it took only %v to read, which shows nothing", took)
	}
	return body.String()
}

// A playlist is written in one go, and a player that takes it slowly reads
// all of it too (D172).
func TestAPlayerThatTakesALongPlaylistSlowly(t *testing.T) {
	h := newHarness(t)
	h.shortGuideOverSmallBuffers()
	h.out.down.Stall = 500 * time.Millisecond
	line := strings.Repeat("x", 99) + "\n"
	h.front.Config.Handler = h.out.down.Handler(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, strings.Repeat(line, 30000))
	})
	if body := h.slowly("/"); len(body) != 30000*len(line) {
		t.Errorf("read %d bytes of %d", len(body), 30000*len(line))
	}
}

// The third guide of an account waits until one of the first two is done
// (D172).
func TestThirdGuideWaits(t *testing.T) {
	h := newHarness(t)
	h.shortGuideOverSmallBuffers()
	path := "/epg/" + h.token + ".xml"
	first := h.open(path)
	h.open(path)

	third := make(chan error, 1)
	go func() {
		resp, err := http.Get(h.front.URL + path)
		if err == nil {
			_, err = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
		third <- err
	}()
	select {
	case err := <-third:
		t.Fatalf("a third guide did not wait: %v", err)
	case <-time.After(time.Second):
	}
	if _, body := h.get("/playlist/" + h.token + ".m3u"); !strings.HasPrefix(body, "#EXTM3U") {
		t.Errorf("the playlist waited too: %.40q", body)
	}
	first.Body.Close()
	select {
	case err := <-third:
		if err != nil {
			t.Errorf("the guide that waited: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Error("the guide that waited did not go on")
	}
}
