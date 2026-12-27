// SPDX-License-Identifier: AGPL-3.0-or-later

// Package artwork serves the pictures that devices show, from Overscan's own
// address (D54): channel logos, and the posters, wide pictures and episode
// pictures of films and series. It fetches each image from its source once,
// scales it down to the size that screens draw, keeps it on disk, and
// serves it to every device from there. Devices never learn the source's
// address, and a box draws a small picture faster than it scales a large
// one.
//
// An image's address can name its provider, so no error or log line from
// this package quotes it.
package artwork

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif" // decoders for image.Decode
	"image/jpeg"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"sync"
	"time"

	"overscan.gureet.ca/internal/logopack"
	"overscan.gureet.ca/internal/netguard"
	"overscan.gureet.ca/internal/redirects"
	"overscan.gureet.ca/internal/store"
)

// Limits.
const (
	// LogoWidth and LogoHeight bound a logo, about twice the size that the
	// box's screens draw, so it stays sharp on a 1080p picture.
	LogoWidth  = 240
	LogoHeight = 96

	maxFetchBytes = 4 << 20    // of an image as its source sends it
	maxPassBytes  = 512 << 10  // of a WebP image kept as it is
	maxPixels     = 25_000_000 // of an image to decode
	fetchTimeout  = 20 * time.Second
	retryAfter    = time.Hour       // after an address gives no picture
	retrySoon     = 2 * time.Minute // after a server was busy or could not be reached
	maxFetches    = 8               // at once
)

// Kind is a kind of picture: the most it may measure, and whether it is kept
// as JPEG, for photographs, or as PNG, which keeps transparency.
type Kind struct {
	Name          string // in its path on Overscan, and its file's name
	Width, Height int
	JPEG          bool
	// Drawn says that Overscan draws the picture itself, which it can do
	// only with PNG, JPEG and GIF: a WebP picture is not kept as it came,
	// for it would never be read.
	Drawn bool
}

// The kinds of picture. A logo is about twice the size that the box's
// screens draw, so it stays sharp on a 1080p picture; the others are drawn
// at about their size on a 1280×720 page, which the box scales up. Players
// of the Xtream output draw on the screen's own pixels, and get larger
// posters and wide pictures (D182).
var (
	LogoKind     = Kind{Name: "logo", Width: LogoWidth, Height: LogoHeight}
	PosterKind   = Kind{Name: "poster", Width: 240, Height: 360, JPEG: true}
	ThumbKind    = Kind{Name: "thumb", Width: 96, Height: 144, JPEG: true} // a poster, small, for a list's rows
	BackdropKind = Kind{Name: "backdrop", Width: 960, Height: 540, JPEG: true}
	StillKind    = Kind{Name: "still", Width: 416, Height: 234, JPEG: true}

	LargePosterKind   = Kind{Name: "poster-large", Width: 500, Height: 750, JPEG: true}
	LargeBackdropKind = Kind{Name: "backdrop-large", Width: 1920, Height: 1080, JPEG: true}

	// CardKind is a channel's logo as the card of a channel of the
	// household's own shows it, in the middle of its picture (D158).
	CardKind = Kind{Name: "card", Width: 960, Height: 540, Drawn: true}
)

// larger returns the kinds that hold the same picture as a kind, larger.
func (k Kind) larger() []Kind {
	switch k {
	case ThumbKind:
		return []Kind{PosterKind, LargePosterKind}
	case PosterKind:
		return []Kind{LargePosterKind}
	case BackdropKind:
		return []Kind{LargeBackdropKind}
	}
	return nil
}

// jpegQuality is the quality that photographs are kept at.
const jpegQuality = 82

// matte is what a photograph's transparent parts become: the page's own
// background, near-black.
var matte = color.RGBA{0x16, 0x16, 0x18, 0xff}

