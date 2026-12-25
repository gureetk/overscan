// SPDX-License-Identifier: AGPL-3.0-or-later

package artwork

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"overscan.gureet.ca/internal/memtest"
	"overscan.gureet.ca/internal/secrets"
	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
)

// keep writes a file into the cache's directory, last changed at.
func keep(t *testing.T, dir, name string, at time.Time) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, name)
	if err := os.WriteFile(file, []byte("picture"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(file, at, at); err != nil {
		t.Fatal(err)
	}
}

// files lists the cache's directory.
func files(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	slices.Sort(out)
	return out
}

// TestTidy checks which files a tidy of the cache lets go.
func TestTidy(t *testing.T) {
	dir := t.TempDir()
	c := New(dir, quiet(), "test")
	now := time.Now()
	c.now = func() time.Time { return now }
	old, recent := now.Add(-tidyAfter-time.Minute), now.Add(-tidyAfter+time.Minute)

	named, gone, fresh := Key("http://img.example/named.png"), Key("http://img.example/gone.png"), Key("http://img.example/fresh.png")
	for _, name := range []string{
		named + ".png", named + "-poster.jpg", named + "-thumb.jpg", named + ".webp", // named, in any kind
		gone + ".png", gone + "-backdrop.jpg", gone + "-card.png", gone + "-still.webp", // named by nothing
		tempPrefix + "123",                                                      // left by a write
		"notes.txt", "0123456789abcdef0123456z.png", "0123456789abcdef01234567", // not the cache's
	} {
		keep(t, dir, name, old)
	}
	keep(t, dir, fresh+"-poster.jpg", recent)
	keep(t, dir, tempPrefix+"456", recent)
	if err := os.Mkdir(filepath.Join(dir, "0123456789abcdef01234567.png"), 0o700); err != nil {
		t.Fatal(err)
	}

	asked := 0
	n, err := c.Tidy(context.Background(), func(_ context.Context, yield func(string)) error {
		asked++
		yield("http://img.example/named.png")
		yield("http://img.example/named.png")
		yield("http://img.example/elsewhere.png")
		return nil
	})
	if err != nil || n != 5 || asked != 1 {
		t.Errorf("removed %d, asked %d times, %v", n, asked, err)
	}
	want := []string{tempPrefix + "456", "0123456789abcdef01234567", "0123456789abcdef01234567.png", "0123456789abcdef0123456z.png",
		fresh + "-poster.jpg", named + "-poster.jpg", named + "-thumb.jpg", named + ".png", named + ".webp", "notes.txt"}
	slices.Sort(want)
	if got := files(t, dir); !slices.Equal(got, want) {
		t.Errorf("kept %q\nwant %q", got, want)
	}

	// Where no picture is old, what is named is not asked for.
	young := New(t.TempDir(), quiet(), "test")
	keep(t, young.dir, gone+".png", recent)
	keep(t, young.dir, "notes.txt", old)
	n, err = young.Tidy(context.Background(), func(context.Context, func(string)) error {
		t.Error("asked what is named")
		return nil
	})
	if n != 0 || err != nil {
		t.Errorf("nothing old: removed %d, %v", n, err)
	}

	// Where what is named cannot be had, no picture goes.
	keep(t, dir, gone+".png", old)
	broken := errors.New("broken")
	if n, err := c.Tidy(context.Background(), func(context.Context, func(string)) error { return broken }); n != 0 || !errors.Is(err, broken) {
		t.Errorf("without what is named: removed %d, %v", n, err)
	}
	if _, err := os.Stat(filepath.Join(dir, gone+".png")); err != nil {
		t.Error(err)
	}

	// A cache that has kept nothing yet has nothing to tidy.
	empty := New(filepath.Join(t.TempDir(), "artwork"), quiet(), "test")
	if n, err := empty.Tidy(context.Background(), nil); n != 0 || err != nil {
		t.Errorf("no directory: removed %d, %v", n, err)
	}
}

// TestCheckerTidies checks that the checker tidies the cache as it starts
// and once a day: a channel's logo stays, and the logo that a channel had
// before goes.
func TestCheckerTidies(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), store.FileName), quiet())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	st.UseKey(secrets.NewRandomBox())
	src, err := st.AddSource(ctx, source.Settings{Name: "main", URL: "http://provider.example/main.m3u"})
	if err != nil {
		t.Fatal(err)
	}
	channel := func(logo string) {
		t.Helper()
		if _, err := st.ApplyCatalog(ctx, src, []store.CatalogChannel{{IdentityKey: "a", Name: "Alpha", Logo: logo,
			StreamURL: "http://streams.example/a"}}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	channel("http://logos.example/first.png")

	dir := t.TempDir()
	cache := New(dir, quiet(), "test")
	start := time.Now()
	var later atomic.Int64 // how far the clock has moved on
	clock := func() time.Time { return start.Add(time.Duration(later.Load())) }
	cache.now = clock
	first, second := Key("http://logos.example/first.png")+".png", Key("http://logos.example/second.png")+".png"
	keep(t, dir, first, start.Add(-2*tidyAfter))
	keep(t, dir, second, start.Add(-2*tidyAfter))

	k := NewChecker(st, cache, quiet())
	k.now = clock
	k.pause = 0
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		k.Run(ctx)
		close(done)
	}()
	waitFor := func(what string, ok func([]string) bool) {
		t.Helper()
		for start := time.Now(); !ok(files(t, dir)); {
			if time.Since(start) > 10*time.Second {
				t.Fatalf("%s: %q", what, files(t, dir))
			}
			k.Poke()
			time.Sleep(10 * time.Millisecond)
		}
	}
	waitFor("as it starts", func(f []string) bool { return slices.Equal(f, []string{first}) })

	// The channel's logo changes: the first goes, but not before a day.
	channel("http://logos.example/second.png")
	keep(t, dir, second, start.Add(-2*tidyAfter))
	k.Poke()
	time.Sleep(50 * time.Millisecond)
	if got := files(t, dir); len(got) != 2 {
		t.Errorf("tidied again within a day: %q", got)
	}
	later.Store(int64(TidyEvery))
	waitFor("a day later", func(f []string) bool { return slices.Equal(f, []string{second}) })
	cancel()
	<-done
}

