// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/secrets"
)

// backedUp makes a database with a source, a device and an administrator who
// is signed in, and a copy of it, and returns both with the source's store.
func backedUp(t *testing.T) (s *Store, path, copied string, box *secrets.Box) {
	t.Helper()
	ctx := context.Background()
	path = newPath(t)
	s = openTest(t, path)
	box = secrets.NewRandomBox()
	s.UseKey(box)
	addSources(t, s, testSource("main", 1, NumbersPlaylist))
	if _, err := s.db.Exec(`INSERT INTO devices (mac, state, account_id) VALUES ('00:1A:79:00:00:01', 'approved', 1), ('00:1A:79:00:00:02', 'pending', NULL)`); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAdminPassword(ctx, "admin", "hash", time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateAdminSession(ctx, HashSecret("token"), "csrf", "", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	copied = filepath.Join(t.TempDir(), "copy.db")
	if _, err := Backup(ctx, path, copied); err != nil {
		t.Fatal(err)
	}
	return s, path, copied, box
}

func TestCheckBackup(t *testing.T) {
	ctx := context.Background()
	_, _, copied, box := backedUp(t)
	f, err := CheckBackup(ctx, copied, box)
	if want := (BackupFacts{Schema: len(migrations), Sources: 1, Accounts: 1, Devices: 1}); err != nil || f != want {
		t.Errorf("checked %+v, %v; want %+v", f, err, want)
	}
	if f, err := CheckBackup(ctx, copied, secrets.NewRandomBox()); err != nil || f.Sealed != 1 {
		t.Errorf("with another key: %+v, %v", f, err)
	}
	if names := dirNames(t, filepath.Dir(copied)); !slices.Equal(names, []string{"copy.db"}) {
		t.Errorf("checking left %v", names)
	}
	if v, err := BackupSchema(ctx, copied); err != nil || v != len(migrations) {
		t.Errorf("schema %d, %v", v, err)
	}

	// Copies of every schema that a release had are Overscan's.
	dir := t.TempDir()
	for _, n := range []int{1, 30, 43, 52, len(migrations) - 1} {
		path := filepath.Join(dir, fmt.Sprintf("schema%d.db", n))
		oldSchema(t, path, n)
		if f, err := CheckBackup(ctx, path, box); err != nil || f.Schema != n {
			t.Errorf("schema %d: %+v, %v", n, f, err)
		}
	}

	change := func(name, sql string) string {
		path := filepath.Join(dir, name)
		if err := copyFile(ctx, copied, path); err != nil {
			t.Fatal(err)
		}
		execOn(t, path, sql)
		return path
	}
	text := filepath.Join(dir, "text.db")
	if err := os.WriteFile(text, []byte(strings.Repeat("not a database\n", 500)), 0o600); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(dir, "empty.db")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cut := filepath.Join(dir, "cut.db")
	data, err := os.ReadFile(copied)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cut, data[:len(data)/2], 0o600); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "other.db")
	execOn(t, other, "CREATE TABLE notes (id INTEGER PRIMARY KEY); PRAGMA user_version = 12")
	for _, c := range []struct {
		name, path string
		want       error
	}{
		{"text", text, ErrNotBackup},
		{"an empty file", empty, ErrNotBackup},
		{"half a copy", cut, ErrNotBackup},
		{"another program's database", other, ErrNotBackup},
		{"one with a table less", change("less.db", "DROP TABLE capture_log"), ErrNotBackup},
		{"one with a trigger more", change("more.db", "CREATE TRIGGER more AFTER INSERT ON sources BEGIN DELETE FROM accounts; END"), ErrNotBackup},
		{"a newer version's", change("newer.db", fmt.Sprintf("PRAGMA user_version = %d", len(migrations)+1)), ErrNewerBackup},
		{"none", filepath.Join(dir, "none.db"), os.ErrNotExist},
	} {
		if _, err := CheckBackup(ctx, c.path, box); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}
}

func oldSchema(t *testing.T, path string, n int) {
	t.Helper()
	old, err := open(context.Background(), path, quiet(), migrations[:n])
	if err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
}

func execOn(t *testing.T, path, statements string) {
	t.Helper()
	db, err := sql.Open("sqlite3", fileAddress(path, nil))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(statements); err != nil {
		t.Fatal(err)
	}
}

