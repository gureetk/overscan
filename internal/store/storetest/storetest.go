// SPDX-License-Identifier: AGPL-3.0-or-later

// Package storetest sets stores up for the tests of the packages that use
// them.
package storetest

import (
	"context"
	"testing"
	"time"

	"overscan.gureet.ca/internal/secrets"
	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
)

// UnreadBackup adds a channel to the default lineup whose address can be
// read, and whose backup's cannot, as after the key file is lost and only one
// of their sources has been given its address again. The household uses the
// backup's source alone. It returns the channel's entry. No other source's
// addresses can be read from then on.
func UnreadBackup(t testing.TB, st *store.Store, now time.Time) int64 {
	t.Helper()
	ctx := context.Background()
	add := func(name string) (sourceID, entryID int64) {
		t.Helper()
		st.UseKey(secrets.NewRandomBox())
		id, err := st.AddSource(ctx, source.Settings{Name: name, URL: "http://provider.example/" + name + ".m3u"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.ApplyCatalog(ctx, id, []store.CatalogChannel{{IdentityKey: name, Name: name,
			StreamURL: "http://streams.example/" + name + ".ts"}}, now); err != nil {
			t.Fatal(err)
		}
		channels, err := st.LineupChannels(ctx, store.DefaultLineupID)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range channels {
			if c.SourceID == id {
				return id, c.EntryID
			}
		}
		t.Fatalf("%s's channel is not in the lineup", name)
		return 0, 0
	}
	lost, backup := add("lost")
	_, entry := add("kept")
	if err := st.SetEntryBackups(ctx, store.DefaultLineupID, entry, []int64{backup}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetAccountSources(ctx, store.HouseholdAccount, store.Sources{Only: true, IDs: []int64{lost}}); err != nil {
		t.Fatal(err)
	}
	return entry
}
