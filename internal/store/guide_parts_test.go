// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestEachLineupProgrammeInParts checks that a lineup's programmes come in
// full and in order when they take several reads, from the source's guide
// and from a guide of the household's own, and that no query is open while
// they are handed on, since what takes them may be a player that has
// stopped reading.
func TestEachLineupProgrammeInParts(t *testing.T) {
	s, src, _ := lineupSetup(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 4, 6, 0, 0, 0, time.UTC)
	var names []string
	for i := range 2*programmeChannels + 7 {
		names = append(names, fmt.Sprintf("Channel %03d/News", i))
	}
	apply(t, s, src, at, grouped(names...))
	list, err := s.LineupChannels(ctx, DefaultLineupID)
	if err != nil {
		t.Fatal(err)
	}
	// Every third channel has the source's guide, every third one of the
	// household's own, and the rest none.
	nine, ten := at.Add(3*time.Hour), at.Add(4*time.Hour)
	var own, added []LineupChannel
	var ids []int64
	for i, c := range list {
		ids = append(ids, c.EntryID)
		switch i % 3 {
		case 0:
			own = append(own, c)
		case 1:
			added = append(added, c)
		}
	}
	slices.Sort(ids)
	var channels []int64
	for _, c := range own {
		channels = append(channels, c.ChannelID)
	}
	writeGuide(t, s, src, at, 0, channels, nine, ten)
	g, err := s.AddGuide(ctx, GuideSettings{Name: "extra", Address: "http://guide.example/"}, at)
	if err != nil {
		t.Fatal(err)
	}
	readGuide(t, s, g, at, 24*time.Hour, []GuideListing{{XMLTVID: "extra.example", Names: []string{"Extra"}}}, []string{"extra.example"},
		func(ids map[string]int64) []GuideMatch {
			var ms []GuideMatch
			for _, c := range added {
				ms = append(ms, GuideMatch{ChannelID: c.ChannelID, GuideChannelID: ids["extra.example"]})
			}
			return ms
		}, nine, ten)

	want := map[int64][]string{}
	for _, c := range own {
		want[c.EntryID] = []string{"On at 09:00", "On at 10:00"}
	}
	for _, c := range added {
		want[c.EntryID] = []string{"extra.example at 09:00", "extra.example at 10:00"}
	}
	from, to := at, at.Add(24*time.Hour)
	got := map[int64][]string{}
	last := int64(0)
	if err := s.EachLineupProgramme(ctx, DefaultLineupID, from, to, func(entry int64, p Programme) error {
		if open := s.db.Stats().InUse; open != 0 {
			t.Fatalf("%d connections are held while a programme is handed on", open)
		}
		if entry != last && len(got[entry]) > 0 {
			t.Errorf("entry %d's programmes came apart", entry)
		}
		last = entry
		got[entry] = append(got[entry], p.Title)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v\nwant %v", got, want)
	}

	// However little a read may give, it gives one channel's programmes in
	// full, and the reads together give them all.
	for _, limit := range []int{1, 3 * programmeOverhead, 1 << 20} {
		got := map[int64][]string{}
		for rest := ids; len(rest) > 0; {
			ps, n, err := s.programmesOfSome(ctx, DefaultLineupID, rest, from, to, limit)
			if err != nil {
				t.Fatal(err)
			}
			if n < 1 || n > len(rest) || limit < 1<<20 && len(ps) > 8 {
				t.Fatalf("a read of at most %d bytes gave %d programmes, of %d of %d channels", limit, len(ps), n, len(rest))
			}
			for _, p := range ps {
				if !slices.Contains(rest[:n], p.entryID) {
					t.Errorf("a read of %d channels gave a programme of another", n)
				}
				got[p.entryID] = append(got[p.entryID], p.Title)
			}
			rest = rest[n:]
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("in reads of at most %d bytes: got %v\nwant %v", limit, got, want)
		}
	}
}

// The programmes of a few entries are found by the entries' IDs, and not by
// going through the whole lineup, which a player's guide would do once for
// every few of its channels (D205).
func TestProgrammesOfSomeLookEntriesUp(t *testing.T) {
	s := openTest(t, newPath(t))
	ctx := context.Background()
	at := time.Date(2026, 12, 4, 3, 0, 0, 0, time.UTC)
	query, args := lineupProgrammesOf(DefaultLineupID, at, at.Add(time.Hour), []int64{1, 2, 3})
	queries, err := s.programmeQueries(ctx, query)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range queries {
		plan := ""
		if err := eachRow(ctx, s.db, "EXPLAIN QUERY PLAN "+q, args, func(rows *sql.Rows) error {
			var id, parent, unused int
			var step string
			err := rows.Scan(&id, &parent, &unused, &step)
			plan += step + "\n"
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(plan, "SEARCH e USING INTEGER PRIMARY KEY") {
			t.Errorf("the plan goes through the lineup:\n%s", plan)
		}
	}
}
