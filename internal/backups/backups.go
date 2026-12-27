// SPDX-License-Identifier: AGPL-3.0-or-later

// Package backups keeps copies of the database in the backups folder beside
// it, and puts one back (D198). It makes them when the administrator asks,
// and on a schedule that the administrator sets; "overscan backup" and an
// upgrade (D117) put theirs in the same folder, and a file copied into it by
// hand counts as one too.
package backups

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ncruces/go-sqlite3"

	"overscan.gureet.ca/internal/secrets"
	"overscan.gureet.ca/internal/store"
)

// Kind says what made a backup.
type Kind string

// The kinds of backup, by how their files' names start.
const (
	ByHand        Kind = "by_hand"        // in the admin, or with "overscan backup"
	Scheduled     Kind = "scheduled"      // on the schedule
	BeforeUpgrade Kind = "before_upgrade" // as a new version changed the schema (D117)
	BeforeRestore Kind = "before_restore" // as another backup took the database's place
	Uploaded      Kind = "uploaded"       // from a file, in the admin
	Other         Kind = "other"          // a file that somebody put into the folder
)

var prefixes = []struct {
	kind   Kind
	prefix string
}{
	{ByHand, "overscan-"},
	{Scheduled, "scheduled-"},
	{BeforeUpgrade, "before-upgrade-"},
	{BeforeRestore, "before-restore-"},
	{Uploaded, "uploaded-"},
}

const (
	// stampLayout is a backup's time in its file's name, in UTC.
	stampLayout = "20060102-150405"
	// ending is the end of every backup's file name.
	ending = ".db"
	// hour is when the scheduled backups are made, by the server's clock.
	hour = 4
	// keepBeforeRestore is how many of the copies made before a restore
	// are kept.
	keepBeforeRestore = 3
	// MaxUpload is the largest file that is taken as a backup.
	MaxUpload = 4 << 30
)

// How often the keeper looks whether a scheduled backup is due, and how long
// it waits after one failed. Tests shorten them.
var (
	tick  = time.Minute
	again = time.Hour
)

var (
	// ErrNotFound is returned for a backup that is not in the folder.
	ErrNotFound = errors.New("backups: no such backup")
	// ErrTooLarge is returned for a file larger than MaxUpload.
	ErrTooLarge = errors.New("backups: the file is too large")
	// ErrNoRoom is returned when the disk is full.
	ErrNoRoom = errors.New("backups: the disk is full")
	// ErrNoRestart is returned by Restore where nothing starts the server
	// again.
	ErrNoRestart = errors.New("backups: this server cannot start itself again")
)

// Backup is a copy of the database in the folder.
type Backup struct {
	Name string // the file's
	Kind Kind
	At   time.Time // when the copy was made, as well as its name or the file says
	Size int64
}

// Keeper makes, lists, removes and puts back backups.
type Keeper struct {
	store   *store.Store
	log     *slog.Logger
	path    string // the database
	dir     string
	box     *secrets.Box
	restart func()
	now     func() time.Time
	wake    chan struct{}

	making sync.Mutex // held while the folder gets or loses a file

	mu       sync.Mutex
	failed   error // why the last scheduled backup failed, nil if it did not
	failedAt time.Time
	restored *store.Restored
}

// New returns the keeper of the backups of the database in dataDir, which st
// has open. box is the server's key, which says whether a backup's secrets
// can be read here.
func New(st *store.Store, log *slog.Logger, dataDir string, box *secrets.Box) *Keeper {
	return &Keeper{store: st, log: log, box: box, now: time.Now, wake: make(chan struct{}, 1),
		path: filepath.Join(dataDir, store.FileName), dir: filepath.Join(dataDir, store.BackupsFolder)}
}

// UseRestart gives the keeper what stops the server and starts it again, so
// that a backup takes the database's place.
func (k *Keeper) UseRestart(f func()) { k.restart = f }

// UseRestored tells the keeper what came of the backup that waited as the
// server started, nil if none did.
func (k *Keeper) UseRestored(r *store.Restored) { k.restored = r }

// Restored says what came of the backup that waited as the server started,
// nil if none did.
func (k *Keeper) Restored() *store.Restored { return k.restored }

// Dir returns the backups folder.
func (k *Keeper) Dir() string { return k.dir }

// Failed says why the last scheduled backup failed, and when; nil if it did
// not.
func (k *Keeper) Failed() (time.Time, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.failedAt, k.failed
}

func (k *Keeper) setFailed(at time.Time, err error) {
	k.mu.Lock()
	k.failedAt, k.failed = at, err
	k.mu.Unlock()
}

// Wake has the keeper look at the schedule now, as after it changed.
func (k *Keeper) Wake() {
	select {
	case k.wake <- struct{}{}:
	default:
	}
}

// Run makes the scheduled backups until ctx is done.
func (k *Keeper) Run(ctx context.Context) {
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		k.check(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-k.wake:
			k.setFailed(time.Time{}, nil) // the schedule changed: try at once
		}
	}
}

