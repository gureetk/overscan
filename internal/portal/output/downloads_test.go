// SPDX-License-Identifier: AGPL-3.0-or-later

package output

import (
	"context"
	"errors"
	"testing"
	"time"
)

// take takes a place for one of an account's guides, or reports that there
// was none for a while.
func take(t *testing.T, d *Downloads, account int64) (done func(), ok bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	done, err := d.Guide(ctx, account)
	if err != nil && !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	return done, err == nil
}

// An account's players read two guides at a time, and a third waits for its
// turn. Another account's do not wait for them (D172).
func TestGuidesAtOnce(t *testing.T) {
	d := NewDownloads()
	first, ok := take(t, d, 1)
	if !ok {
		t.Fatal("the first guide waited")
	}
	second, ok := take(t, d, 1)
	if !ok {
		t.Fatal("the second guide waited")
	}
	if _, ok := take(t, d, 1); ok {
		t.Fatal("a third guide did not wait")
	}
	other, ok := take(t, d, 2)
	if !ok {
		t.Fatal("another account's guide waited")
	}

	// One that waits goes on as soon as one of the others is done.
	third := make(chan func())
	go func() {
		done, err := d.Guide(context.Background(), 1)
		if err != nil {
			t.Error(err)
		}
		third <- done
	}()
	select {
	case <-third:
		t.Fatal("a third guide did not wait")
	case <-time.After(50 * time.Millisecond):
	}
	first()
	select {
	case done := <-third:
		done()
	case <-time.After(10 * time.Second):
		t.Fatal("a guide that waited did not go on")
	}
	second()
	other()
	if len(d.guides) != 0 {
		t.Errorf("%d accounts are kept once nobody reads a guide", len(d.guides))
	}
}
