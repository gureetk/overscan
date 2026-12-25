// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"testing"
	"time"

	"overscan.gureet.ca/internal/secrets"
)

// oldOwnChannel makes, with SQL alone, as schemas 56 and 57 hold them, a
// channel of the household's own named Films, which plays Quiet Harbour and
// then Coastline's first season, with its first programme laid out at at,
// and returns the titles' IDs by name.
func oldOwnChannel(t *testing.T, s *Store, at time.Time) map[string]int64 {
	t.Helper()
	var titles map[string]int64
	withLaterColumns(t, s, func() { titles, _, _, _ = ownLibrary(t, s) })
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO sources (name, type, max_connections) VALUES ('overscan', 'own', 0)`, nil},
		{`INSERT INTO own_channels (id, name, logo, number, profile, frame_rate, position, created_at, changed_at)
			VALUES (1, 'Films', 'http://logos.example/films.png', 701, 'h264-720p', '25', 1, ?, ?)`,
			[]any{formatTime(at), formatTime(at)}},
		{`INSERT INTO own_channel_picks (channel_id, position, kind, title_id, season) VALUES (1, 1, 'film', ?, NULL), (1, 2, 'season', ?, 1)`,
			[]any{titles["Quiet Harbour"], titles["Coastline"]}},
		{`INSERT INTO own_programmes (channel_id, start, stop, title_id, episode_id, item, name) VALUES (1, ?, ?, ?, 0, 0, 'Quiet Harbour')`,
			[]any{at.UnixMilli(), at.Add(90 * time.Minute).UnixMilli(), titles["Quiet Harbour"]}},
	} {
		if _, err := s.db.Exec(q.sql, q.args...); err != nil {
			t.Fatalf("%s: %v", q.sql, err)
		}
	}
	return titles
}

// checkOldOwnChannel checks that the channel that oldOwnChannel made is as
// it was after an upgrade.
func checkOldOwnChannel(t *testing.T, s *Store, titles map[string]int64, at time.Time) {
	t.Helper()
	ctx := context.Background()
	c, err := s.OwnChannel(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if c.Name != "Films" || c.Logo != "http://logos.example/films.png" || c.Number != 701 || c.Profile != "h264-720p" ||
		c.Rate != OwnRate25 || !c.CreatedAt.Equal(at) || !c.ChangedAt.Equal(at) || c.PickCount != 2 {
		t.Errorf("the channel after the upgrade: %+v", c)
	}
	if len(c.Picks) != 2 || c.Picks[0].Kind != PickFilm || c.Picks[0].TitleID != titles["Quiet Harbour"] ||
		c.Picks[1].Kind != PickSeason || c.Picks[1].TitleID != titles["Coastline"] || c.Picks[1].Season != 1 {
		t.Errorf("its picks after the upgrade: %+v", c.Picks)
	}
	progs, err := s.OwnProgrammes(ctx, 1, at, at.Add(time.Hour))
	if err != nil || len(progs) != 1 || !progs[0].Start.Equal(at) || !progs[0].Stop.Equal(at.Add(90*time.Minute)) ||
		progs[0].TitleID != titles["Quiet Harbour"] || progs[0].Name != "Quiet Harbour" || progs[0].Item != 0 {
		t.Errorf("its schedule after the upgrade: %+v, %v", progs, err)
	}
}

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
	at := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	titles := oldOwnChannel(t, old, at)
	old.Close()

	s := openTest(t, path)
	if v, _ := s.SchemaVersion(ctx); v < 57 {
		t.Fatalf("the upgraded schema: %d", v)
	}
	checkOldOwnChannel(t, s, titles, at)
	if v, err := s.OwnLaidWith(ctx, 1); v != "" || err != nil {
		t.Errorf("what it could play after the upgrade: %q, %v", v, err)
	}
}
