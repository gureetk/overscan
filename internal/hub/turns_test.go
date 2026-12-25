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

// A request that waits for its session's turn counts already, so that the
// session keeps its place from the request before to the next, as when a
// player seeks: another device finds no room at any moment between them.
func TestSeekKeepsItsPlace(t *testing.T) {
	h := newItemHarness(t, 1)
	c := h.hub.itemClaims(7, h.film)
	s, err := h.hub.openItem(context.Background(), c, h.hub.sign(c), h.film)
	if err != nil {
		t.Fatal(err)
	}
	ctx1, done1, err := h.hub.beginTurn(context.Background(), s, nil)
	if err != nil {
		t.Fatal(err)
	}
	second := make(chan error, 1)
	go func() {
		_, done, err := h.hub.beginTurn(context.Background(), s, nil)
		if err == nil {
			defer done()
		}
		second <- err
		<-ctx1.Done()
	}()
	// The second request asks the first to end, and waits for it.
	<-ctx1.Done()
	h.hub.mu.Lock()
	counted := s.streams
	h.hub.mu.Unlock()
	if counted != 2 {
		t.Errorf("%d requests counted while the second waits for the first to end, want 2", counted)
	}
	select {
	case err := <-second:
		t.Fatalf("the second request did not wait for the first: %v", err)
	default:
	}
	done1()
	if err := <-second; err != nil {
		t.Errorf("the second request: %v", err)
	}
	h.waitIdle()
}

// stopsWrites is an answer that notes when its writes are to end.
type stopsWrites struct {
	http.ResponseWriter
	stopped atomic.Bool
}

func (w *stopsWrites) SetWriteDeadline(time.Time) error {
	w.stopped.Store(true)
	return nil
}

// A request whose turn is ended returns only once nothing more can be
// written to its answer. One that returned before that, with nothing
// written yet, would be answered 200 with nothing in it.
func TestEndedTurnAnswersNothing(t *testing.T) {
	w := &stopsWrites{}
	ctx, cancel := context.WithCancel(context.Background())
	early := make(chan bool, 1)
	var turn *fileTurn
	turn = newTurn(func() {
		cancel()
		// The request sees at once that its turn is over, while end has
		// yet to go on.
		select {
		case <-turn.done:
		case <-time.After(50 * time.Millisecond):
		}
	}, w)
	go func() {
		<-ctx.Done()
		turn.finish()
		early <- !w.stopped.Load()
	}()
	turn.end()
	if <-early {
		t.Error("the request was over before its answer's writes had ended")
	}
}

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

// Taking an input away ends the request that ffmpeg left running, and waits
// until it is over, so that the next run does not read the source beside
// it (D64); an input that is away answers nothing.
func TestClosingAnInputWaitsForItsRequest(t *testing.T) {
	h := newItemHarness(t, 1)
	s := itemSession("token", h.film)
	s.ctx, s.cancel = context.WithCancel(context.Background())
	defer s.cancel()
	address, closeIn, err := h.hub.openInput(s.ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	secret := address[strings.LastIndex(address, "/")+1:]
	h.hub.inputs.mu.Lock()
	in := h.hub.inputs.open[secret]
	h.hub.inputs.mu.Unlock()

	var ended atomic.Bool
	turn := newTurn(func() { ended.Store(true) }, nil)
	in.mu.Lock()
	in.cur = turn
	in.mu.Unlock()

	closed := make(chan struct{})
	go func() { closeIn(); close(closed) }()
	waitFor(t, "the request to be ended", ended.Load)
	select {
	case <-closed:
		t.Fatal("the input was taken away while its request still ran")
	case <-time.After(200 * time.Millisecond):
	}
	turn.finish()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("the input was not taken away once its request was over")
	}
	resp, err := http.Get(address)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("a request of an input that is away: %d", resp.StatusCode)
	}
	// And one that was let in just before cannot start a request after it.
	in.mu.Lock()
	closedFlag := in.closed
	in.mu.Unlock()
	if !closedFlag {
		t.Error("the input is not marked as away")
	}
}
