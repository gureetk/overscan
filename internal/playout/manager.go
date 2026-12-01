// SPDX-License-Identifier: AGPL-3.0-or-later

package playout

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/jpeg" // logos kept as JPEG
	"image/png"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"overscan.gureet.ca/internal/artwork"
	"overscan.gureet.ca/internal/store"
)

const (
	// Horizon is how far ahead each channel's schedule is laid out.
	Horizon = 6 * time.Hour
	// every is how often the schedules are looked at, unless poked.
	every = 5 * time.Minute
	// episodesEvery is how often the episodes of a series that a channel
	// plays are read again from its source.
	episodesEvery = time.Hour
	// measureRound is how many files of a channel are measured in a round,
	// and measureAtOnce how many at once in all.
	measureRound  = 20
	measureAtOnce = 2
	// measureAgain is how long after a measure failed the file is tried
	// again.
	measureAgain = time.Hour
	// keepDone is how long programmes that ended are kept.
	keepDone = 24 * time.Hour
	// cardWait is how long drawing a card waits for its logo.
	cardWait = 10 * time.Second
	// listsWait is how long a round waits for the library sources' lists
	// that are read before it lays schedules out.
	listsWait = time.Minute
)

// ground is the card's plain ground: the colour of the box's pages.
var ground = color.RGBA{0x10, 0x14, 0x18, 0xff}

// Measurer measures a film's or an episode's file with ffprobe, read as a
// film is read, within its source's limit, and keeps what it holds.
type Measurer interface {
	Measure(ctx context.Context, item store.PlayableItem) error
}

// Manager keeps the schedules of the channels of the household's own laid
// out, as far as Horizon, measures the lengths of their files a few at a
// time, and draws their cards. Nothing of it plays: the hub plays a
// channel while someone watches it, from what Manager says is on.
type Manager struct {
	st   *store.Store
	log  *slog.Logger
	art  *artwork.Cache
	dir  string // where cards are kept
	now  func() time.Time
	poke chan struct{}

	open     func(ctx context.Context, id int64) error
	lists    func(ctx context.Context, wait time.Duration) error
	measure  Measurer
	onSource func(id int64, name string)
	slots    chan struct{}

	mu     sync.Mutex // one layout at a time
	failMu sync.Mutex
	failed map[[2]int64]time.Time // files whose measure failed, until when
	read   map[int64]time.Time    // series whose episodes were read, when
	// playable is, by channel, what it could play when its schedule was
	// last laid out: the films and episodes whose lengths were known.
	playable map[int64]string
}

// New returns a manager of the channels in st, which keeps their cards in
// dir and fetches their logos with art.
func New(st *store.Store, log *slog.Logger, art *artwork.Cache, dir string) *Manager {
	return &Manager{st: st, log: log, art: art, dir: dir, now: time.Now, poke: make(chan struct{}, 1),
		slots: make(chan struct{}, measureAtOnce), failed: map[[2]int64]time.Time{}, read: map[int64]time.Time{},
		playable: map[int64]string{}}
}

// UseOpener makes the manager read a series' episodes with open, as when a
// device opens it.
func (m *Manager) UseOpener(open func(ctx context.Context, id int64) error) { m.open = open }

// UseLists makes the manager read the library sources' lists of films and
// of series with lists, where they are due, before it lays schedules out,
// and when the admin picks what a channel plays: lists starts the reads
// that are due, and waits for them for up to wait.
func (m *Manager) UseLists(lists func(ctx context.Context, wait time.Duration) error) {
	m.lists = lists
}

// Lists reads the library sources' lists of films and of series where they
// are due, and waits for them for up to wait, so that what the admin offers
// to pick, and what the channels play, is up to date.
func (m *Manager) Lists(ctx context.Context, wait time.Duration) {
	if m.lists == nil {
		return
	}
	if err := m.lists(ctx, wait); err != nil && ctx.Err() == nil {
		m.log.Warn("cannot read the films and series of the library sources", "error", err)
	}
}

// UseMeasurer makes the manager measure files with x.
func (m *Manager) UseMeasurer(x Measurer) { m.measure = x }

// OnSource makes the manager tell fn of the built-in source, once it is
// made and whenever the channels change.
func (m *Manager) OnSource(fn func(id int64, name string)) { m.onSource = fn }

// Changed says that the household's own channels changed: what they play,
// or which there are. The manager tells of the built-in source, which the
// first channel makes, and lays the schedules out again soon.
func (m *Manager) Changed(ctx context.Context) {
	if m.onSource != nil {
		if id, name, ok, err := m.st.OwnSourceNamed(ctx); err == nil && ok {
			m.onSource(id, name)
		}
	}
	m.Poke()
}

// Episodes returns a series' episodes, read from its source first where
// they are due, for the administrator to pick from.
func (m *Manager) Episodes(ctx context.Context, series int64) ([]store.Episode, error) {
	if m.open != nil {
		if err := m.open(ctx, series); err != nil && !errors.Is(err, store.ErrNotFound) {
			m.log.Warn("cannot read a series' episodes from its source", "error", err)
		}
	}
	return m.st.Episodes(ctx, series)
}