// Cache fetches images and keeps them, scaled, in a directory.
type Cache struct {
	dir       string
	log       *slog.Logger
	client    *http.Client
	userAgent string
	now       func() time.Time
	slots     chan struct{}
	// servers is what the fetches found of the pictures' servers, and
	// public tells which addresses are on the internet.
	servers servers
	public  func(netip.Addr) bool
	// work is the memory that the pictures worked on at once share.
	work *budget
	// packs reads a picture of a logo pack; nil if there are none.
	packs func(address string) ([]byte, error)

	limit int64 // the most bytes that the cache holds, 0 for no limit

	mu       sync.Mutex
	inflight map[string]*fetch
	failed   map[string]failure
	// held is what the cache held when it was last measured, and added
	// what was kept since.
	held, added        int64
	measured, trimming bool
}

// failure is a fetch that failed: when, and why.
type failure struct {
	at  time.Time
	err error
}

// over reports whether the picture may be fetched again: an hour after its
// address gave none, and minutes after its server was busy or could not be
// reached.
func (f failure) over(now time.Time) bool {
	if Settled(f.err) {
		return now.Sub(f.at) >= retryAfter
	}
	return now.Sub(f.at) >= retrySoon
}

// fetch is a fetch under way, which callers for the same image wait for.
type fetch struct {
	done chan struct{}
	err  error
}

// New returns a cache that keeps images in dir, fetching them as
// Overscan/version unless a source names another user agent.
func New(dir string, log *slog.Logger, version string) *Cache {
	return &Cache{
		dir:       dir,
		log:       log,
		client:    redirects.Client(&http.Client{Timeout: fetchTimeout}),
		userAgent: "Overscan/" + version,
		now:       time.Now,
		public:    netguard.Public,
		slots:     make(chan struct{}, maxFetches),
		work:      newBudget(maxWorkBytes),
		inflight:  map[string]*fetch{},
		failed:    map[string]failure{},
	}
}

// UsePacks makes the cache read the pictures of logo packs (D184), whose
// addresses name them there, with read. Call it before the cache is used.
func (c *Cache) UsePacks(read func(address string) ([]byte, error)) { c.packs = read }

// Key returns the name that the image at an address is kept under. It
// changes with the address, so a device may cache what it names forever.
func Key(address string) string {
	key := keyOf(address)
	return hex.EncodeToString(key[:])
}

// keyBytes is the length of a key, before it is written in hexadecimal.
const keyBytes = 12

// keyOf returns the key of an address, as bytes.
func keyOf(address string) [keyBytes]byte {
	sum := sha256.Sum256([]byte("overscan artwork\x00" + address))
	return [keyBytes]byte(sum[:keyBytes])
}

// LogoPath returns the path on Overscan that serves a lineup entry's logo,
// "" for a channel without one.
func LogoPath(entryID int64, logo string) string {
	if logo == "" {
		return ""
	}
	return "/artwork/logo/" + strconv.FormatInt(entryID, 10) + "/" + Key(logo)
}

// AdminLogoPath is LogoPath for the admin's pages, which show the logos of
// hidden channels too.
func AdminLogoPath(entryID int64, logo string) string {
	if logo == "" {
		return ""
	}
	return "/admin/logos/channel/" + strconv.FormatInt(entryID, 10) + "/" + Key(logo)
}

// ErrUnusable is the error for an address that gives no image Overscan can
// serve.
var ErrUnusable = errors.New("artwork: not an image that devices can be given")

// StatusError is the error for an image's server that answered with
// something other than the image.
type StatusError struct{ Code int }

func (e *StatusError) Error() string { return fmt.Sprintf("the image's server answered %d", e.Code) }

// Settled reports whether an error says that an image cannot be had from
// its address, rather than that it could not be fetched this time: it is
// no image that devices can be given, its server says that it is not there
// or may not be had, its server is gone, or its source may not reach it.
func Settled(err error) bool {
	var status *StatusError
	switch {
	case errors.Is(err, ErrUnusable), errors.Is(err, ErrNoServer), errors.Is(err, netguard.ErrNotPublic):
		return true
	case errors.As(err, &status):
		return status.Code < 500 && status.Code != http.StatusRequestTimeout &&
			status.Code != http.StatusTooEarly && status.Code != http.StatusTooManyRequests
	}
	return false
}

