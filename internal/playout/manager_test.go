// SPDX-License-Identifier: AGPL-3.0-or-later

package playout

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"overscan.gureet.ca/internal/media"
	"overscan.gureet.ca/internal/secrets"
	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
)

// fakeMeasurer measures the files that it is let measure, each as lasting
// lengths says, and fails the others.
type fakeMeasurer struct {
	st      *store.Store
	mu      sync.Mutex
	lengths map[string]float64 // by name
	asked   []string
}

func (f *fakeMeasurer) Measure(ctx context.Context, item store.PlayableItem) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, item.Name)
	l, ok := f.lengths[item.Name]
	if !ok {
		return errors.New("not yet")
	}
	return f.st.SetMedia(ctx, item.TitleID, 0, media.Info{Duration: l}, time.Now())
}

// Once a file is measured, the channel can play what it passed over: its
// schedule is laid out again from the end of the programme that is on,
// which stays as it was.
func TestManagerLaysOutAgainOnceMeasured(t *testing.T) {
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), store.FileName), log)
	if err != nil {
		t.Fatal(err)
	}
	st.UseKey(secrets.NewRandomBox())
	t.Cleanup(func() { _ = st.Close() })
	films, err := st.AddSource(ctx, source.Settings{Name: "films", Type: source.TypeFolder, URL: "/srv/films"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 1, 20, 0, 0, 0, time.UTC)
	if _, err := st.ApplyLibrary(ctx, films, store.KindMovie, []store.LibraryCategory{{Key: "films", Name: "Films"}}, []store.LibraryTitle{
		{Key: "Quiet Harbour (2020).mkv", Category: "films", Name: "Quiet Harbour", Year: 2020, Container: "mkv", AddedAt: now},
		{Key: "Long Field (2018).mkv", Category: "films", Name: "Long Field", Year: 2018, Container: "mkv", AddedAt: now},
	}, now); err != nil {
		t.Fatal(err)
	}
	ids := map[string]int64{}
	choices, err := st.OwnTitleChoices(ctx, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range choices {
		ids[c.Name] = c.ID
	}
	id, err := st.AddOwnChannel(ctx, store.OwnChannel{Name: "Evening Films", Profile: "h264-720p", Rate: store.OwnRate25}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetOwnPicks(ctx, id, []store.OwnPick{
		{Kind: store.PickFilm, TitleID: ids["Quiet Harbour"]},
		{Kind: store.PickFilm, TitleID: ids["Long Field"]},
	}, now); err != nil {
		t.Fatal(err)
	}

	m := New(st, log, nil, t.TempDir())
	m.now = func() time.Time { return now }
	measurer := &fakeMeasurer{st: st, lengths: map[string]float64{"Quiet Harbour": 3600}}
	m.UseMeasurer(measurer)
	names := func() []string {
		t.Helper()
		list, err := st.OwnProgrammes(ctx, id, now, now.Add(6*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, p := range list {
			out = append(out, p.Name)
		}
		return out
	}

	ch, err := st.OwnChannel(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	// guide is what the channel's guide shows over the next three hours.
	guide := func() string {
		t.Helper()
		list, err := st.Programmes(ctx, ch.ChannelID, now, now.Add(3*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, p := range list {
			out = append(out, p.Start.Format("15:04")+" "+p.Title)
		}
		return strings.Join(out, ", ")
	}

	// Long Field cannot be measured yet: the schedule passes it over, and
	// the guide shows what it lays out.
	m.Round(ctx)
	if got := names(); len(got) != 6 || got[0] != "Quiet Harbour" || got[5] != "Quiet Harbour" {
		t.Fatalf("with Quiet Harbour alone: %v", got)
	}
	if got, want := guide(), "20:00 Quiet Harbour, 21:00 Quiet Harbour, 22:00 Quiet Harbour"; got != want {
		t.Errorf("the guide: %s, want %s", got, want)
	}
	if n, err := st.CountOwnProgrammes(ctx, id, now); err != nil || n != int((Ahead+layBeyond)/time.Hour) {
		t.Errorf("%d programmes ahead, %v; want a week and a day of them", n, err)
	}
	// A restart lays nothing out again.
	m = New(st, log, nil, t.TempDir())
	m.now = func() time.Time { return now }
	m.UseMeasurer(measurer)
	m.Round(ctx)
	if got := names(); len(got) != 6 || got[1] != "Quiet Harbour" {
		t.Fatalf("after a restart: %v", got)
	}

	// An hour and a half later, it is measured: the programme on stays, and
	// what follows takes Long Field in its turn.
	now = now.Add(90 * time.Minute)
	measurer.mu.Lock()
	measurer.lengths["Long Field"] = 1800
	measurer.mu.Unlock()
	m.Round(ctx)
	list, err := st.OwnProgrammes(ctx, id, now, now.Add(3*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range list {
		got = append(got, p.Start.Format("15:04")+" "+p.Name)
	}
	want := []string{"21:00 Quiet Harbour", "22:00 Long Field", "22:30 Quiet Harbour", "23:30 Long Field"}
	if len(got) < len(want) || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] || got[3] != want[3] {
		t.Errorf("once Long Field is measured: %v, want %v first", got, want)
	}
	if got, want := guide(), "21:00 Quiet Harbour, 22:00 Long Field, 22:30 Quiet Harbour, 23:30 Long Field, 00:00 Quiet Harbour"; got != want {
		t.Errorf("the guide once Long Field is measured: %s, want %s", got, want)
	}
}

// measuredChannel makes a folder of films, each measured as lasting the
// seconds that lengths gives in turn, and a channel that plays them in
// that order, and returns the store, the channel and a manager whose clock
// is *now.
func measuredChannel(t *testing.T, now *time.Time, lengths ...float64) (*store.Store, int64, *Manager) {
	t.Helper()
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), store.FileName), log)
	if err != nil {
		t.Fatal(err)
	}
	st.UseKey(secrets.NewRandomBox())
	t.Cleanup(func() { _ = st.Close() })
	films, err := st.AddSource(ctx, source.Settings{Name: "films", Type: source.TypeFolder, URL: "/srv/films"})
	if err != nil {
		t.Fatal(err)
	}
	var titles []store.LibraryTitle
	for i := range lengths {
		name := fmt.Sprintf("Clip %d", i+1)
		titles = append(titles, store.LibraryTitle{Key: name + ".mkv", Category: "films", Name: name, Container: "mkv", AddedAt: *now})
	}
	if _, err := st.ApplyLibrary(ctx, films, store.KindMovie, []store.LibraryCategory{{Key: "films", Name: "Films"}}, titles, *now); err != nil {
		t.Fatal(err)
	}
	choices, err := st.OwnTitleChoices(ctx, "Clip", len(lengths))
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]int64{}
	for _, c := range choices {
		byName[c.Name] = c.ID
	}
	var picks []store.OwnPick
	for i, l := range lengths {
		tid := byName[fmt.Sprintf("Clip %d", i+1)]
		if err := st.SetMedia(ctx, tid, 0, media.Info{Format: "matroska", Duration: l}, *now); err != nil {
			t.Fatal(err)
		}
		picks = append(picks, store.OwnPick{Kind: store.PickFilm, TitleID: tid})
	}
	id, err := st.AddOwnChannel(ctx, store.OwnChannel{Name: "Evening Films", Profile: "h264-720p", Rate: store.OwnRate25}, *now)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetOwnPicks(ctx, id, picks, *now); err != nil {
		t.Fatal(err)
	}
	m := New(st, log, nil, t.TempDir())
	m.now = func() time.Time { return *now }
	return st, id, m
}

// A channel of short clips, laid out again after the server was off for
// most of a day, keeps the programmes ahead that it may, beside those of
// the day that it catches up on, and has one on now.
func TestManagerCapsOnlyWhatIsAhead(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 1, 20, 0, 0, 0, time.UTC)
	st, id, m := measuredChannel(t, &now, 10, 10, 10)
	m.Round(ctx)
	if n, err := st.CountOwnProgrammes(ctx, id, now); err != nil || n != mostAhead {
		t.Fatalf("%d programmes ahead, %v; want %d", n, err, mostAhead)
	}

	now = now.Add(23 * time.Hour)
	m.Round(ctx)
	if n, err := st.CountOwnProgrammes(ctx, id, now); err != nil || n != mostAhead {
		t.Errorf("after most of a day off: %d programmes ahead, %v; want %d", n, err, mostAhead)
	}
	if p, on, _, err := m.At(ctx, id, now); err != nil || !on || !p.Stop.After(now) {
		t.Errorf("after most of a day off: on now %+v, %v, %v", p, on, err)
	}
	// The first layout's programmes ended 17.5 hours ago; the second keeps
	// the last of what it caught up on.
	if n, err := st.CountOwnProgrammes(ctx, id, now.Add(-6*time.Hour)); err != nil || n != 2*mostAhead {
		t.Errorf("after most of a day off: %d programmes of the last six hours and ahead, %v; want %d", n, err, 2*mostAhead)
	}
}

// A clock set back past a channel's schedule, as one that ran ahead and
// was put right, finds a programme on: the schedule is laid out again from
// now, going on from where it was.
func TestManagerFollowsAClockSetBack(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 3, 20, 0, 0, 0, time.UTC)
	st, id, m := measuredChannel(t, &now, 3600, 1800, 2700)
	m.Round(ctx)
	// A day and a quarter later, the programmes that ended more than a
	// day ago have gone, and the first kept is the second clip, from five
	// hours and a half to six after the channel started: rounds of two
	// hours and a quarter.
	now = now.Add(30 * time.Hour)
	m.Round(ctx)
	first, ok, err := st.FirstOwnProgramme(ctx, id)
	if err != nil || !ok || first.Name != "Clip 2" {
		t.Fatalf("the first programme: %+v, %v, %v", first, ok, err)
	}

	now = now.Add(-72 * time.Hour)
	m.Round(ctx)
	p, on, _, err := m.At(ctx, id, now)
	if err != nil || !on {
		t.Fatalf("with the clock set back: on now %+v, %v, %v", p, on, err)
	}
	if !p.Start.Equal(now) || p.Name != "Clip 2" {
		t.Errorf("with the clock set back, on now: %s from %s; want Clip 2 from %s", p.Name, p.Start, now)
	}
	if last, _, err := st.LastOwnProgramme(ctx, id); err != nil || last.Start.After(now.Add(Ahead+layBeyond)) {
		t.Errorf("with the clock set back, the schedule reaches to %s, %v", last.Start, err)
	}
	// It goes on from there once the clock runs on.
	now = now.Add(75 * time.Minute)
	m.Round(ctx)
	if p, on, _, err := m.At(ctx, id, now); err != nil || !on || p.Name != "Clip 1" {
		t.Errorf("an hour and a quarter later: %+v, %v, %v", p, on, err)
	}
	if p, ok, err := st.FirstOwnProgramme(ctx, id); err != nil || !ok || p.Name != "Clip 2" || p.Start.After(now) {
		t.Errorf("an hour and a quarter later, the first programme: %+v, %v, %v", p, ok, err)
	}
}

// Only a folder's files are measured in the background: a media server
// gives its files' lengths, and a measure would take one of its streams.
func TestManagerMeasuresOnlyFoldersFiles(t *testing.T) {
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), store.FileName), log)
	if err != nil {
		t.Fatal(err)
	}
	st.UseKey(secrets.NewRandomBox())
	t.Cleanup(func() { _ = st.Close() })
	now := time.Date(2026, 12, 1, 20, 0, 0, 0, time.UTC)
	server, err := st.AddSource(ctx, source.Settings{Name: "den", Type: source.TypeJellyfin,
		URL: "http://jellyfin.example:8096", Password: "0123456789abcdef"})
	if err != nil {
		t.Fatal(err)
	}
	films, err := st.AddSource(ctx, source.Settings{Name: "films", Type: source.TypeFolder, URL: "/srv/films"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApplyLibrary(ctx, server, store.KindMovie, []store.LibraryCategory{{Key: "lib1", Name: "Films"}}, []store.LibraryTitle{
		{Key: "f1", Category: "lib1", Name: "Quiet Harbour", Container: "mkv", AddedAt: now},
		{Key: "f2", Category: "lib1", Name: "Coastline", Container: "mkv", AddedAt: now},
	}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApplyLibrary(ctx, films, store.KindMovie, []store.LibraryCategory{{Key: "films", Name: "Films"}}, []store.LibraryTitle{
		{Key: "Long Field (2018).mkv", Category: "films", Name: "Long Field", Year: 2018, Container: "mkv", AddedAt: now},
	}, now); err != nil {
		t.Fatal(err)
	}
	ids := map[string]int64{}
	choices, err := st.OwnTitleChoices(ctx, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range choices {
		ids[c.Name] = c.ID
	}
	// The server gives Quiet Harbour's length, and none for Coastline.
	if err := st.SetMovieDetails(ctx, ids["Quiet Harbour"], store.TitleDetails{Duration: 5400}, "mkv", now); err != nil {
		t.Fatal(err)
	}
	id, err := st.AddOwnChannel(ctx, store.OwnChannel{Name: "Evening Films", Profile: "h264-720p", Rate: store.OwnRate25}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetOwnPicks(ctx, id, []store.OwnPick{
		{Kind: store.PickFilm, TitleID: ids["Quiet Harbour"]},
		{Kind: store.PickFilm, TitleID: ids["Coastline"]},
		{Kind: store.PickFilm, TitleID: ids["Long Field"]},
	}, now); err != nil {
		t.Fatal(err)
	}
	m := New(st, log, nil, t.TempDir())
	m.now = func() time.Time { return now }
	measurer := &fakeMeasurer{st: st, lengths: map[string]float64{"Long Field": 1800, "Quiet Harbour": 5399, "Coastline": 3000}}
	m.UseMeasurer(measurer)
	m.Round(ctx)
	measurer.mu.Lock()
	asked := append([]string{}, measurer.asked...)
	measurer.mu.Unlock()
	if len(asked) != 1 || asked[0] != "Long Field" {
		t.Errorf("measured %q, want only the folder's film", asked)
	}
	list, err := st.OwnProgrammes(ctx, id, now, now.Add(3*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range list {
		got = append(got, p.Start.Format("15:04")+" "+p.Name)
	}
	if want := []string{"20:00 Quiet Harbour", "21:30 Long Field", "22:00 Quiet Harbour"}; len(got) < 3 || got[0] != want[0] ||
		got[1] != want[1] || got[2] != want[2] {
		t.Errorf("the schedule %v, want %v first", got, want)
	}
}

// A channel with a block lays it out at its time, from its own list, and a
// change to its blocks lays the schedule out again from the end of the
// programme on (D163).
func TestManagerLaysOutBlocks(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 7, 6, 30, 0, 0, time.UTC) // a Monday
	st, id, m := measuredChannel(t, &now, 3600, 1800, 2700)
	m.zone = time.UTC
	c, err := st.OwnChannel(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	// The main list plays Clips 1 and 2; Mornings, from 07:00 to 08:00 on
	// time, Clip 3.
	if err := st.SetOwnPicks(ctx, id, c.Picks[:2], now); err != nil {
		t.Fatal(err)
	}
	b, err := st.AddOwnBlock(ctx, id, store.OwnBlock{Name: "Mornings", Days: store.AllDays, Start: 7 * 60, Stop: 8 * 60,
		OnTime: true, Order: store.OrderListed}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetOwnBlockPicks(ctx, id, b, c.Picks[2:], now); err != nil {
		t.Fatal(err)
	}
	m.Round(ctx)
	day := func(from time.Time) string {
		t.Helper()
		list, err := st.OwnProgrammes(ctx, id, from, from.Add(3*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, p := range list {
			x := p.Start.Format("15:04") + " " + p.Name
			if p.List != 0 {
				x += " (block)"
			}
			out = append(out, x)
		}
		return strings.Join(out, ", ")
	}
	// The first programme starts at once, across the block's time.
	if got, want := day(now), "06:30 Clip 1, 07:30 Clip 3 (block), 08:15 Clip 2, 08:45 Clip 1"; got != want {
		t.Errorf("Monday: %s, want %s", got, want)
	}
	tuesday := now.Add(24*time.Hour - 30*time.Minute)
	if got := day(tuesday); !strings.Contains(got, "07:00 Clip 3 (block)") {
		t.Errorf("Tuesday's block does not start on time: %s", got)
	}

	// At 07:40 the block starts at 07:30 instead: the programme on stays,
	// and what follows it is laid out again.
	now = now.Add(70 * time.Minute)
	if c, err = st.OwnChannel(ctx, id); err != nil {
		t.Fatal(err)
	}
	moved := c.Blocks[0]
	moved.Start = 7*60 + 30
	if err := st.ChangeOwnBlock(ctx, id, moved, now); err != nil {
		t.Fatal(err)
	}
	m.Round(ctx)
	if got := day(tuesday); !strings.Contains(got, "07:30 Clip 3 (block)") {
		t.Errorf("Tuesday's block once moved: %s", got)
	}
	if got := day(now.Add(-10 * time.Minute)); !strings.HasPrefix(got, "07:30 Clip 3 (block), 08:15 Clip 2") {
		t.Errorf("Monday once the block moved: %s", got)
	}
}
