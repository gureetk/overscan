// SPDX-License-Identifier: AGPL-3.0-or-later

package m3u

import (
	"context"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/store"
)

// longGuide gives two of the harness's channels a guide of about 24 MB,
// more than the connection to a player that reads none of it holds.
func (h *harness) longGuide() {
	h.t.Helper()
	ctx := context.Background()
	srcs, err := h.store.Sources(ctx)
	if err != nil {
		h.t.Fatal(err)
	}
	lineup, err := h.store.LineupChannels(ctx, store.DefaultLineupID)
	if err != nil {
		h.t.Fatal(err)
	}
	gw, err := h.store.BeginGuide(ctx, srcs[0].ID)
	if err != nil {
		h.t.Fatal(err)
	}
	text := strings.Repeat("Nothing much happens. ", 550)
	for _, c := range lineup[:2] {
		for i := range 1000 {
			at := h.now.Add(time.Duration(i) * 10 * time.Minute)
			if err := gw.Add(ctx, store.GuideProgramme{ChannelID: c.ChannelID, Start: at, Stop: at.Add(10 * time.Minute),
				Title: fmt.Sprintf("Part %d", i), Description: text}); err != nil {
				h.t.Fatal(err)
			}
		}
	}
	if err := gw.Commit(ctx, h.now, "test"); err != nil {
		h.t.Fatal(err)
	}
}

// stall asks for the guide on a connection of its own, reads the answer's
// first line and no more of it, as a player does that is put away, and
// returns the connection.
func (h *harness) stall() net.Conn {
	h.t.Helper()
	host := strings.TrimPrefix(h.front.URL, "http://")
	c, err := net.Dial("tcp", host)
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(func() { _ = c.Close() })
	_ = c.(*net.TCPConn).SetReadBuffer(4096)
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	fmt.Fprintf(c, "GET /epg/%s.xml HTTP/1.1\r\nHost: %s\r\n\r\n", h.token, host)
	line := make([]byte, len("HTTP/1.1 200 OK"))
	if _, err := c.Read(line); err != nil || string(line) != "HTTP/1.1 200 OK" {
		h.t.Fatalf("the guide's answer begins %q, %v", line, err)
	}
	return c
}

// TestStalledPlayersLeaveTheDatabaseFree checks that players that stop
// reading their guide part way hold none of the database's connections,
// which the whole server shares.
func TestStalledPlayersLeaveTheDatabaseFree(t *testing.T) {
	h := newHarness(t)
	h.longGuide()
	h.out.down.AtOnce = 6 // as of three accounts
	for range 6 {
		h.stall()
	}
	// Time for each guide to fill what its connection holds.
	time.Sleep(time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := h.store.Sources(ctx); err != nil {
		t.Fatalf("a query beside six players that stopped reading their guide: %v", err)
	}
}
