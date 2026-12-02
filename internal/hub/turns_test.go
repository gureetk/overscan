// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A session makes one request to its source at a time (D64): a turn waits
// for the one before it to end. When three come quickly, the second gives
// up as the third comes, but the third still waits for the first, which
// may take a while to end, as a conversion's ffmpeg does.
func TestTurnsComeOneAtATime(t *testing.T) {
	h := newHarness(t, 1)
	s := &session{nonce: 1, sourceID: 1}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	defer s.cancel()

	ctx1, release1, ok := h.hub.takeTurn(context.Background(), s, nil)
	if !ok {
		t.Fatal("the first turn")
	}
	var first atomic.Bool
	first.Store(true)
	go func() {
		<-ctx1.Done()
		time.Sleep(200 * time.Millisecond) // it winds down
		first.Store(false)
		release1()
	}()
	h.hub.mu.Lock()
	turn1 := s.turn
	h.hub.mu.Unlock()

	second := make(chan bool, 1)
	go func() {
		_, release, ok := h.hub.takeTurn(context.Background(), s, nil)
		if ok {
			release()
		}
		second <- ok
	}()
	waitFor(t, "the second turn to wait", func() bool {
		h.hub.mu.Lock()
		defer h.hub.mu.Unlock()
		return s.turn != turn1
	})

	_, release3, ok := h.hub.takeTurn(context.Background(), s, nil)
	if !ok {
		t.Fatal("the third turn")
	}
	if first.Load() {
		t.Error("the third turn started while the first still ran")
	}
	release3()
	if <-second {
		t.Error("the second turn did not give up")
	}
}

// The same holds for ffmpeg's requests of a file through the loopback
// input: of three that come quickly, the third reaches the source only
// once the first is done.
func TestInputRequestsComeOneAtATime(t *testing.T) {
	h := newItemHarness(t, 1)
	s := itemSession("token", h.film)
	s.ctx, s.cancel = context.WithCancel(context.Background())
	defer s.cancel()
	address, closeIn, err := h.hub.openInput(s.ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	defer closeIn()
	secret := address[strings.LastIndex(address, "/")+1:]
	h.hub.inputs.mu.Lock()
	in := h.hub.inputs.open[secret]
	h.hub.inputs.mu.Unlock()

	// A first request that is still winding down, as the hub sees it.
	_, cancel1 := context.WithCancel(context.Background())
	turn1 := newTurn(cancel1, nil)
	in.mu.Lock()
	in.cur = turn1
	in.mu.Unlock()

	ctx2, stop2 := context.WithCancel(context.Background())
	defer stop2()
	go func() {
		req, _ := http.NewRequestWithContext(ctx2, http.MethodGet, address, nil)
		if resp, err := http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
		}
	}()
	waitFor(t, "the second request to wait", func() bool {
		in.mu.Lock()
		defer in.mu.Unlock()
		return in.cur != turn1 && in.cur != nil
	})
	third := make(chan int, 1)
	go func() {
		resp, err := http.Get(address)
		if err != nil {
			third <- 0
			return
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		third <- resp.StatusCode
	}()

	time.Sleep(300 * time.Millisecond)
	h.files.mu.Lock()
	asked := len(h.files.ranges)
	h.files.mu.Unlock()
	if asked != 0 {
		t.Errorf("the source was asked %d times while the first request was still winding down", asked)
	}
	turn1.finish()
	if code := <-third; code != http.StatusOK {
		t.Errorf("the third request: %d", code)
	}
}