// answer returns the status that devices are given for a picture that could
// not be had (D180): 404 if its server says that it is not there; 403 if it
// cannot be had for another reason that will hold for a while; and 503 if it
// may be had soon.
func answer(err error) int {
	var status *StatusError
	if errors.As(err, &status) {
		switch status.Code {
		case http.StatusNotFound, http.StatusGone, http.StatusRequestURITooLong:
			return http.StatusNotFound
		}
	}
	if Settled(err) {
		return http.StatusForbidden
	}
	return http.StatusServiceUnavailable
}

// TitlePath returns the path on Overscan that serves a picture of a kind
// for a film, a series or an episode, by its ID, "" for one without it.
func TitlePath(kind Kind, id int64, address string) string {
	if address == "" {
		return ""
	}
	return "/artwork/" + kind.Name + "/" + strconv.FormatInt(id, 10) + "/" + Key(address)
}

// AdminPosterPath is the path of a title's poster for the admin's pages,
// which show the posters of hidden titles too.
func AdminPosterPath(id int64, address string) string {
	if address == "" {
		return ""
	}
	return "/admin/library/posters/" + strconv.FormatInt(id, 10) + "/" + Key(address)
}

// files returns the names of the files that may keep a picture of a kind:
// a scaled image, or a WebP image as its source sent it, and their content
// types. A logo's names hold only its key, as they did before other kinds.
func (k Kind) files(key string) [2]struct{ name, contentType string } {
	stem, scaled, ext := key, "image/png", ".png"
	if k.Name != LogoKind.Name {
		stem = key + "-" + k.Name
	}
	if k.JPEG {
		scaled, ext = "image/jpeg", ".jpg"
	}
	return [2]struct{ name, contentType string }{{stem + ext, scaled}, {stem + ".webp", "image/webp"}}
}

// Logo returns the file that holds the logo at address, and its content
// type, as Get does.
func (c *Cache) Logo(ctx context.Context, address, userAgent string) (string, string, error) {
	return c.Get(ctx, LogoKind, address, userAgent)
}

// Get returns the file that holds the picture of a kind at address, and its
// content type, fetching and scaling it the first time. userAgent is the
// source's, "" for Overscan's own. An address that gave no picture is not
// asked again for an hour, and a server that was busy or could not be
// reached for two minutes.
func (c *Cache) Get(ctx context.Context, kind Kind, address, userAgent string) (string, string, error) {
	return c.GetWith(ctx, kind, address, func() ([]byte, error) { return c.get(address, userAgent, false) })
}

// Load fetches the poster at address, unless it is kept, at the size that
// players get, which the smaller ones are made of. loads reports whether it
// is a picture that devices can be given; settled is false if that could not
// be told now.
func (c *Cache) Load(ctx context.Context, address, userAgent string, publicOnly bool) (loads, settled bool) {
	_, _, err := c.GetWith(ctx, LargePosterKind, address, func() ([]byte, error) { return c.get(address, userAgent, publicOnly) })
	return err == nil, err == nil || Settled(err)
}

// GetWith is Get for a picture that read gives, such as one in a folder of
// films, rather than one that Overscan fetches; address names it, and
// changes when it does. read runs outside ctx, and after it failed not again
// at once, as Get says.
func (c *Cache) GetWith(ctx context.Context, kind Kind, address string, read func() ([]byte, error)) (string, string, error) {
	key := Key(address)
	if file, contentType, ok := c.kept(kind, key); ok {
		c.used(file)
		return file, contentType, nil
	}
	id := kind.Name + "/" + key
	c.mu.Lock()
	if f, ok := c.failed[id]; ok && !f.over(c.now()) {
		c.mu.Unlock()
		return "", "", f.err
	}
	f, ok := c.inflight[id]
	if !ok {
		f = &fetch{done: make(chan struct{})}
		c.inflight[id] = f
		go c.run(f, kind, key, read)
	}
	c.mu.Unlock()
	select {
	case <-f.done:
	case <-ctx.Done():
		return "", "", ctx.Err()
	}
	if f.err != nil {
		return "", "", f.err
	}
	if file, contentType, ok := c.kept(kind, key); ok {
		return file, contentType, nil
	}
	return "", "", errors.New("artwork: the picture that was kept is gone")
}