// Poke makes the manager look at the schedules now, as when a channel
// changed.
func (m *Manager) Poke() {
	select {
	case m.poke <- struct{}{}:
	default:
	}
}

// Run looks at the schedules now, every few minutes, and when poked, until
// ctx is done.
func (m *Manager) Run(ctx context.Context) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		m.Round(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-m.poke:
		}
	}
}

// Round looks at every channel's schedule once: it reads the episodes of
// its series that are due, lays it out, measures some of its files, and
// lays it out again if they gave lengths. Programmes that ended a day ago
// go.
func (m *Manager) Round(ctx context.Context) {
	list, err := m.st.OwnChannels(ctx)
	if err != nil {
		if ctx.Err() == nil {
			m.log.Error("cannot read the household's own channels", "error", err)
		}
		return
	}
	if len(list) > 0 {
		m.Lists(ctx, listsWait)
	}
	for _, c := range list {
		if ctx.Err() != nil {
			return
		}
		m.readEpisodes(ctx, c)
		if err := m.lay(ctx, c.ID); err != nil {
			m.log.Warn("cannot lay out a channel's schedule", "channel", c.Name, "error", err)
			continue
		}
		if m.measureSome(ctx, c) > 0 {
			if err := m.lay(ctx, c.ID); err != nil {
				m.log.Warn("cannot lay out a channel's schedule", "channel", c.Name, "error", err)
			}
		}
	}
	if err := m.st.PruneOwnProgrammes(ctx, m.now().Add(-keepDone)); err != nil && ctx.Err() == nil {
		m.log.Warn("cannot remove old programmes of the household's channels", "error", err)
	}
}

// readEpisodes reads the episodes of the series that a channel plays, from
// their sources, where they were never read or not for episodesEvery.
func (m *Manager) readEpisodes(ctx context.Context, c store.OwnChannel) {
	if m.open == nil {
		return
	}
	series, err := m.st.OwnSeries(ctx, c.ID)
	if err != nil {
		m.log.Warn("cannot look up the series that a channel plays", "channel", c.Name, "error", err)
		return
	}
	now := m.now()
	for id, at := range series {
		m.mu.Lock()
		last := m.read[id]
		m.mu.Unlock()
		if !at.IsZero() && now.Sub(at) < episodesEvery || now.Sub(last) < episodesEvery {
			continue
		}
		m.mu.Lock()
		m.read[id] = now
		m.mu.Unlock()
		if err := m.open(ctx, id); err != nil && ctx.Err() == nil {
			m.log.Warn("cannot read the episodes of a series that a channel plays", "channel", c.Name, "error", err)
		}
	}
}

// lay lays a channel's schedule out to Horizon from now.
func (m *Manager) lay(ctx context.Context, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	items, err := m.st.OwnItems(ctx, id)
	if err != nil {
		return err
	}
	// Once a file is measured, or a series' episodes are read, the channel
	// can play what it passed over before: its schedule is laid out again
	// from the end of the programme that is on. A restart keeps it as it
	// was.
	could := playableKeys(items)
	if before, ok := m.playable[id]; ok && before != could {
		if err := m.st.DropOwnProgrammesAfterOn(ctx, id, now); err != nil {
			return err
		}
	}
	m.playable[id] = could
	last, ok, err := m.st.LastOwnProgramme(ctx, id)
	if err != nil {
		return err
	}
	if ok && !last.Stop.Before(now.Add(Horizon)) {
		return nil
	}
	var from *store.OwnProgramme
	if ok {
		from = &last
	}
	return m.st.AddOwnProgrammes(ctx, id, Layout(items, from, now, now.Add(Horizon)))
}

// playableKeys names the items that a schedule can hold, those whose
// lengths are known, in their order.
func playableKeys(items []store.OwnItem) string {
	var b strings.Builder
	for _, it := range items {
		if length(it) >= minLength {
			fmt.Fprintf(&b, "%d/%d;", it.TitleID, it.EpisodeID)
		}
	}
	return b.String()
}

