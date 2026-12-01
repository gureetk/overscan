// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"reflect"
	"testing"
	"time"

	"overscan.gureet.ca/internal/secrets"
)

// TestMigration0057OwnLaid upgrades a database of schema 56 with a channel
// of the household's own, what it plays and its schedule, and checks that
// they stay as they were, with what the channel could play not known yet,
// so that the first layout after the upgrade lays nothing out again
// (D115, D162).
func TestMigration0057OwnLaid(t *testing.T) {
	ctx := context.Background()
	path := newPath(t)
	old, err := open(ctx, path, quiet(), migrations[:56])
	if err != nil {
		t.Fatal(err)
	}
	if v, err := old.SchemaVersion(ctx); err != nil || v != 56 {
		t.Fatalf("the old database's schema: %d, %v", v, err)
	}
	old.UseKey(secrets.NewRandomBox())
	titles, _, _, _ := ownLibrary(t, old)
	at := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	id, err := old.AddOwnChannel(ctx, OwnChannel{Name: "Films", Number: 701, Profile: "h264-720p", Rate: OwnRate25}, at)
	if err != nil {
		t.Fatal(err)
	}
	if err := old.SetOwnPicks(ctx, id, []OwnPick{{Kind: PickFilm, TitleID: titles["Quiet Harbour"]},
		{Kind: PickSeason, TitleID: titles["Coastline"], Season: 1}}, at); err != nil {
		t.Fatal(err)
	}
	if err := old.AddOwnProgrammes(ctx, id, []OwnProgramme{
		{Start: at, Stop: at.Add(90 * time.Minute), TitleID: titles["Quiet Harbour"], Name: "Quiet Harbour"},
	}); err != nil {
		t.Fatal(err)
	}
	before, err := old.OwnChannel(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	progs, err := old.OwnProgrammes(ctx, id, at, at.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	old.Close()

	s := openTest(t, path)
	if v, _ := s.SchemaVersion(ctx); v < 57 {
		t.Fatalf("the upgraded schema: %d", v)
	}
	after, err := s.OwnChannel(ctx, id)
	if err != nil || !reflect.DeepEqual(after, before) {
		t.Errorf("the channel changed:\n%+v\n%+v, %v", after, before, err)
	}
	if got, err := s.OwnProgrammes(ctx, id, at, at.Add(time.Hour)); err != nil || !reflect.DeepEqual(got, progs) {
		t.Errorf("its schedule changed: %+v, %v", got, err)
	}
	if v, err := s.OwnLaidWith(ctx, id); v != "" || err != nil {
		t.Errorf("what it could play after the upgrade: %q, %v", v, err)
	}
}