// check makes a scheduled backup if one is due, and removes the scheduled
// ones beyond those to keep.
func (k *Keeper) check(ctx context.Context) {
	set, err := k.store.BackupSchedule(ctx)
	if err != nil {
		if ctx.Err() == nil {
			k.log.Error("cannot read the backups' schedule", "error", err)
		}
		return
	}
	if set.Every == store.BackupNever {
		return
	}
	now := k.now()
	if at, failed := k.Failed(); failed != nil && now.Sub(at) < again {
		return
	}
	last, err := k.newest(Scheduled)
	if err == nil && !last.Before(Due(set.Every, now)) {
		return
	}
	var b Backup
	if err == nil {
		b, err = k.make(ctx, Scheduled, set.Keep)
	}
	if err != nil {
		if ctx.Err() == nil {
			k.log.Error("the scheduled backup failed", "error", err)
			k.setFailed(now, err)
		}
		return
	}
	k.setFailed(time.Time{}, nil)
	k.log.Info("made the scheduled backup", "file", b.Name, "bytes", b.Size)
}

// newest returns when the newest backup of a kind was made, or no time.
func (k *Keeper) newest(kind Kind) (time.Time, error) {
	all, err := k.List()
	if err != nil {
		return time.Time{}, err
	}
	for _, b := range all {
		if b.Kind == kind {
			return b.At, nil
		}
	}
	return time.Time{}, nil
}

// Due returns the last moment, up to now, at which a schedule makes a
// backup: four in the morning by the server's clock, each day or on Mondays.
func Due(every string, now time.Time) time.Time {
	y, m, d := now.Date()
	if every == store.BackupWeekly {
		d -= (int(now.Weekday()) + 6) % 7 // back to Monday
	}
	at := time.Date(y, m, d, hour, 0, 0, 0, now.Location())
	if at.After(now) {
		if every == store.BackupWeekly {
			d -= 7
		} else {
			d--
		}
		at = time.Date(y, m, d, hour, 0, 0, 0, now.Location())
	}
	return at
}

// stamp finds a backup's time in its file's name.
var stamp = regexp.MustCompile(`[0-9]{8}-[0-9]{6}`)

// List returns the backups in the folder, the newest first.
func (k *Keeper) List() ([]Backup, error) {
	entries, err := os.ReadDir(k.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("backups: %w", err)
	}
	var out []Backup
	for _, e := range entries {
		if b, ok := backupOf(e); ok {
			out = append(out, b)
		}
	}
	slices.SortFunc(out, func(a, b Backup) int {
		if c := b.At.Compare(a.At); c != 0 {
			return c
		}
		return strings.Compare(b.Name, a.Name)
	})
	return out, nil
}

// backupOf reads a file of the folder, and reports whether it is a backup by
// its name.
func backupOf(e fs.DirEntry) (Backup, bool) {
	name := e.Name()
	if !e.Type().IsRegular() || !isName(name) {
		return Backup{}, false
	}
	fi, err := e.Info()
	if err != nil {
		return Backup{}, false
	}
	b := Backup{Name: name, Kind: Other, At: fi.ModTime(), Size: fi.Size()}
	for _, p := range prefixes {
		if strings.HasPrefix(name, p.prefix) {
			b.Kind = p.kind
		}
	}
	if at, err := time.Parse(stampLayout, stamp.FindString(name)); err == nil {
		b.At = at
	}
	return b, true
}

