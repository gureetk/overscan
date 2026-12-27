// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
)

// Settings of the backups that the server makes by itself (D198).
const (
	// settingBackupEvery is BackupNightly or BackupWeekly; BackupNever until
	// it is set.
	settingBackupEvery = "backup_every"
	// settingBackupKeep is how many of them are kept; DefaultBackupKeep
	// until it is set.
	settingBackupKeep = "backup_keep"
)

// How often the server backs the database up by itself.
const (
	BackupNever   = "never"
	BackupNightly = "night"
	BackupWeekly  = "week"
)

// How many of the backups that it makes by itself the server keeps.
const (
	DefaultBackupKeep = 7
	MaxBackupKeep     = 100
)

// BackupSchedule says when the server backs the database up by itself, and
// how many of those backups it keeps.
type BackupSchedule struct {
	Every string
	Keep  int
}

// BackupSchedule returns the schedule of the server's own backups.
func (s *Store) BackupSchedule(ctx context.Context) (BackupSchedule, error) {
	b := BackupSchedule{Every: BackupNever, Keep: DefaultBackupKeep}
	every, _, err := s.setting(ctx, settingBackupEvery)
	if err != nil {
		return b, err
	}
	if every == BackupNightly || every == BackupWeekly {
		b.Every = every
	}
	keep, _, err := s.setting(ctx, settingBackupKeep)
	if n, perr := strconv.Atoi(keep); perr == nil && n >= 1 && n <= MaxBackupKeep {
		b.Keep = n
	}
	return b, err
}

// SetBackupSchedule sets the schedule of the server's own backups.
func (s *Store) SetBackupSchedule(ctx context.Context, b BackupSchedule) error {
	if b.Every != BackupNever && b.Every != BackupNightly && b.Every != BackupWeekly {
		return fmt.Errorf("store: backups: %q is not one of the schedules", b.Every)
	}
	if b.Keep < 1 || b.Keep > MaxBackupKeep {
		return fmt.Errorf("store: backups: %d to keep is not between 1 and %d", b.Keep, MaxBackupKeep)
	}
	if err := s.setSetting(ctx, settingBackupEvery, b.Every); err != nil {
		return err
	}
	return s.setSetting(ctx, settingBackupKeep, strconv.Itoa(b.Keep))
}

// Backup copies the database at path to dest, a new file readable by its
// owner only, and returns the copy's schema version. The copy is a
// consistent snapshot, which a running server may go on writing to
// meanwhile, compacted as VACUUM compacts. The database is not migrated:
// the copy has the schema that the database has.
func Backup(ctx context.Context, path, dest string) (int, error) {
	fail := func(err error) (int, error) { return 0, fmt.Errorf("store: back up %s: %w", path, err) }
	if _, err := os.Stat(path); err != nil {
		return fail(err)
	}
	// VACUUM INTO writes into a file that does not exist or is empty; one
	// made here first has the right mode.
	f, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		return fail(err)
	}
	version, err := vacuumInto(ctx, path, dest)
	if err != nil {
		return fail(errors.Join(err, os.Remove(dest)))
	}
	return version, nil
}

func vacuumInto(ctx context.Context, path, dest string) (int, error) {
	db, err := sql.Open("sqlite3", dataSourceName(path))
	if err != nil {
		return 0, err
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, "VACUUM INTO ?", dest); err != nil {
		return 0, err
	}
	// The copy's own version, which a server starting meanwhile could have
	// changed in the database.
	copied, err := sql.Open("sqlite3", fileAddress(dest, url.Values{"mode": {"ro"}}))
	if err != nil {
		return 0, err
	}
	defer copied.Close()
	var version int
	err = copied.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version)
	return version, err
}