func accountName(t *testing.T, s *Store) string {
	t.Helper()
	a, err := s.Account(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	return a.Name
}

func TestRestore(t *testing.T) {
	ctx := context.Background()
	s, path, copied, _ := backedUp(t)
	was := accountName(t, s)
	if _, err := s.db.Exec("UPDATE accounts SET name = 'Since' WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	if err := StageRestore(ctx, copied, path); err != nil {
		t.Fatal(err)
	}
	// The database serves on until the server starts again.
	if got := accountName(t, s); got != "Since" {
		t.Errorf("staging changed the database: %q", got)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s, res, err := OpenRestored(ctx, path, quiet())
	if err != nil {
		t.Fatal(err)
	}
	if res == nil || res.Err != nil || accountName(t, s) != was {
		t.Errorf("restored %+v, with the account %q, want %q", res, accountName(t, s), was)
	}
	var n int
	if err := s.db.QueryRow("SELECT count(*) FROM admin_sessions").Scan(&n); err != nil || n != 0 {
		t.Errorf("%d of the backup's sessions go on, %v", n, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if names := dirNames(t, filepath.Dir(path)); !slices.Equal(names, []string{FileName}) {
		t.Errorf("a restore left %v", names)
	}

	// The next start finds nothing to put back.
	s, res, err = OpenRestored(ctx, path, quiet())
	if err != nil || res != nil {
		t.Errorf("the next start: %+v, %v", res, err)
	}
	s.Close()
}

func TestRestoreOfAnOlderSchema(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path, old := filepath.Join(dir, FileName), filepath.Join(t.TempDir(), "old.db")
	oldDatabase(t, old, 41)
	openTest(t, path).Close()
	if err := StageRestore(ctx, old, path); err != nil {
		t.Fatal(err)
	}
	s, res, err := OpenRestored(ctx, path, quiet())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if v, _ := s.SchemaVersion(ctx); res == nil || res.Err != nil || v != len(migrations) || accountName(t, s) != "Kept" {
		t.Errorf("restored %+v, schema %d, account %q", res, v, accountName(t, s))
	}
}

// TestRestoreThatFails puts back a copy that passed no check: the database
// that was there comes back.
func TestRestoreThatFails(t *testing.T) {
	ctx := context.Background()
	s, path, copied, _ := backedUp(t)
	if _, err := s.db.Exec("UPDATE accounts SET name = 'Since' WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	execOn(t, copied, "PRAGMA user_version = 999")
	if err := StageRestore(ctx, copied, path); err != nil {
		t.Fatal(err)
	}
	s, res, err := OpenRestored(ctx, path, quiet())
	if err != nil {
		t.Fatal(err)
	}
	if res == nil || res.Err == nil || !strings.Contains(res.Err.Error(), "999") || accountName(t, s) != "Since" {
		t.Errorf("restored %+v, account %q", res, accountName(t, s))
	}
	s.Close()
	if names := dirNames(t, filepath.Dir(path)); !slices.Equal(names, []string{FileName}) {
		t.Errorf("a failed restore left %v", names)
	}
}

// TestRestoreCutShort starts the server with the files that a power cut can
// leave at each step.
func TestRestoreCutShort(t *testing.T) {
	ctx := context.Background()
	s, path, copied, _ := backedUp(t)
	if _, err := s.db.Exec("UPDATE accounts SET name = 'Since' WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	bad := filepath.Join(t.TempDir(), "bad.db")
	if err := copyFile(ctx, copied, bad); err != nil {
		t.Fatal(err)
	}
	execOn(t, bad, "PRAGMA user_version = 999")

	for _, c := range []struct {
		name  string
		files map[string]string // by their endings, what they are copies of
		want  string
	}{
		{"as the copy was written", map[string]string{"": path, ".restore.part": copied}, "Since"},
		{"before the database moved out", map[string]string{"": path, ".restore": copied}, "Household"},
		{"before the copy moved in", map[string]string{".replaced": path, ".restore": copied}, "Household"},
		{"before the copy was opened", map[string]string{"": copied, ".replaced": path}, "Household"},
		{"before a bad copy was opened", map[string]string{"": bad, ".replaced": path}, "Since"},
		{"as the database came back", map[string]string{".replaced": path}, "Since"},
	} {
		t.Run(c.name, func(t *testing.T) {
			at := filepath.Join(t.TempDir(), FileName)
			for end, from := range c.files {
				if err := copyFile(ctx, from, at+end); err != nil {
					t.Fatal(err)
				}
			}
			s, _, err := OpenRestored(ctx, at, quiet())
			if err != nil {
				t.Fatal(err)
			}
			if got := accountName(t, s); got != c.want {
				t.Errorf("opened the database of %q, want %q", got, c.want)
			}
			s.Close()
			if names := dirNames(t, filepath.Dir(at)); !slices.Equal(names, []string{FileName}) {
				t.Errorf("left %v", names)
			}
		})
	}
}