// kept returns the file kept for a picture, if there is one.
func (c *Cache) kept(kind Kind, key string) (string, string, bool) {
	all := kind.files(key)
	files := all[:]
	if kind.Drawn {
		files = files[:1] // Overscan could not read a WebP picture
	}
	for _, f := range files {
		file := filepath.Join(c.dir, f.name)
		if _, err := os.Stat(file); err == nil {
			return file, f.contentType, true
		}
	}
	return "", "", false
}

// run fetches an image and keeps it, outside any request, so that a device
// that gives up does not leave the next one without it.
func (c *Cache) run(f *fetch, kind Kind, key string, read func() ([]byte, error)) {
	c.slots <- struct{}{}
	kept, err := c.store(kind, key, read)
	<-c.slots
	id := kind.Name + "/" + key
	c.mu.Lock()
	delete(c.inflight, id)
	switch {
	case err == nil:
		delete(c.failed, id)
	case !errors.Is(err, errPaused):
		c.failed[id] = failure{c.now(), err}
	}
	c.mu.Unlock()
	if err != nil {
		c.log.Debug("artwork not kept", "kind", kind.Name, "key", key, "error", err)
	}
	f.err = err
	close(f.done)
	if err == nil {
		c.grew(kept)
	}
}

// store reads an image, from the cache if it holds it larger, scales it to
// its kind and keeps it. It returns how many bytes it kept.
func (c *Cache) store(kind Kind, key string, read func() ([]byte, error)) (int64, error) {
	data := c.keptLarger(kind, key)
	if data == nil {
		var err error
		if data, err = read(); err != nil {
			return 0, err
		}
	}
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return 0, err
	}
	if cfg, format, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
		if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > maxPixels {
			return 0, ErrUnusable
		}
		cost := workCost(data, format, cfg, kind.Width, kind.Height)
		if cost > c.work.size {
			return 0, fmt.Errorf("%w: it would take more than %d MiB to decode", ErrUnusable, c.work.size>>20)
		}
		c.work.take(cost)
		defer c.work.give(cost)
		out, err := scale(data, kind)
		if cost > c.work.size/4 {
			// A large picture is garbage now. Collect it and give it back
			// to the system before the next picture takes its part of the
			// budget, as a password's hash does: otherwise the collector
			// lets the heap grow to hold both.
			debug.FreeOSMemory()
		}
		if err != nil {
			return 0, err
		}
		return int64(len(out)), c.write(kind.files(key)[0].name, out)
	}
	if isWebP(data) {
		if kind.Drawn {
			return 0, fmt.Errorf("%w: it is a WebP picture, which Overscan cannot draw", ErrUnusable)
		}
		if len(data) <= maxPassBytes {
			return int64(len(data)), c.write(kind.files(key)[1].name, data)
		}
	}
	return 0, ErrUnusable
}

// keptLarger returns a picture as the cache holds it at a larger size, nil
// if it does not: boxes and players then share one fetch.
func (c *Cache) keptLarger(kind Kind, key string) []byte {
	for _, k := range kind.larger() {
		if file, _, ok := c.kept(k, key); ok {
			if data, err := os.ReadFile(file); err == nil {
				return data
			}
		}
	}
	return nil
}

// scale decodes an image and scales it to its kind, as PNG or JPEG.
func scale(data []byte, kind Kind) ([]byte, error) {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnusable, err)
	}
	scaled := Fit(img, kind.Width, kind.Height)
	img = nil // for the collector, while the picture is encoded
	var out bytes.Buffer
	if kind.JPEG {
		// JPEG has no transparency: put the picture on the page's own
		// background.
		flat := image.NewRGBA(scaled.Bounds())
		draw.Draw(flat, flat.Bounds(), &image.Uniform{C: matte}, image.Point{}, draw.Src)
		draw.Draw(flat, flat.Bounds(), scaled, image.Point{}, draw.Over)
		err = jpeg.Encode(&out, flat, &jpeg.Options{Quality: jpegQuality})
	} else {
		err = png.Encode(&out, scaled)
	}
	return out.Bytes(), err
}

