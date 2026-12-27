// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"overscan.gureet.ca/internal/secrets"
)

// A backup is put back in two steps (D198). StageRestore writes a copy of it
// beside the database while the server runs, and OpenRestored, as the server
// starts again, puts that in the database's place. The database that was
// there stays beside it until the restored one has opened, and comes back if
// it does not.

var (
	// ErrNotBackup is returned for a file that is not a copy of Overscan's
	// database, or a damaged one.
	ErrNotBackup = errors.New("store: not a copy of Overscan's database")
	// ErrNewerBackup is returned for a copy that a newer version made.
	ErrNewerBackup = errors.New("store: a copy that a newer version made")
)

// BackupFacts are what a copy of the database holds.
type BackupFacts struct {
	Schema   int
	Sources  int
	Accounts int
	Devices  int // that were let in
	// Sealed counts the sources whose addresses were sealed with another
	// key file than this server's, which cannot read them.
	Sealed int
}

// Endings of the files beside the database while a backup is put back.
const (
	stagedSuffix   = ".restore"  // the copy that takes the database's place at the next start
	partSuffix     = ".part"     // after stagedSuffix, while it is written
	replacedSuffix = ".replaced" // the database that a copy took the place of
)

// openCopy opens a copy of the database that nothing writes to, so that no
// journal or lock file is made beside it.
func openCopy(path string) (*sql.DB, error) {
	return sql.Open("sqlite3", fileAddress(path, url.Values{"mode": {"ro"}, "immutable": {"1"}}))
}

// BackupSchema returns the schema version of the copy at path.
func BackupSchema(ctx context.Context, path string) (int, error) {
	db, err := openCopy(path)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	var v int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v); err != nil {
		return 0, fmt.Errorf("%w: %w", ErrNotBackup, err)
	}
	return v, nil
}

// CheckBackup reads the copy of the database at path through, and says what
// it holds. It returns ErrNotBackup for any other file and for a damaged
// copy, and ErrNewerBackup for a copy whose schema this build does not know.
// box is this server's key.
func CheckBackup(ctx context.Context, path string, box *secrets.Box) (BackupFacts, error) {
	return checkBackup(ctx, path, box, migrations)
}

func checkBackup(ctx context.Context, path string, box *secrets.Box, ms []migration) (BackupFacts, error) {
	var f BackupFacts
	not := func(format string, args ...any) (BackupFacts, error) {
		if err := ctx.Err(); err != nil {
			return f, err
		}
		return f, fmt.Errorf("%w: "+format, append([]any{ErrNotBackup}, args...)...)
	}
	if _, err := os.Stat(path); err != nil {
		return f, fmt.Errorf("store: check a backup: %w", err)
	}
	db, err := openCopy(path)
	if err != nil {
		return f, fmt.Errorf("store: check a backup: %w", err)
	}
	defer db.Close()
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&f.Schema); err != nil {
		return not("%w", err)
	}
	var state string
	if err := db.QueryRowContext(ctx, "PRAGMA quick_check(1)").Scan(&state); err != nil {
		return not("%w", err)
	}
	if state != "ok" {
		return not("it is damaged: %s", state)
	}
	have, err := schemaObjects(ctx, db)
	if err != nil {
		return not("%w", err)
	}
	if f.Schema < 1 || !have["table accounts"] {
		return not("it has none of Overscan's tables")
	}
	if latest := ms[len(ms)-1].version; f.Schema > latest {
		return f, fmt.Errorf("%w: schema %d, and this build knows up to %d", ErrNewerBackup, f.Schema, latest)
	}
	// Each version of the schema holds the same tables, indexes and
	// triggers wherever it was made. Another is not Overscan's, and could
	// fail in ways that no test covers.
	want, err := schemaOf(ctx, ms[:f.Schema])
	if err != nil {
		return f, fmt.Errorf("store: check a backup: %w", err)
	}
	for o := range want {
		if !have[o] {
			return not("the %s is missing", o)
		}
	}
	for o := range have {
		if !want[o] {
			return not("the %s is not Overscan's", o)
		}
	}

	for _, n := range []struct {
		table, query string
		to           *int
	}{
		{"sources", "SELECT count(*) FROM sources", &f.Sources},
		{"accounts", "SELECT count(*) FROM accounts", &f.Accounts},
		{"devices", "SELECT count(*) FROM devices WHERE state = 'approved'", &f.Devices},
	} {
		if !have["table "+n.table] {
			continue // the copy is older than the table
		}
		if err := db.QueryRowContext(ctx, n.query).Scan(n.to); err != nil {
			return not("%w", err)
		}
	}
	if box != nil && have["table source_secrets"] {
		// A sealed value starts with a version byte and its key's ID.
		err := db.QueryRowContext(ctx, "SELECT count(*) FROM source_secrets WHERE substr(secret, 2, ?) <> ?",
			len(box.KeyID()), box.KeyID()).Scan(&f.Sealed)
		if err != nil {
			return not("%w", err)
		}
	}
	return f, nil
}