// isName reports whether a file's name is one that a backup can have.
func isName(name string) bool {
	return strings.HasSuffix(name, ending) && !strings.HasPrefix(name, ".") && filepath.Base(name) == name && !strings.ContainsAny(name, `/\`)
}

// Get returns the backup of that name.
func (k *Keeper) Get(name string) (Backup, error) {
	all, err := k.List()
	if err != nil {
		return Backup{}, err
	}
	for _, b := range all {
		if b.Name == name {
			return b, nil
		}
	}
	return Backup{}, ErrNotFound
}

// Path returns where the backup of that name is.
func (k *Keeper) Path(b Backup) string { return filepath.Join(k.dir, b.Name) }

// Make makes a backup now.
func (k *Keeper) Make(ctx context.Context) (Backup, error) {
	b, err := k.make(ctx, ByHand, 0)
	if err == nil {
		k.log.Info("made a backup", "file", b.Name, "bytes", b.Size)
	}
	return b, err
}

// make makes a backup of a kind, and then removes the oldest of its kind
// beyond keep, unless keep is 0.
func (k *Keeper) make(ctx context.Context, kind Kind, keep int) (Backup, error) {
	k.making.Lock()
	defer k.making.Unlock()
	dest, err := k.newName(kind, k.now())
	if err != nil {
		return Backup{}, err
	}
	// Under a name that List passes over until it is whole.
	part := filepath.Join(k.dir, "."+filepath.Base(dest))
	if err := os.Remove(part); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Backup{}, fmt.Errorf("backups: %w", err)
	}
	if _, err := store.Backup(ctx, k.path, part); err != nil {
		return Backup{}, room(err)
	}
	if err := os.Rename(part, dest); err != nil {
		return Backup{}, fmt.Errorf("backups: %w", errors.Join(err, os.Remove(part)))
	}
	if keep > 0 {
		k.prune(kind, keep)
	}
	return k.Get(filepath.Base(dest))
}

// newName returns the path of a new backup of a kind made at t, in the
// folder, which it makes if it is not there.
func (k *Keeper) newName(kind Kind, t time.Time) (string, error) {
	if err := os.MkdirAll(k.dir, 0o700); err != nil {
		return "", fmt.Errorf("backups: %w", err)
	}
	var prefix string
	for _, p := range prefixes {
		if p.kind == kind {
			prefix = p.prefix
		}
	}
	name := prefix + t.UTC().Format(stampLayout)
	for i := 1; i < 100; i++ {
		path := filepath.Join(k.dir, name+ending)
		if i > 1 {
			path = filepath.Join(k.dir, fmt.Sprintf("%s-%d%s", name, i, ending))
		}
		if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
			return path, nil
		}
	}
	return "", errors.New("backups: too many backups of one second")
}

// prune removes the oldest backups of a kind beyond keep.
func (k *Keeper) prune(kind Kind, keep int) {
	all, err := k.List()
	if err != nil {
		return
	}
	n := 0
	for _, b := range all {
		if b.Kind != kind {
			continue
		}
		if n++; n <= keep {
			continue
		}
		if err := os.Remove(k.Path(b)); err != nil {
			k.log.Warn("cannot remove an old backup", "file", b.Name, "error", err)
			continue
		}
		k.log.Info("removed an old backup", "file", b.Name)
	}
}

// Delete removes a backup.
func (k *Keeper) Delete(name string) error {
	k.making.Lock()
	defer k.making.Unlock()
	b, err := k.Get(name)
	if err != nil {
		return err
	}
	if err := os.Remove(k.Path(b)); err != nil {
		return fmt.Errorf("backups: %w", err)
	}
	k.log.Info("deleted a backup", "file", b.Name)
	return nil
}

// Check reads a backup through and says what it holds, or why it cannot be
// put back (store.CheckBackup).
func (k *Keeper) Check(ctx context.Context, b Backup) (store.BackupFacts, error) {
	return store.CheckBackup(ctx, k.Path(b), k.box)
}

// Add takes a file as a backup, once it has read it through. from is the
// name that the file had, whose time it keeps.
func (k *Keeper) Add(ctx context.Context, r io.Reader, from string) (Backup, error) {
	if err := os.MkdirAll(k.dir, 0o700); err != nil {
		return Backup{}, fmt.Errorf("backups: %w", err)
	}
	f, err := os.CreateTemp(k.dir, ".upload-*") // readable by its owner only
	if err != nil {
		return Backup{}, room(err)
	}
	defer os.Remove(f.Name())
	n, err := io.Copy(f, io.LimitReader(r, MaxUpload+1))
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	switch {
	case err != nil:
		return Backup{}, room(err)
	case n > MaxUpload:
		return Backup{}, ErrTooLarge
	}
	if _, err := store.CheckBackup(ctx, f.Name(), k.box); err != nil {
		return Backup{}, err
	}
	at := k.now()
	if t, err := time.Parse(stampLayout, stamp.FindString(from)); err == nil && t.Before(at) {
		at = t
	}
	k.making.Lock()
	defer k.making.Unlock()
	dest, err := k.newName(Uploaded, at)
	if err != nil {
		return Backup{}, err
	}
	if err := os.Rename(f.Name(), dest); err != nil {
		return Backup{}, fmt.Errorf("backups: %w", err)
	}
	b, err := k.Get(filepath.Base(dest))
	if err == nil {
		k.log.Info("a backup was uploaded", "file", b.Name, "bytes", b.Size)
	}
	return b, err
}

// Restore checks a backup and has it take the database's place, for which
// the server stops and starts again. Before that, it makes a backup of the
// database as it is.
func (k *Keeper) Restore(ctx context.Context, b Backup) error {
	if k.restart == nil {
		return ErrNoRestart
	}
	if _, err := k.Check(ctx, b); err != nil {
		return err
	}
	// The one being put back is not among those that go.
	if _, err := k.make(ctx, BeforeRestore, 0); err != nil {
		return err
	}
	if err := store.StageRestore(ctx, k.Path(b), k.path); err != nil {
		return room(err)
	}
	k.prune(BeforeRestore, keepBeforeRestore)
	k.log.Info("a backup takes the database's place; the server starts again", "file", b.Name)
	k.restart()
	return nil
}

// room makes an error that says that the disk is full ErrNoRoom.
func room(err error) error {
	if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) || errors.Is(err, sqlite3.FULL) {
		return fmt.Errorf("%w: %w", ErrNoRoom, err)
	}
	return fmt.Errorf("backups: %w", err)
}
