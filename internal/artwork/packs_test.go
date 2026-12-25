// SPDX-License-Identifier: AGPL-3.0-or-later

package artwork

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"overscan.gureet.ca/internal/logopack"
	"overscan.gureet.ca/internal/secrets"
	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
)

// TestPackLogos serves channels the logos that a pack has for them, scaled
// as any logo is, checks them in the background, and lets one that is no
// picture, or that its pack lost, give way to the channel's own (D184). A
// pack that cannot be read for now takes no logo away.
func TestPackLogos(t *testing.T) {
	large := encodePNG(t, solid(480, 480, color.NRGBA{40, 40, 200, 255}))
	files := map[string][]byte{"good.png": large, "bad.png": []byte("no picture")}
	own := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write(large) }))
	t.Cleanup(own.Close)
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
	var chs []store.CatalogChannel
	for _, n := range []string{"good.png", "bad.png", "gone.png", "away.png"} {
		chs = append(chs, store.CatalogChannel{IdentityKey: n, Name: n, Logo: own.URL + "/" + n, StreamURL: "http://streams.example/" + n})
	}
	if _, err := st.ApplyCatalog(ctx, src, chs, time.Now()); err != nil {
		t.Fatal(err)
	}
	pack, err := st.AddLogoPack(ctx, "Made up", store.LogoPackFile{File: "a.zip"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLogoSource(ctx, store.LogosFromPack); err != nil {
		t.Fatal(err)
	}
	lineup := func() map[string]store.LineupChannel {
		t.Helper()
		cs, err := st.LineupChannels(ctx, store.DefaultLineupID)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]store.LineupChannel{}
		for _, c := range cs {
			out[c.Name] = c
		}
		return out
	}
	var ms []store.LogoMatch
	for name, c := range lineup() {
		ms = append(ms, store.LogoMatch{ChannelID: c.ChannelID, PackID: pack, How: store.LogoByName, Address: store.PackPicture{PackID: pack, Path: name}.Address()})
	}
	if _, err := st.SetLogoMatches(ctx, ms, nil); err != nil {
		t.Fatal(err)
	}

	get := func(c *Cache, ch store.LineupChannel) *http.Response {
		t.Helper()
		srv := httptest.NewServer(Handler(st, c, quiet()))
		t.Cleanup(srv.Close)
		resp, err := http.Get(srv.URL + LogoPath(ch.EntryID, ch.Logo))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		return resp
	}
	good := lineup()["good.png"]
	if resp := get(New(t.TempDir(), quiet(), "test"), good); resp.StatusCode != http.StatusNotFound {
		t.Errorf("without the packs, their logo answers %d", resp.StatusCode)
	}
	c := New(t.TempDir(), quiet(), "test")
	c.UsePacks(func(address string) ([]byte, error) {
		pic, _ := store.ParsePackPicture(address)
		at := pic.Path
		if at == "away.png" {
			return nil, errors.New("the logo pack cannot be read")
		}
		if b, ok := files[at]; ok {
			return b, nil
		}
		return nil, logopack.ErrGone
	})
	resp := get(c, good)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("the logo: %d %v", resp.StatusCode, resp.Header)
	}
	if img, err := png.Decode(resp.Body); err != nil || img.Bounds().Dx() != LogoHeight || img.Bounds().Dy() != LogoHeight {
		t.Errorf("the logo is not scaled: %v, %v", img, err)
	}
	// The card of a channel of the household's own draws it too.
	if _, _, err := c.Get(ctx, CardKind, good.Logo, ""); err != nil {
		t.Errorf("a pack's logo for a card: %v", err)
	}

	// One that the pack lacks is not there, one that is no picture cannot be
	// had, and one whose pack cannot be read may be had soon (D180).
	for name, want := range map[string]int{"gone.png": http.StatusNotFound, "bad.png": http.StatusForbidden, "away.png": http.StatusServiceUnavailable} {
		if resp := get(c, lineup()[name]); resp.StatusCode != want {
			t.Errorf("%s answers %d, want %d", name, resp.StatusCode, want)
		}
	}

	k := NewChecker(st, c, quiet())
	k.pause = 0
	if n := k.Round(ctx); n != 4 {
		t.Errorf("%d logos checked, want the pack's 4", n)
	}
	after := lineup()
	for name, want := range map[string]string{"good.png": good.Logo, "bad.png": own.URL + "/bad.png", "gone.png": own.URL + "/gone.png",
		"away.png": fmt.Sprintf("pack:%d/00000000/away.png", pack)} {
		if after[name].Logo != want {
			t.Errorf("%s shows %q after the check, want %q", name, after[name].Logo, want)
		}
	}
}
