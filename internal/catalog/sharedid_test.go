// SPDX-License-Identifier: AGPL-3.0-or-later

package catalog

import (
	"context"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/store"
)

// playlistReader refreshes the harness's source from playlists of its own,
// an hour apart.
type playlistReader struct {
	*harness
	at time.Time
}

// read has the source list channels, each "name/group/tvg-id", and returns
// the lineup's entries that it lists, by the name that the source gives.
func (h *playlistReader) read(channels ...string) map[string]store.LineupEntry {
	h.t.Helper()
	var b strings.Builder
	b.WriteString("#EXTM3U\n")
	for _, c := range channels {
		f := strings.Split(c, "/")
		b.WriteString(`#EXTINF:-1 tvg-id="` + f[2] + `" group-title="` + f[1] + `",` + f[0] + "\nhttp://streams.example/" +
			strings.ReplaceAll(f[0], " ", "-") + ".ts\n")
	}
	h.body.Store(b.String())
	ctx := context.Background()
	res, err := h.r.read(ctx, h.source(), h.srcID)
	if err != nil {
		h.t.Fatal(err)
	}
	h.at = h.at.Add(time.Hour)
	if _, err := h.store.ApplyCatalog(ctx, h.srcID, res.channels, h.at); err != nil {
		h.t.Fatal(err)
	}
	return h.listed()
}

func (h *playlistReader) listed() map[string]store.LineupEntry {
	h.t.Helper()
	list, _, err := h.store.LineupEntries(context.Background(), store.DefaultLineupID, store.EntryQuery{Limit: 100})
	if err != nil {
		h.t.Fatal(err)
	}
	out := map[string]store.LineupEntry{}
	for _, e := range list {
		if !e.Missing {
			out[e.ChannelName] = e
		}
	}
	return out
}

// edit names a channel's entry by hand and locks it, or not.
func (h *playlistReader) edit(e store.LineupEntry, name string, locked bool) {
	h.t.Helper()
	ctx := context.Background()
	if err := h.store.RenameEntry(ctx, store.DefaultLineupID, e.ID, name); err != nil {
		h.t.Fatal(err)
	}
	if err := h.store.SetEntriesLocked(ctx, store.DefaultLineupID, []int64{e.ID}, locked); err != nil {
		h.t.Fatal(err)
	}
}

// same checks that a channel is the entry that it was.
func (h *playlistReader) same(when, channel string, was store.LineupEntry) {
	h.t.Helper()
	is := h.listed()[channel]
	if is.ID != was.ID || is.Name != was.Name || is.Locked != was.Locked || is.Number != was.Number {
		h.t.Errorf("%s: %s was entry %d, %d %q, locked %v, and is entry %d, %d %q, locked %v", when, channel,
			was.ID, was.Number, was.Name, was.Locked, is.ID, is.Number, is.Name, is.Locked)
	}
}

func newPlaylistReader(t *testing.T) *playlistReader {
	return &playlistReader{harness: newHarness(t), at: time.Date(2026, 12, 4, 6, 0, 0, 0, time.UTC)}
}

// A channel keeps its entry, with the edits made to it, when another comes
// to have its guide ID, and when that one goes again.
func TestChannelKeepsItsEntryWhenItsGuideIDIsShared(t *testing.T) {
	const quiet, quietHD, other = "Quiet Harbour/News/quiet.example", "Quiet Harbour HD/News/quiet.example", "Lantern/News/lantern.example"
	for _, left := range []struct{ name, channel string }{{"Quiet Harbour", quiet}, {"Quiet Harbour HD", quietHD}} {
		t.Run(left.name+" stays", func(t *testing.T) {
			h := newPlaylistReader(t)
			h.edit(h.read(quiet, other)["Quiet Harbour"], "Harbour", false)
			sd := h.listed()["Quiet Harbour"]
			h.edit(h.read(quiet, other, quietHD)["Quiet Harbour HD"], "Harbour in HD", true)
			hd := h.listed()["Quiet Harbour HD"]
			h.same("the guide ID is shared", "Quiet Harbour", sd)
			h.read(quiet, other, quietHD)
			h.same("read again", "Quiet Harbour", sd)
			h.same("read again", "Quiet Harbour HD", hd)

			h.read(left.channel, other)
			was := map[string]store.LineupEntry{"Quiet Harbour": sd, "Quiet Harbour HD": hd}
			h.same("the guide ID is one channel's again", left.name, was[left.name])

			// The one that went comes back within its week.
			h.read(quiet, quietHD, other)
			h.same("both are back", "Quiet Harbour", sd)
			h.same("both are back", "Quiet Harbour HD", hd)
		})
	}
}

