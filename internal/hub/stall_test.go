// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// bulk serves a stream as fast as it is taken, until its request ends.
func bulk(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "video/mp2t")
	chunk := bytes.Repeat([]byte{0x47}, 64<<10)
	rc := http.NewResponseController(w)
	for r.Context().Err() == nil {
		if _, err := w.Write(chunk); err != nil {
			return
		}
		_ = rc.Flush()
	}
}

func shortStall(t *testing.T) {
	t.Helper()
	was := playerStall
	playerStall = 300 * time.Millisecond
	t.Cleanup(func() { playerStall = was })
}

// A player that stops taking its stream, as one does that loses its power or
// its network, loses its request after a while, rather than when the system
// gives up on its connection, and the source's connection and the place at
// its limit are free (D172). One that goes on taking its stream does not.
func TestAPlayerThatTakesNothingLosesItsRequest(t *testing.T) {
	shortStall(t)
	src := httptest.NewServer(http.HandlerFunc(bulk))
	t.Cleanup(src.Close)
	h := newHarnessWith(t, 1, src.URL, []string{"/tv/1"})
	counter := countSources(h)

	// A player that takes what it is sent for a while, longer than a stall.
	resp := get(t, h.link(7, "tv/1"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s", resp.Status)
	}
	buf := make([]byte, 32<<10)
	until := time.Now().Add(3 * playerStall)
	for time.Now().Before(until) {
		if _, err := io.ReadFull(resp.Body, buf); err != nil {
			t.Fatalf("a player that takes its stream lost it: %v", err)
		}
	}
	resp.Body.Close()
	waitFor(t, "the source's connection to close", func() bool { return counter.open.Load() == 0 })

	// A player that reads a little, and then takes nothing.
	conn, err := net.Dial("tcp", strings.TrimPrefix(h.front.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	_ = conn.(*net.TCPConn).SetReadBuffer(4 << 10)
	link := strings.TrimPrefix(h.link(8, "tv/1"), h.front.URL)
	fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: hub.example\r\n\r\n", link)
	if _, err := bufio.NewReader(conn).Peek(1); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the stream to start", func() bool { return counter.open.Load() == 1 })
	// It takes nothing more. Its request ends and gives back the source's
	// connection, within a few stalls, as the hub's writes fail.
	deadline := time.Now().Add(10 * playerStall)
	for counter.open.Load() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("the stream of a player that takes nothing still holds the source's connection after %v", 10*playerStall)
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Its place is free: another device plays at the source's limit of one.
	again := get(t, h.link(9, "tv/1"))
	defer again.Body.Close()
	if again.StatusCode != http.StatusOK {
		t.Errorf("another device after the stall: %s", again.Status)
	}
}
