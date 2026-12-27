// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"testing"
	"time"
)

// TestMigration0068AccountUse upgrades a database of schema 67 with an
// account that has a login and a playlist, and checks that they stay as they
// are, that no use of them is known yet, and that uses are noted, each once
// in a while (D190).
func TestMigration0068AccountUse(t *testing.T) {
	ctx := context.Background()
	path := newPath(t)
	old, err := open(ctx, path, quiet(), migrations[:67])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.db.Exec(`
		INSERT INTO accounts (id, name, lineup_id, username, password_hash, max_streams, output_xtream)
			VALUES (2, 'Upstairs', 1, 'upstairs', 'a hash', 2, 1);`); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s := openTest(t, path)
	get := func() Account {
		t.Helper()
		a, err := s.Account(ctx, 2)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	a := get()
	if a.Name != "Upstairs" || a.Username != "upstairs" || a.PasswordHash != "a hash" || a.MaxStreams != 2 || !a.Outputs.Xtream {
		t.Errorf("the account after the upgrade: %+v", a)
	}
	if !a.LoginUsed.IsZero() || !a.LinksUsed.IsZero() {
		t.Errorf("uses before any: %v, %v", a.LoginUsed, a.LinksUsed)
	}
	first := time.Date(2026, 12, 27, 18, 0, 0, 0, time.UTC)
	note := func(links bool, at time.Time) {
		t.Helper()
		if err := s.NoteAccountUse(ctx, get(), links, at); err != nil {
			t.Fatal(err)
		}
	}
	note(false, first)
	note(false, first.Add(5*time.Minute)) // too soon after to be worth a write
	if a := get(); !a.LoginUsed.Equal(first) || !a.LinksUsed.IsZero() {
		t.Errorf("after the login's use: %v, %v", a.LoginUsed, a.LinksUsed)
	}
	note(true, first.Add(time.Hour))
	note(false, first.Add(2*time.Hour))
	if a := get(); !a.LoginUsed.Equal(first.Add(2*time.Hour)) || !a.LinksUsed.Equal(first.Add(time.Hour)) {
		t.Errorf("after more uses: %v, %v", a.LoginUsed, a.LinksUsed)
	}
}
