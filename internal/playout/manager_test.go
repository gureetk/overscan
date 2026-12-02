// SPDX-License-Identifier: AGPL-3.0-or-later

package playout

import (
	"context"
	"errors"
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
