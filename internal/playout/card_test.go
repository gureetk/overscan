// SPDX-License-Identifier: AGPL-3.0-or-later

package playout

import (
	"context"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"overscan.gureet.ca/internal/artwork"
)

// A card that is drawn while its channel's logo does not load is not kept
// in the logo's place: the card has the logo once that loads.
func TestCardGetsItsLogoLater(t *testing.T) {
	logo := image.NewRGBA(image.Rect(0, 0, 40, 40))
	red := color.RGBA{0xff, 0, 0, 0xff}
	draw.Draw(logo, logo.Bounds(), image.NewUniform(red), image.Point{}, draw.Src)
	var up atomic.Bool
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		if !up.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_ = png.Encode(w, logo)
	}))
	t.Cleanup(srv.Close)

	ctx := context.Background()
	now := time.Now()
	st, id, m := measuredChannel(t, &now, 60)
	c, err := st.OwnChannel(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	c.Logo = srv.URL + "/logo.png"
	if err := st.ChangeOwnChannel(ctx, c, now); err != nil {
		t.Fatal(err)
	}
	m.dir = t.TempDir()
	pictures := t.TempDir()
	restart := func() {
		m.art = artwork.New(pictures, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
	}
	restart()
	f := Form{Width: 320, Height: 180, Rate: Rate25}
	// middle returns the colour in the middle of the channel's card.
	middle := func() color.RGBA {
		t.Helper()
		path, err := m.Card(ctx, id, f)
		if err != nil {
			t.Fatal(err)
		}
		file, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		pic, err := png.Decode(file)
		if err != nil {
			t.Fatal(err)
		}
		return color.RGBAModel.Convert(pic.At(f.Width/2, f.Height/2)).(color.RGBA)
	}
	if got := middle(); got != ground {
		t.Errorf("without its logo: the middle is %v", got)
	}
	if got, n := middle(), asked.Load(); got != ground || n != 1 {
		t.Errorf("again: the middle is %v, and the logo was asked for %d times", got, n)
	}

	up.Store(true)
	restart()
	if got := middle(); got != red {
		t.Errorf("with its logo: the middle is %v", got)
	}
	cards, err := os.ReadDir(m.dir)
	if err != nil || len(cards) != 1 {
		t.Errorf("%d cards are kept, %v", len(cards), err)
	}
	if middle(); asked.Load() != 2 {
		t.Errorf("the logo was asked for %d times", asked.Load())
	}
}