// TestTidyOfALargeCache checks that tidying a cache of many pictures takes
// little memory: the tidy kept the name of every old file at once.
func TestTidyOfALargeCache(t *testing.T) {
	const n = 50_000
	dir := t.TempDir()
	c := New(dir, quiet(), "test")
	now := time.Now()
	c.now = func() time.Time { return now.Add(tidyAfter + time.Hour) }
	address := func(i int) string { return fmt.Sprintf("http://img.example/%d.png", i) }
	for i := range n {
		if err := os.WriteFile(filepath.Join(dir, Key(address(i))+".png"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var removed int
	var err error
	peak := memtest.Peak(func() {
		removed, err = c.Tidy(context.Background(), func(_ context.Context, yield func(string)) error {
			for i := range n {
				if i%1000 != 0 {
					yield(address(i))
				}
			}
			return nil
		})
	})
	if err != nil || removed != n/1000 || len(files(t, dir)) != n-n/1000 {
		t.Errorf("removed %d: %v", removed, err)
	}
	if peak > 8 {
		t.Errorf("a cache of %d pictures took %.0f MiB to tidy", n, peak)
	}
}

// Tidying forgets the failures that no longer hold a fetch back, also with
// no picture kept, and keeps those that do.
func TestTidyForgetsOldFailures(t *testing.T) {
	p := newProvider(t)
	c := New(filepath.Join(t.TempDir(), "none"), quiet(), "test")
	now := time.Now()
	c.now = func() time.Time { return now }
	none := func(context.Context, func(string)) error { return nil }
	c.Logo(context.Background(), p.URL+"/missing.png?first", "")
	now = now.Add(retryAfter - time.Minute)
	c.Logo(context.Background(), p.URL+"/missing.png?second", "")
	for _, want := range []int{2, 1} {
		if _, err := c.Tidy(context.Background(), none); err != nil {
			t.Fatal(err)
		}
		if len(c.failed) != want {
			t.Errorf("%d failures are remembered, want %d", len(c.failed), want)
		}
		now = now.Add(time.Minute)
	}
}
