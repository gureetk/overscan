// SPDX-License-Identifier: AGPL-3.0-or-later

package artwork

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Boxes and players share one fetch of a picture: a smaller one is made of
// the larger, once the cache holds it (D182).
func TestSmallerPicturesOfALarger(t *testing.T) {
	n, c := newInternet(t)
	size := func(kind Kind, address string) image.Point {
		t.Helper()
		file, _, err := c.Get(context.Background(), kind, address, "")
		if err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		return image.Pt(cfg.Width, cfg.Height)
	}
	n.picture = encodePNG(t, solid(1000, 1500, color.NRGBA{40, 120, 200, 255}))
	for _, step := range []struct {
		kind    Kind
		want    image.Point
		fetches int
	}{
		{ThumbKind, image.Pt(96, 144), 1}, // before the larger one
		{LargePosterKind, image.Pt(500, 750), 2},
		{PosterKind, image.Pt(240, 360), 2},
	} {
		if got := size(step.kind, "http://pictures.example/poster.png"); got != step.want {
			t.Errorf("%s: %v, want %v", step.kind.Name, got, step.want)
		}
		if got := n.asked("GET pictures.example/poster.png"); got != step.fetches {
			t.Errorf("%s: %d fetches, want %d", step.kind.Name, got, step.fetches)
		}
	}
	n.picture = encodePNG(t, solid(2400, 1350, color.NRGBA{40, 120, 200, 255}))
	for kind, want := range map[Kind]image.Point{LargeBackdropKind: image.Pt(1920, 1080), BackdropKind: image.Pt(960, 540)} {
		if got := size(kind, "http://pictures.example/wide.png"); got != want {
			t.Errorf("%s: %v, want %v", kind.Name, got, want)
		}
	}
}

// fill puts n files of size bytes in the cache, each last asked for a day
// before the next, and returns their names, the oldest first.
func fill(t *testing.T, c *Cache, n, size int, newest time.Time) []string {
	t.Helper()
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var names []string
	for i := range n {
		name := PosterKind.files(Key(fmt.Sprintf("http://pictures.example/%d.png", i)))[0].name
		at := newest.AddDate(0, 0, i-n+1)
		if err := os.WriteFile(filepath.Join(c.dir, name), make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(filepath.Join(c.dir, name), at, at); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	return names
}

func exists(c *Cache, name string) bool {
	_, err := os.Stat(filepath.Join(c.dir, name))
	return err == nil
}

// The cache keeps within its limit: once a picture takes it past, those
// asked for the longest ago go, until it holds nine tenths of it (D182).
func TestLimit(t *testing.T) {
	n, c := newInternet(t)
	now := time.Now()
	c.now = func() time.Time { return now }
	names := fill(t, c, 20, 1000, now.Add(-48*time.Hour))
	other := filepath.Join(c.dir, "not-a-picture")
	if err := os.WriteFile(other, make([]byte, 5000), 0o600); err != nil {
		t.Fatal(err)
	}
	old := now.AddDate(-1, 0, 0)
	if err := os.Chtimes(other, old, old); err != nil {
		t.Fatal(err)
	}
	// The oldest is asked for: it is now among the newest.
	c.Limit(20_000)
	if _, _, err := c.Get(context.Background(), PosterKind, "http://pictures.example/0.png", ""); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(c.dir, names[0])); err != nil || !info.ModTime().Equal(now.Truncate(0)) && now.Sub(info.ModTime()).Abs() > time.Second {
		t.Fatalf("a picture asked for has the time %v, %v", info.ModTime(), err)
	}
	if got := n.asked("GET pictures.example/0.png"); got != 0 {
		t.Errorf("fetched a picture that is kept %d times", got)
	}

	// A new one takes the cache past its limit.
	file, _, err := c.Get(context.Background(), PosterKind, "http://pictures.example/new.png", "")
	if err != nil {
		t.Fatal(err)
	}
	wait := func(what string, done func() bool) {
		t.Helper()
		for range 500 {
			if done() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("not in time: %s", what)
	}
	idle := func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.measured && !c.trimming
	}
	wait("the cache is trimmed", idle)
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal("the new picture went: ", err)
	}
	// 20,000 bytes and the new one's, less what brings it to 18,000: the
	// new one takes less than 1,000.
	if info.Size() >= 1000 {
		t.Fatalf("the new picture takes %d bytes", info.Size())
	}
	for i, name := range names {
		if want := i == 0 || i > 3; exists(c, name) != want {
			t.Errorf("picture %d kept: %v, want %v", i, !want, want)
		}
	}
	if !exists(c, "not-a-picture") {
		t.Error("removed a file that is not the cache's")
	}
	if want := 17_000 + info.Size(); c.held != want {
		t.Errorf("held %d, want %d", c.held, want)
	}

	// Within the limit, nothing goes and nothing is measured again.
	if _, _, err := c.Get(context.Background(), PosterKind, "http://pictures.example/newer.png", ""); err != nil {
		t.Fatal(err)
	}
	wait("the next picture is counted", func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.added == info.Size()
	})
	if !exists(c, names[4]) {
		t.Error("a picture went while the cache was within its limit")
	}

	// Asked for on the same day, many share an hour: as few of them go as it
	// takes.
	d := New(t.TempDir(), quiet(), "test")
	d.Limit(10_000)
	names = fill(t, d, 15, 1000, now)
	for _, name := range names {
		if err := os.Chtimes(filepath.Join(d.dir, name), now, now); err != nil {
			t.Fatal(err)
		}
	}
	if held, files, err := d.trim(); held != 9000 || files != 6 || err != nil {
		t.Errorf("trimmed to %d bytes, %d files gone, %v; want 9000 and 6", held, files, err)
	}
	if held, files, err := d.trim(); held != 9000 || files != 0 || err != nil {
		t.Errorf("trimmed again to %d bytes, %d files gone, %v", held, files, err)
	}
}

// Without a limit, the cache is neither measured nor trimmed.
func TestNoLimit(t *testing.T) {
	_, c := newInternet(t)
	fill(t, c, 3, 1000, time.Now().Add(-48*time.Hour))
	for _, p := range []string{"0", "9"} {
		if _, _, err := c.Get(context.Background(), PosterKind, "http://pictures.example/"+p+".png", ""); err != nil {
			t.Fatal(err)
		}
	}
	c.grew(1 << 40)
	if c.measured || c.trimming || c.added != 0 {
		t.Errorf("measured %v, added %d", c.measured, c.added)
	}
}
