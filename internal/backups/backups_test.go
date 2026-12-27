// SPDX-License-Identifier: AGPL-3.0-or-later

package backups

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/secrets"
	"overscan.gureet.ca/internal/store"
)

// newKeeper returns the keeper of a new database in a folder of its own,
// whose clock the test sets.
func newKeeper(t *testing.T, now *time.Time) (*Keeper, *store.Store, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(context.Background(), filepath.Join(dir, store.FileName), quiet())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	k := New(st, quiet(), dir, secrets.NewRandomBox())
	k.now = func() time.Time { return *now }
	return k, st, dir
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func names(t *testing.T, k *Keeper) []string {
	t.Helper()
	all, err := k.List()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, b := range all {
		out = append(out, b.Name)
	}
	return out
}

func TestDue(t *testing.T) {
	london, err := time.LoadLocation("Europe/London")
	if err != nil {
		t.Skip("no time zones here")
	}
	at := func(s string) time.Time {
		v, err := time.ParseInLocation("2006-01-02 15:04", s, london)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, c := range []struct{ every, now, want string }{
		{store.BackupNightly, "2026-11-18 03:59", "2026-11-17 04:00"},
		{store.BackupNightly, "2026-11-18 04:00", "2026-11-18 04:00"},
		{store.BackupNightly, "2026-12-01 02:00", "2026-11-30 04:00"},
		{store.BackupNightly, "2026-10-25 12:00", "2026-10-25 04:00"}, // the clocks went back that night
		{store.BackupWeekly, "2026-11-18 12:00", "2026-11-16 04:00"},  // a Wednesday
		{store.BackupWeekly, "2026-11-22 23:00", "2026-11-16 04:00"},  // a Sunday
		{store.BackupWeekly, "2026-11-16 03:00", "2026-11-09 04:00"},  // a Monday, too early
		{store.BackupWeekly, "2026-11-16 04:00", "2026-11-16 04:00"},
	} {
		if got := Due(c.every, at(c.now)); !got.Equal(at(c.want)) {
			t.Errorf("every %s at %s: %s, want %s", c.every, c.now, got, c.want)
		}
	}
}

func TestSchedule(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.Local)
	k, st, _ := newKeeper(t, &now)
	k.check(ctx)
	if got := names(t, k); len(got) != 0 {
		t.Fatalf("made %v without a schedule", got)
	}
	if err := st.SetBackupSchedule(ctx, store.BackupSchedule{Every: store.BackupNightly, Keep: 2}); err != nil {
		t.Fatal(err)
	}
	byHand, err := k.Make(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// The first is made at once, and then one each night.
	var made []string
	for _, step := range []time.Duration{0, time.Hour, 14 * time.Hour, 3 * time.Hour, 24 * time.Hour, 24 * time.Hour} {
		now = now.Add(step)
		k.check(ctx)
		k.check(ctx)
		all, err := k.List()
		if err != nil {
			t.Fatal(err)
		}
		for _, b := range all {
			if b.Kind == Scheduled && !slices.Contains(made, b.Name) {
				made = append(made, b.Name)
			}
		}
	}
	if len(made) != 4 {
		t.Errorf("made %d, want 4: %v", len(made), made)
	}
	// The last two of its own stay, and the one made by hand.
	want := []string{made[3], made[2], byHand.Name}
	if got := names(t, k); !slices.Equal(got, want) {
		t.Errorf("keeps %v, want %v", got, want)
	}
}

func TestScheduleThatFails(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.Local)
	k, st, dir := newKeeper(t, &now)
	if err := st.SetBackupSchedule(ctx, store.BackupSchedule{Every: store.BackupWeekly, Keep: 2}); err != nil {
		t.Fatal(err)
	}
	// A file is where the folder would be.
	blocked := filepath.Join(dir, store.BackupsFolder)
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	k.check(ctx)
	at, err := k.Failed()
	if err == nil || !at.Equal(now) {
		t.Fatalf("failed %v at %s", err, at)
	}
	// It is tried again after an hour, not every minute.
	if err := os.Remove(blocked); err != nil {
		t.Fatal(err)
	}
	now = now.Add(30 * time.Minute)
	k.check(ctx)
	if got := names(t, k); len(got) != 0 {
		t.Errorf("tried again too soon: %v", got)
	}
	now = now.Add(31 * time.Minute)
	k.check(ctx)
	if _, err := k.Failed(); err != nil || len(names(t, k)) != 1 {
		t.Errorf("after an hour: %v, %v", err, names(t, k))
	}
}

func TestRun(t *testing.T) {
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.Local)
	k, st, _ := newKeeper(t, &now)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		k.Run(ctx)
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()
	if err := st.SetBackupSchedule(ctx, store.BackupSchedule{Every: store.BackupNightly, Keep: 2}); err != nil {
		t.Fatal(err)
	}
	k.Wake() // rather than within a minute
	for deadline := time.Now().Add(10 * time.Second); len(names(t, k)) == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no backup after the schedule was set")
		}
	}
}