// schemaObjects lists a database's tables, indexes, views and triggers, but
// SQLite's own, as "table sources".
func schemaObjects(ctx context.Context, db *sql.DB) (map[string]bool, error) {
	rows, err := db.QueryContext(ctx, `SELECT type || ' ' || name FROM sqlite_schema WHERE name NOT LIKE 'sqlite\_%' ESCAPE '\'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var o string
		if err := rows.Scan(&o); err != nil {
			return nil, err
		}
		out[o] = true
	}
	return out, rows.Err()
}

// schemaOf lists what a new database has once ms were applied to it.
func schemaOf(ctx context.Context, ms []migration) (map[string]bool, error) {
	db, err := openDB("file::memory:?_pragma=foreign_keys(on)")
	if err != nil {
		return nil, err
	}
	defer db.Close()
	// Every connection to :memory: is a database of its own.
	db.SetMaxOpenConns(1)
	for _, m := range ms {
		if _, err := db.ExecContext(ctx, m.sql); err != nil {
			return nil, fmt.Errorf("migration %s: %w", m.name, err)
		}
	}
	return schemaObjects(ctx, db)
}

// StageRestore writes a copy of the backup beside the database at path, for
// OpenRestored to put in its place when the server starts again. The copy
// has no administrator's sessions: one that ended since the backup was made
// must not begin again.
func StageRestore(ctx context.Context, backup, path string) (err error) {
	fail := func(err error) error { return fmt.Errorf("store: stage a restore: %w", err) }
	part := path + stagedSuffix + partSuffix
	if err := os.Remove(part); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fail(err)
	}
	if err := copyFile(ctx, backup, part); err != nil {
		return fail(errors.Join(err, removeDatabase(part)))
	}
	if err := endSessions(ctx, part); err != nil {
		return fail(errors.Join(err, removeDatabase(part)))
	}
	if err := os.Rename(part, path+stagedSuffix); err != nil {
		return fail(errors.Join(err, removeDatabase(part)))
	}
	if err := syncFolder(filepath.Dir(path)); err != nil {
		return fail(err)
	}
	return nil
}

// endSessions deletes the administrator's sessions from the copy at path,
// and leaves it in one file.
func endSessions(ctx context.Context, path string) error {
	db, err := sql.Open("sqlite3", dataSourceName(path))
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var mode string
	if err := db.QueryRowContext(ctx, "PRAGMA journal_mode = delete").Scan(&mode); err != nil {
		return err
	}
	if mode != "delete" {
		return fmt.Errorf("the copy stays in %s mode", mode)
	}
	have, err := schemaObjects(ctx, db)
	if err != nil {
		return err
	}
	if have["table admin_sessions"] {
		if _, err := db.ExecContext(ctx, "DELETE FROM admin_sessions"); err != nil {
			return err
		}
	}
	return db.Close()
}

// copyFile copies the file at from to a new one at to, readable by its owner
// only, and has it on disk before it returns.
func copyFile(ctx context.Context, from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, contextReader{ctx, in})
	if err == nil {
		err = out.Sync()
	}
	return errors.Join(err, out.Close())
}

// contextReader stops reading once its context is done.
type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (c contextReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// syncFolder has a folder's names on disk, where the system can.
func syncFolder(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	_ = d.Sync() // some file systems refuse it for a folder
	return nil
}

// databaseFiles are the endings of a database's files: itself, its
// write-ahead log with the log's index, and a journal.
var databaseFiles = []string{"", "-wal", "-shm", "-journal"}

// removeDatabase removes a database's files, those that are there.
func removeDatabase(path string) error {
	var errs []error
	for _, end := range databaseFiles {
		if err := os.Remove(path + end); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// moveDatabase gives a database another name, with all its files. A server
// that stopped as it should has left only the database's own, which goes
// last: a move that was cut short is made again.
func moveDatabase(from, to string) error {
	if err := removeDatabase(to); err != nil {
		return err
	}
	for i := len(databaseFiles) - 1; i >= 0; i-- {
		if err := os.Rename(from+databaseFiles[i], to+databaseFiles[i]); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// Restored says what came of a backup that waited to be put back as the
// server started.
type Restored struct {
	Err error // why the database stayed as it was; nil if the backup took its place
}

// OpenRestored is Open for a server that starts: it first puts a backup that
// StageRestore left beside the database in the database's place. If the
// backup then cannot be opened, the database that was there comes back and
// is opened. Restored is nil when no backup waited. Only the server calls it:
// a command must not take the database from a server that runs.
func OpenRestored(ctx context.Context, path string, log *slog.Logger) (*Store, *Restored, error) {
	return openRestored(ctx, path, log, migrations)
}

func openRestored(ctx context.Context, path string, log *slog.Logger, ms []migration) (*Store, *Restored, error) {
	staged, replaced := path+stagedSuffix, path+replacedSuffix
	_ = removeDatabase(staged + partSuffix) // of a server that was cut while it wrote one
	if !exists(staged) && !exists(replaced) {
		s, err := open(ctx, path, log, ms)
		return s, nil, err
	}
	failed := func(err error) (*Store, *Restored, error) {
		return nil, nil, fmt.Errorf("store: put a backup back: %w", err)
	}
	if exists(staged) {
		// With both beside it, the server was cut between the two steps
		// below: the database has moved out already, or not entirely.
		if exists(path) {
			if err := moveDatabase(path, replaced); err != nil {
				return failed(err)
			}
		}
		if err := removeDatabase(path); err != nil {
			return failed(err)
		}
		if err := os.Rename(staged, path); err != nil {
			return failed(err)
		}
		if err := syncFolder(filepath.Dir(path)); err != nil {
			return failed(err)
		}
	}
	if !exists(path) {
		// The server was cut as the database came back, below.
		if err := moveDatabase(replaced, path); err != nil {
			return failed(err)
		}
	}
	s, err := open(ctx, path, log, ms)
	if err == nil {
		if rerr := removeDatabase(replaced); rerr != nil {
			log.Warn("cannot remove the database that a backup took the place of", "path", replaced, "error", rerr)
		}
		log.Info("a backup took the database's place", "path", path)
		return s, &Restored{}, nil
	}
	if !exists(replaced) {
		return nil, nil, err
	}
	log.Error("the backup cannot be opened, so the database that was there comes back", "error", err)
	if merr := moveDatabase(replaced, path); merr != nil {
		return failed(errors.Join(err, merr))
	}
	s, oerr := open(ctx, path, log, ms)
	if oerr != nil {
		return nil, nil, oerr
	}
	return s, &Restored{Err: errors.New(strings.TrimPrefix(err.Error(), "store: "))}, nil
}