// get fetches an image, at most maxFetchBytes of it, from a public address
// only if publicOnly (D121), or reads it from its logo pack.
func (c *Cache) get(address, userAgent string, publicOnly bool) ([]byte, error) {
	if store.IsPackPicture(address) {
		if c.packs == nil {
			return nil, &StatusError{http.StatusNotFound}
		}
		data, err := c.packs(address)
		switch {
		case errors.Is(err, logopack.ErrGone):
			err = &StatusError{http.StatusNotFound}
		case errors.Is(err, logopack.ErrNotZIP):
			err = fmt.Errorf("%w: %v", ErrUnusable, err)
		}
		return data, err
	}
	u, err := url.Parse(address)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, ErrUnusable
	}
	req, err := http.NewRequest(http.MethodGet, address, nil)
	if err != nil {
		return nil, ErrUnusable
	}
	if userAgent == "" {
		userAgent = c.userAgent
	}
	req.Header.Set("User-Agent", userAgent)
	if c.servers.paused(u.Host, c.now()) {
		return nil, errPaused
	}
	var addr netip.Addr
	data, err := fetchImage(netguard.Client(c.client, publicOnly), remote(req, &addr))
	return data, c.judge(u, publicOnly, addr, err)
}

// fetchImage sends a request for an image, and returns at most maxFetchBytes
// of it.
func fetchImage(client *http.Client, req *http.Request) ([]byte, error) {
	resp, err := client.Do(req)
	if err != nil {
		return nil, unanswered(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &StatusError{resp.StatusCode}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxFetchBytes+1))
	if err != nil {
		return nil, errors.New("the image was cut short")
	}
	if len(data) > maxFetchBytes {
		return nil, fmt.Errorf("%w: larger than %d MiB", ErrUnusable, maxFetchBytes>>20)
	}
	return data, nil
}

// write keeps data under name, whole or not at all.
func (c *Cache) write(name string, data []byte) error {
	tmp, err := os.CreateTemp(c.dir, tempPrefix+"*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), filepath.Join(c.dir, name)); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return nil
}

// isWebP reports whether data starts like a WebP file.
func isWebP(data []byte) bool {
	return len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP"
}

// fitSize is the size that Fit scales a picture of sw×sh to, to fit
// within w×h.
func fitSize(sw, sh, w, h int) (int, int) {
	dw, dh := sw, sh
	if dw > w {
		dw, dh = w, max(1, sh*w/sw)
	}
	if dh > h {
		dw, dh = max(1, sw*h/sh), h
	}
	return dw, dh
}

// Fit scales img down to fit within w×h, keeping its shape, by averaging
// the pixels that each new pixel covers. It never scales up. It reads img
// a strip of rows at a time, those that make one row of what it returns,
// so it takes little memory beside img, however large img is.
func Fit(img image.Image, w, h int) *image.RGBA {
	b := img.Bounds()
	sw, sh := b.Dx(), b.Dy()
	dw, dh := fitSize(sw, sh, w, h)
	// Premultiplied pixels average without dark fringes around
	// transparent parts.
	if dw == sw && dh == sh {
		src := image.NewRGBA(image.Rect(0, 0, sw, sh))
		draw.Draw(src, src.Bounds(), img, b.Min, draw.Src)
		return src
	}
	src := image.NewRGBA(image.Rect(0, 0, sw, sh/dh+1))
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := range dh {
		y0, y1 := y*sh/dh, max(y*sh/dh+1, (y+1)*sh/dh)
		draw.Draw(src, image.Rect(0, 0, sw, y1-y0), img, image.Pt(b.Min.X, b.Min.Y+y0), draw.Src)
		for x := range dw {
			x0, x1 := x*sw/dw, max(x*sw/dw+1, (x+1)*sw/dw)
			var r, g, bl, a, n int
			for sy := y0; sy < y1; sy++ {
				row := src.Pix[(sy-y0)*src.Stride:]
				for sx := x0; sx < x1; sx++ {
					p := row[sx*4 : sx*4+4]
					r, g, bl, a = r+int(p[0]), g+int(p[1]), bl+int(p[2]), a+int(p[3])
					n++
				}
			}
			o := dst.Pix[y*dst.Stride+x*4:]
			o[0], o[1], o[2], o[3] = uint8(r/n), uint8(g/n), uint8(bl/n), uint8(a/n)
		}
	}
	return dst
}
