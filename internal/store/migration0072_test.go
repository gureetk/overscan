// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"testing"

	"overscan.gureet.ca/internal/secrets"
	"overscan.gureet.ca/internal/source"
)

// TestMigration0072FirstSteps upgrades databases of schema 71: one with a
// source or a device is past the first steps, and one with neither is new
// (D200).
func TestMigration0072FirstSteps(t *testing.T) {
	ctx := context.Background()
	for name, fill := range map[string]func(*Store) error{
		"nothing": func(*Store) error { return nil },
		"a source": func(s *Store) error {
			_, err := s.AddSource(ctx, source.Settings{Name: "main", URL: "http://provider.example/main.m3u"})
			return err
		},
		"a device": func(s *Store) error {
			_, err := s.db.Exec(`INSERT INTO devices (mac) VALUES ('00:1A:79:00:00:01')`)
			return err
		},
	} {
		path := newPath(t)
		old, err := open(ctx, path, quiet(), migrations[:71])
		if err != nil {
			t.Fatal(err)
		}
		old.UseKey(secrets.NewRandomBox())
		if err := fill(old); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		old.Close()
		s := openTest(t, path)
		if first, err := s.FirstSteps(ctx); err != nil || first != (name == "nothing") {
			t.Errorf("with %s, the first steps show: %v, %v", name, first, err)
		}
		if err := s.EndFirstSteps(ctx); err != nil {
			t.Fatal(err)
		}
		if first, err := s.FirstSteps(ctx); err != nil || first {
			t.Errorf("with %s, once done they show: %v, %v", name, first, err)
		}
	}
}