// A channel that its source no longer lists, but that is kept for a while
// under a guide ID, gives the ID up to the channel that has it alone now,
// rather than take that channel's place, which here would unlock it.
func TestChannelNoLongerListedGivesItsGuideIDUp(t *testing.T) {
	h := newPlaylistReader(t)
	h.edit(h.read("Quiet Harbour/News/quiet.example")["Quiet Harbour"], "Harbour", false)
	old := h.listed()["Quiet Harbour"]
	// No name is that of the channel that had the ID.
	h.edit(h.read("Quiet Harbour SD/News/quiet.example", "Quiet Harbour HD/News/quiet.example")["Quiet Harbour HD"], "Harbour in HD", true)
	hd := h.listed()["Quiet Harbour HD"]
	if hd.ID == old.ID {
		t.Fatal("another channel took the entry")
	}
	h.read("Quiet Harbour HD/News/quiet.example")
	h.same("the guide ID is one channel's again", "Quiet Harbour HD", hd)
	// The old one is still kept, and comes back with its edits. Its number
	// went to another channel meanwhile.
	back := h.read("Quiet Harbour HD/News/quiet.example", "Quiet Harbour/News/quiet.example")["Quiet Harbour"]
	if back.ID != old.ID || back.Name != old.Name {
		t.Errorf("the old one was entry %d, %q, and is back as entry %d, %q", old.ID, old.Name, back.ID, back.Name)
	}
	h.same("the old one is back", "Quiet Harbour HD", hd)
}

// A channel that its source lists for a while without its guide ID, and then
// with it again, is the one that it was: the entry that it had meanwhile
// does not take its place.
func TestChannelIsBackWithItsGuideID(t *testing.T) {
	h := newPlaylistReader(t)
	h.edit(h.read("Lantern/News/lantern.example")["Lantern"], "Lamp", true)
	was := h.listed()["Lantern"]
	h.read("Lantern/News/")
	back := h.read("Lantern/News/lantern.example")["Lantern"]
	if back.ID != was.ID || back.Name != "Lamp" || !back.Locked {
		t.Errorf("was entry %d, and is back as entry %d, %q, locked %v", was.ID, back.ID, back.Name, back.Locked)
	}

	// The same where a channel of its name had no guide ID all along.
	h = newPlaylistReader(t)
	h.read("Lantern/News/", "Lantern/News/lantern.example", "Other/News/")
	list, _, err := h.store.LineupEntries(context.Background(), store.DefaultLineupID, store.EntryQuery{Limit: 100})
	if err != nil || len(list) != 3 {
		t.Fatalf("%d entries, %v", len(list), err)
	}
	h.read("Other/News/")
	if back := h.read("Other/News/", "Lantern/News/lantern.example")["Lantern"]; back.ID != list[1].ID {
		t.Errorf("the one with a guide ID was entry %d, and is back as entry %d", list[1].ID, back.ID)
	}
}

// A channel's entry never goes to one of its name that has another guide
// ID, and channels of one name whose guide IDs were shared each keep theirs.
func TestChannelsOfOneNameAndTheirGuideIDs(t *testing.T) {
	const lantern, lanternHD, namesake = "Lantern/News/lantern.example", "Lantern HD/News/lantern.example", "Lantern/News/other.example"
	h := newPlaylistReader(t)
	h.read(lantern, lanternHD)
	h.edit(h.listed()["Lantern"], "Lamp", true)
	was := h.listed()["Lantern"]
	h.read(namesake, lantern)
	entries := func() map[string]store.LineupChannel {
		t.Helper()
		list, err := h.store.LineupChannels(context.Background(), store.DefaultLineupID)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]store.LineupChannel{}
		for _, c := range list {
			if c.Name != "Lantern HD" {
				out[c.XMLTVID] = c
			}
		}
		return out
	}
	if got := entries(); got["lantern.example"].EntryID != was.ID || !got["lantern.example"].Locked || got["other.example"].Locked {
		t.Errorf("the channel was entry %d; now %+v", was.ID, got)
	}

	h = newPlaylistReader(t)
	h.read(lantern, namesake, lanternHD, "Lantern HD/Films/other.example")
	before := entries()
	h.read(lantern, namesake)
	if got := entries(); len(before) != 2 || got["lantern.example"].EntryID != before["lantern.example"].EntryID ||
		got["other.example"].EntryID != before["other.example"].EntryID {
		t.Errorf("each alone again: %+v, before %+v", got, before)
	}
}

// Channels are never mixed up for a name: one without a guide ID keeps its
// entry beside one that has its name and group and a guide ID, and of two
// channels of one name that share a guide ID, the one in the group of the
// channel that had it is that channel.
func TestChannelsOfOneNameKeepTheirEntries(t *testing.T) {
	h := newPlaylistReader(t)
	bare := h.read("Lantern/News/")["Lantern"]
	h.read("Lantern/News/", "Lantern/News/lantern.example")
	list, _, err := h.store.LineupEntries(context.Background(), store.DefaultLineupID, store.EntryQuery{Limit: 100})
	if err != nil || len(list) != 2 || list[0].ID != bare.ID && list[1].ID != bare.ID {
		t.Errorf("a channel without a guide ID lost its entry to one of its name: %d entries, %v", len(list), err)
	}

	h = newPlaylistReader(t)
	was := h.read("Lantern/Sport/lantern.example")["Lantern"]
	h.read("Lantern/News/lantern.example", "Lantern/Sport/lantern.example")
	list, _, err = h.store.LineupEntries(context.Background(), store.DefaultLineupID, store.EntryQuery{Limit: 100})
	if err != nil || len(list) != 2 {
		t.Fatalf("%d entries, want 2: %v", len(list), err)
	}
	for _, e := range list {
		if (e.ID == was.ID) != (e.Category == "Sport") {
			t.Errorf("%q in %s is entry %d; the one in Sport was %d", e.ChannelName, e.Category, e.ID, was.ID)
		}
	}
}
