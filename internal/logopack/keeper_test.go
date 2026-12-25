// SPDX-License-Identifier: AGPL-3.0-or-later

package logopack

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"overscan.gureet.ca/internal/secrets"
	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
)

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// setup returns a store with a source of channels, and a keeper of packs.
func setup(t *testing.T, channels ...string) (*store.Store, *Keeper, func(names ...string)) {
	t.Helper()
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
	apply := func(names ...string) {
		t.Helper()
		var chs []store.CatalogChannel
		for _, n := range names {
			chs = append(chs, store.CatalogChannel{IdentityKey: n, Name: n, StreamURL: "http://streams.example/" + n})
		}
		if _, err := st.ApplyCatalog(ctx, src, chs, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	apply(channels...)
	return st, NewKeeper(st, quiet(), t.TempDir()), apply
}

// addPack makes a pack of pictures whose content is their names, and adds
// it.
func addPack(t *testing.T, k *Keeper, name string, files ...string) int64 {
	t.Helper()
	f := writePack(t, k, name+".zip", files...)
	id, err := k.store.AddLogoPack(context.Background(), name, f, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func writePack(t *testing.T, k *Keeper, file string, names ...string) store.LogoPackFile {
	t.Helper()
	var es []entry
	for _, n := range names {
		es = append(es, entry{name: n, body: n})
	}
	if err := os.WriteFile(filepath.Join(k.dir, file), makeZIP(t, es...), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := Open(filepath.Join(k.dir, file))
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	return store.LogoPackFile{File: file, Pictures: len(p.Pictures), Countries: Places(p.Pictures)}
}

// logos gives the content of each channel's logo, which is its name.
func logos(t *testing.T, k *Keeper) map[string]string {
	t.Helper()
	ctx := context.Background()
	cs, err := k.store.LineupChannels(ctx, store.DefaultLineupID)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, c := range cs {
		if c.Logo == "" {
			continue
		}
		b, err := k.Picture(ctx, c.Logo)
		if err != nil {
			t.Errorf("%s's logo %s: %v", c.Name, c.Logo, err)
		}
		out[c.Name] = string(b)
	}
	return out
}

// TestKeeper matches channels with packs as packs and channels change, and
// reads their pictures.
func TestKeeper(t *testing.T) {
	ctx := context.Background()
	st, k, apply := setup(t, "UK: Alpha", "UK: Bravo HD", "Charlie", "UK: Delta")
	told := 0
	k.OnChange(func() { told++ })
	match := func(when string, want map[string]string) {
		t.Helper()
		if err := k.Match(ctx); err != nil {
			t.Fatal(err)
		}
		if got := logos(t, k); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %v, want %v", when, got, want)
		}
	}
	match("without a pack", map[string]string{})
	one := addPack(t, k, "one", "alpha-uk.png", "charlie-uk.png", "charlie-ca.png")
	two := addPack(t, k, "two", "x/alpha-uk.png", "x/bravo-uk.png")
	match("with two packs", map[string]string{"UK: Alpha": "alpha-uk.png", "UK: Bravo HD": "x/bravo-uk.png"})
	if told != 2 {
		t.Errorf("told %d times", told)
	}
	p, err := st.LogoPack(ctx, one)
	if err != nil || p.ByName != 1 || !reflect.DeepEqual(p.Places, []store.PackCountry{{Code: "ca", Pictures: 1, Fits: 1}, {Code: "gb", Pictures: 2, Fits: 1}}) {
		t.Errorf("the first pack %+v, %v", p, err)
	}
	if err := st.TickPackCountries(ctx, one, []string{"ca"}); err != nil {
		t.Fatal(err)
	}
	match("with a country ticked", map[string]string{"UK: Alpha": "alpha-uk.png", "UK: Bravo HD": "x/bravo-uk.png", "Charlie": "charlie-ca.png"})
	if p, _ := st.LogoPack(ctx, one); p.ByNameAlone != 1 || p.Places[1].Fits != 0 {
		t.Errorf("the first pack with a country ticked %+v", p)
	}
	if err := st.MoveLogoPack(ctx, two, 1); err != nil {
		t.Fatal(err)
	}
	match("with the second first", map[string]string{"UK: Alpha": "x/alpha-uk.png", "UK: Bravo HD": "x/bravo-uk.png", "Charlie": "charlie-ca.png"})
	if err := st.SetLogoPackEnabled(ctx, two, false); err != nil {
		t.Fatal(err)
	}
	match("with the second off", map[string]string{"UK: Alpha": "alpha-uk.png", "Charlie": "charlie-ca.png"})

	// A new file: a picture that it has not is gone from then on, and one
	// that changed has another address.
	before := entry1(t, st, "UK: Alpha")
	if err := st.ReplaceLogoPack(ctx, one, writePack(t, k, "one-2.zip", "UK - Alpha.png", "delta-uk.png"), time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := k.Picture(ctx, before); !errors.Is(err, ErrGone) {
		t.Errorf("a picture that its pack has not any more: %v", err)
	}
	match("with a new file", map[string]string{"UK: Alpha": "UK - Alpha.png", "UK: Delta": "delta-uk.png"})
	if after := entry1(t, st, "UK: Alpha"); after == before {
		t.Errorf("another picture has the same address %s", after)
	}

	// Channels that come and go.
	apply("UK: Alpha", "UK: Echo", "Delta (UK)")
	match("with other channels", map[string]string{"UK: Alpha": "UK - Alpha.png", "Delta (UK)": "delta-uk.png"})

	// A pack whose file is gone has nothing, and the rest still count.
	if err := st.SetLogoPackEnabled(ctx, two, true); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(k.dir, "one-2.zip")); err != nil {
		t.Fatal(err)
	}
	k.shut()
	if _, err := k.Picture(ctx, entry1(t, st, "UK: Alpha")); err == nil || errors.Is(err, ErrGone) || errors.Is(err, ErrNotZIP) {
		t.Errorf("a picture of a pack whose file is gone: %v", err)
	}
	match("without a pack's file", map[string]string{"UK: Alpha": "x/alpha-uk.png"})

	if err := st.DeleteLogoPack(ctx, two, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := k.Picture(ctx, address(two, Picture{Path: "alpha-uk.png"})); !errors.Is(err, ErrGone) {
		t.Errorf("a picture of a pack that was removed: %v", err)
	}
	if _, err := k.Picture(ctx, "http://logos.example/a.png"); !errors.Is(err, ErrGone) {
		t.Errorf("a picture of no pack: %v", err)
	}
}

func entry1(t *testing.T, st *store.Store, name string) string {
	t.Helper()
	cs, err := st.LineupChannels(context.Background(), store.DefaultLineupID)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cs {
		if c.Name == name {
			return c.Logo
		}
	}
	t.Fatalf("no channel %s", name)
	return ""
}

// TestKeeperRun matches at the start and after each change, and reads
// pictures of several packs at once.
func TestKeeperRun(t *testing.T) {
	st, k, apply := setup(t, "UK: Alpha")
	one, two := addPack(t, k, "one", "alpha-uk.png"), addPack(t, k, "two", "bravo-uk.png")
	matched := make(chan struct{}, 10)
	k.OnChange(func() { matched <- struct{}{} })
	ctx, stop := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() { k.Run(ctx) })
	wait := func() {
		t.Helper()
		select {
		case <-matched:
		case <-time.After(10 * time.Second):
			t.Fatal("the channels were not matched")
		}
	}
	wait()
	if entry1(t, st, "UK: Alpha") == "" {
		t.Error("no match at the start")
	}
	apply("UK: Alpha", "UK: Bravo")
	k.Changed()
	wait()
	a, b := entry1(t, st, "UK: Alpha"), entry1(t, st, "UK: Bravo")
	if pa, _ := store.ParsePackPicture(a); pa.PackID != one {
		t.Errorf("Alpha's logo %s", a)
	}
	if pb, _ := store.ParsePackPicture(b); pb.PackID != two {
		t.Errorf("Bravo's logo %s", b)
	}
	var reads sync.WaitGroup
	for range 4 {
		for address, want := range map[string]string{a: "alpha-uk.png", b: "bravo-uk.png"} {
			reads.Go(func() {
				if got, err := k.Picture(context.Background(), address); err != nil || string(got) != want {
					t.Errorf("%s: %q, %v", address, got, err)
				}
			})
		}
	}
	reads.Wait()
	stop()
	wg.Wait()
	if k.open != nil {
		t.Error("a pack stays open after the end")
	}
}