// measureSome measures, a few at a time, the files of a channel whose
// lengths are not measured yet, in the order in which they play from the
// programme on now, and returns how many it measured.
func (m *Manager) measureSome(ctx context.Context, c store.OwnChannel) int {
	if m.measure == nil {
		return 0
	}
	items, err := m.st.OwnItems(ctx, c.ID)
	if err != nil || len(items) == 0 {
		return 0
	}
	start := 0
	if on, err := m.st.OwnProgrammes(ctx, c.ID, m.now(), m.now().Add(time.Millisecond)); err == nil && len(on) > 0 {
		start = on[0].Item
	}
	var todo []store.OwnItem
	seen := map[[2]int64]bool{}
	now := m.now()
	for k := range items {
		it := items[(start+k)%len(items)]
		key := [2]int64{it.TitleID, it.EpisodeID}
		if it.Measured || seen[key] {
			continue
		}
		seen[key] = true
		m.failMu.Lock()
		until, failed := m.failed[key]
		m.failMu.Unlock()
		if failed && now.Before(until) {
			continue
		}
		if todo = append(todo, it); len(todo) == measureRound {
			break
		}
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	done := 0
	for _, it := range todo {
		select {
		case m.slots <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return done
		}
		wg.Go(func() {
			defer func() { <-m.slots }()
			if err := m.measureOne(ctx, it); err != nil {
				if ctx.Err() == nil {
					m.log.Warn("cannot measure a file that a channel plays; it is tried again later", "channel", c.Name,
						"title", it.Name, "error", err)
				}
				m.failMu.Lock()
				m.failed[[2]int64{it.TitleID, it.EpisodeID}] = m.now().Add(measureAgain)
				m.failMu.Unlock()
				return
			}
			mu.Lock()
			done++
			mu.Unlock()
		})
	}
	wg.Wait()
	if done > 0 {
		m.log.Info("measured the files that a channel plays", "channel", c.Name, "files", done)
	}
	return done
}

// measureOne measures an item's file.
func (m *Manager) measureOne(ctx context.Context, it store.OwnItem) error {
	item, err := m.st.OwnPlayable(ctx, it.TitleID, it.EpisodeID)
	if err != nil {
		return err
	}
	return m.measure.Measure(ctx, item)
}

// At returns the programme of a channel that is on at t, laying the
// schedule out first if it does not reach t. When none is on, it returns
// false and when the next starts, which is the zero time if none is laid
// out.
func (m *Manager) At(ctx context.Context, id int64, t time.Time) (store.OwnProgramme, bool, time.Time, error) {
	find := func() ([]store.OwnProgramme, error) {
		return m.st.OwnProgrammes(ctx, id, t, t.Add(Horizon))
	}
	list, err := find()
	if err != nil {
		return store.OwnProgramme{}, false, time.Time{}, err
	}
	if len(list) == 0 {
		if err := m.lay(ctx, id); err != nil {
			return store.OwnProgramme{}, false, time.Time{}, err
		}
		if list, err = find(); err != nil {
			return store.OwnProgramme{}, false, time.Time{}, err
		}
	}
	if len(list) == 0 {
		return store.OwnProgramme{}, false, time.Time{}, nil
	}
	if p := list[0]; !p.Start.After(t) {
		return p, true, p.Stop, nil
	}
	return store.OwnProgramme{}, false, list[0].Start, nil
}

// Card returns the file of a channel's card in form f: its logo, where it
// has one that loads, in the middle of a plain ground, as a PNG picture of
// the form's size, which it draws the first time.
func (m *Manager) Card(ctx context.Context, id int64, f Form) (string, error) {
	c, err := m.st.OwnChannel(ctx, id)
	if err != nil {
		return "", err
	}
	logo := ""
	if c.Logo != "" {
		logo = artwork.Key(c.Logo)[:12]
	}
	prefix := strconv.FormatInt(id, 10) + "-"
	name := prefix + strconv.Itoa(f.Width) + "x" + strconv.Itoa(f.Height) + "-" + logo + ".png"
	path := filepath.Join(m.dir, name)
	if _, err := os.Stat(path); err == nil {
		return path, nil
	}
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return "", err
	}
	img := image.NewRGBA(image.Rect(0, 0, f.Width, f.Height))
	draw.Draw(img, img.Bounds(), image.NewUniform(ground), image.Point{}, draw.Src)
	if c.Logo != "" && m.art != nil {
		if pic, err := m.logo(ctx, c.Logo, f); err != nil {
			m.log.Info("a channel's card is drawn without its logo, which does not load", "channel", c.Name, "error", err)
		} else {
			b := pic.Bounds()
			at := image.Pt((f.Width-b.Dx())/2, (f.Height-b.Dy())/2)
			draw.Draw(img, b.Sub(b.Min).Add(at), pic, b.Min, draw.Over)
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(m.dir, ".card-*")
	if err != nil {
		return "", err
	}
	if _, err := tmp.Write(out.Bytes()); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return "", err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	// Cards of the channel in another form, or with another logo, go.
	if entries, err := os.ReadDir(m.dir); err == nil {
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), prefix) && e.Name() != name {
				os.Remove(filepath.Join(m.dir, e.Name()))
			}
		}
	}
	return path, nil
}

// logo returns a channel's logo, fetched once, scaled down to fit half
// the form's picture.
func (m *Manager) logo(ctx context.Context, address string, f Form) (image.Image, error) {
	ctx, cancel := context.WithTimeout(ctx, cardWait)
	defer cancel()
	file, _, err := m.art.Get(ctx, artwork.CardKind, address, "")
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	pic, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("decode the logo: %w", err)
	}
	if pic.Bounds().Empty() {
		return nil, errors.New("the logo is empty")
	}
	return artwork.Fit(pic, f.Width/2, f.Height/2), nil
}

// Forget removes a channel's cards, once the channel is removed.
func (m *Manager) Forget(id int64) {
	prefix := strconv.FormatInt(id, 10) + "-"
	if entries, err := os.ReadDir(m.dir); err == nil {
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), prefix) {
				os.Remove(filepath.Join(m.dir, e.Name()))
			}
		}
	}
}