func TestListAndDelete(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 20, 15, 30, 0, 0, time.UTC)
	k, _, dir := newKeeper(t, &now)
	if got := names(t, k); got != nil {
		t.Errorf("without the folder: %v", got)
	}
	first, err := k.Make(ctx)
	if err != nil || first.Kind != ByHand || !first.At.Equal(now) || first.Size == 0 {
		t.Fatalf("made %+v, %v", first, err)
	}
	second, err := k.Make(ctx) // in the same second
	if err != nil || second.Name == first.Name {
		t.Fatalf("made %+v, %v", second, err)
	}
	folder := filepath.Join(dir, store.BackupsFolder)
	put := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(folder, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put("before-upgrade-20261101-080000-schema42.db")
	put("old copy.db")
	put("notes.txt")
	put(".overscan-20261120-153000.db")
	if err := os.Mkdir(filepath.Join(folder, "folder.db"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, store.FileName), filepath.Join(folder, "link.db")); err != nil {
		t.Fatal(err)
	}
	all, err := k.List()
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]Kind{}
	for _, b := range all {
		kinds[b.Name] = b.Kind
	}
	if len(all) != 4 || kinds["old copy.db"] != Other || kinds["before-upgrade-20261101-080000-schema42.db"] != BeforeUpgrade ||
		all[len(all)-1].Kind != BeforeUpgrade {
		t.Errorf("listed %+v", all)
	}

	for _, name := range []string{"../overscan.db", "", ".", "notes.txt", "link.db", "folder.db", "absent.db", ".overscan-20261120-153000.db"} {
		if err := k.Delete(name); !errors.Is(err, ErrNotFound) {
			t.Errorf("deleting %q: %v", name, err)
		}
	}
	if err := k.Delete(first.Name); err != nil {
		t.Error(err)
	}
	if _, err := k.Get(first.Name); !errors.Is(err, ErrNotFound) {
		t.Errorf("after deleting it: %v", err)
	}
}

func TestAdd(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 20, 15, 30, 0, 0, time.UTC)
	k, _, dir := newKeeper(t, &now)
	made, err := k.Make(ctx)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(k.Path(made))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ from, want string }{
		{"scheduled-20261101-040000 (1).db", "uploaded-20261101-040000.db"},
		{"../../mine.db", "uploaded-20261120-153000.db"},
		{"overscan-20991231-000000.db", "uploaded-20261120-153000-2.db"},
	} {
		if b, err := k.Add(ctx, strings.NewReader(string(data)), c.from); err != nil || b.Name != c.want || b.Kind != Uploaded {
			t.Errorf("%s: %+v, %v; want %s", c.from, b, err, c.want)
		}
	}
	if _, err := k.Add(ctx, strings.NewReader("not a database"), "x.db"); !errors.Is(err, store.ErrNotBackup) {
		t.Errorf("a text: %v", err)
	}
	broken := io.MultiReader(strings.NewReader(string(data[:100])), failing{})
	if _, err := k.Add(ctx, broken, "x.db"); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("a file cut short: %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(dir, store.BackupsFolder))
	if err != nil || len(entries) != 4 {
		t.Errorf("the folder holds %v, %v", entries, err)
	}
}

type failing struct{}

func (failing) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestRestore(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 20, 15, 30, 0, 0, time.UTC)
	k, st, dir := newKeeper(t, &now)
	path := filepath.Join(dir, store.FileName)
	b, err := k.Make(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := k.Restore(ctx, b); !errors.Is(err, ErrNoRestart) {
		t.Errorf("without a restart: %v", err)
	}
	restarts := 0
	k.UseRestart(func() { restarts++ })
	bad := filepath.Join(dir, store.BackupsFolder, "bad.db")
	if err := os.WriteFile(bad, []byte("not a database"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := k.Restore(ctx, Backup{Name: "bad.db"}); !errors.Is(err, store.ErrNotBackup) || restarts != 0 {
		t.Errorf("a bad file: %v, %d restarts", err, restarts)
	}
	if err := st.SetBackupSchedule(ctx, store.BackupSchedule{Every: store.BackupWeekly, Keep: 5}); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		now = now.Add(time.Minute)
		if err := k.Restore(ctx, b); err != nil {
			t.Fatal(err)
		}
	}
	if restarts != 5 {
		t.Errorf("%d restarts, want 5", restarts)
	}
	n := 0
	var last Backup
	all, err := k.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range all {
		if b.Kind == BeforeRestore {
			if n++; n == 1 {
				last = b
			}
		}
	}
	if n != keepBeforeRestore {
		t.Errorf("%d backups from before a restore, want %d", n, keepBeforeRestore)
	}

	every := func() string {
		t.Helper()
		s, res, err := store.OpenRestored(ctx, path, quiet())
		if err != nil || res == nil || res.Err != nil {
			t.Fatalf("starting again: %+v, %v", res, err)
		}
		defer s.Close()
		set, err := s.BackupSchedule(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return set.Every
	}
	st.Close()
	if got := every(); got != store.BackupNever {
		t.Errorf("the backup put back has the schedule %q", got)
	}
	// And the one from before the restore brings back what was there.
	if err := store.StageRestore(ctx, k.Path(last), path); err != nil {
		t.Fatal(err)
	}
	if got := every(); got != store.BackupWeekly {
		t.Errorf("going back to before the restore has the schedule %q", got)
	}
}
