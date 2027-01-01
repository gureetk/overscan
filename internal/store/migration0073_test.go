// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"errors"
	"testing"

	"overscan.gureet.ca/internal/streamprofile"
)

// TestMigration0073LargerProfiles upgrades a database of schema 72 with
// profiles of the administrator's, one of them by a name that is now a fixed
// profile's too, and an account, a device, a channel, live TV and films and
// series that name them, and checks that every profile makes what it did, at
// 8 bits, for everything that names it, and that larger profiles and 10 bits
// can then be made (D206).
func TestMigration0073LargerProfiles(t *testing.T) {
	ctx := context.Background()
	path := newPath(t)
	old, err := open(ctx, path, quiet(), migrations[:72])
	if err != nil {
		t.Fatal(err)
	}
	if v, err := old.SchemaVersion(ctx); err != nil || v != 72 {
		t.Fatalf("the old database's schema: %d, %v", v, err)
	}
	for _, q := range []string{`
		INSERT INTO transcode_profiles (id, name, codec, max_lines, quality, max_kbps, frame_rate, deinterlace, tone_map, sound, made_at)
			VALUES (4, 'hevc-1080p', 'hevc', 1080, 'low', 3000, '30', 1, 0, 'ac3', '2026-12-04T03:00:00Z'),
			       (7, 'kitchen', 'h264', 0, 'high', 0, 'source', 0, 1, 'copy', '2026-12-05T03:00:00Z')`, `
		UPDATE accounts SET output_profile = 'hevc-1080p' WHERE id = 1`, `
		INSERT INTO devices (id, mac, account_id, state, output_profile, created_at)
			VALUES (70, '00:1A:79:00:00:01', 1, 'approved', 'kitchen', '2026-12-04T03:00:00Z')`, `
		INSERT INTO settings (key, value) VALUES ('live_transcode', 'hevc-1080p'), ('vod_transcode', 'kitchen')`, `
		INSERT INTO sources (id, name, type, host, enabled, max_connections, refresh_seconds, numbers,
				new_categories_hidden, public_only, refreshed_at, refresh_error)
			VALUES (3, 'main', 'm3u', 'provider.example', 1, 2, 43200, 'playlist', 0, 0, '2026-12-04T03:00:00Z', '')`, `
		INSERT INTO categories (id, source_id, kind, name, position) VALUES (30, 3, 'live', 'News', 1)`, `
		INSERT INTO channels (id, source_id, identity_key, name, category_id, xmltv_id, stream_url, position, listed_at, transcode)
			VALUES (40, 3, 'a', 'Alpha', 30, '', 'http://streams.example/a', 1, '2026-12-04T03:00:00Z', 'hevc-1080p')`,
	} {
		if _, err := old.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	old.Close()

	s, err := Open(ctx, path, quiet())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if v, err := s.SchemaVersion(ctx); err != nil || v < 73 {
		t.Fatalf("the upgraded schema: %d, %v", v, err)
	}
	hevc := streamprofile.Profile{Name: "hevc-1080p", Label: "hevc-1080p", Made: true, Codec: streamprofile.HEVC, MaxLines: 1080,
		Quality: streamprofile.Low, MaxKbps: 3000, FrameRate: streamprofile.RateAtMost, Deinterlace: true, Sound: streamprofile.SoundAC3}
	kitchen := streamprofile.Profile{Name: "kitchen", Label: "kitchen", Made: true, Codec: streamprofile.H264,
		Quality: streamprofile.High, FrameRate: streamprofile.RateSource, ToneMap: true, Sound: streamprofile.SoundCopy}
	if list, err := s.TranscodeProfiles(ctx); err != nil || len(list) != 2 || list[0] != hevc || list[1] != kitchen {
		t.Errorf("profiles: %+v, %v", list, err)
	}
	var made string
	if err := s.db.QueryRow("SELECT group_concat(id || ' ' || made_at, ', ') FROM (SELECT * FROM transcode_profiles ORDER BY id)").Scan(&made); err != nil ||
		made != "4 2026-12-04T03:00:00Z, 7 2026-12-05T03:00:00Z" {
		t.Errorf("IDs and times %q, %v", made, err)
	}
	// The household's own comes before the fixed one of its name.
	if p, err := s.AccountOutputProfile(ctx, HouseholdAccount); err != nil || p != hevc {
		t.Errorf("the account's: %+v, %v", p, err)
	}
	if p, err := s.OutputProfileOf(ctx, 70); err != nil || p != kitchen {
		t.Errorf("the device's: %+v, %v", p, err)
	}
	if live, err := s.LiveTranscode(ctx); err != nil || live.Profile != "hevc-1080p" {
		t.Errorf("live TV: %+v, %v", live, err)
	}
	if vod, err := s.VODTranscode(ctx); err != nil || vod.Profile != "kitchen" {
		t.Errorf("films and series: %+v, %v", vod, err)
	}
	if uses, err := s.TranscodeProfileUses(ctx, "hevc-1080p"); err != nil || uses != (ProfileUses{Accounts: 1, Channels: 1, LiveTV: true}) {
		t.Errorf("uses: %+v, %v", uses, err)
	}
	if a, d, err := s.OutputProfilesInUse(ctx); err != nil || a != 1 || d != 1 {
		t.Errorf("in use: %d accounts, %d devices, %v", a, d, err)
	}

	big := madeProfile(t, streamprofile.Profile{Name: "cinema", Codec: streamprofile.HEVC, MaxLines: 2160, TenBit: true})
	if err := s.AddTranscodeProfile(ctx, big); err != nil {
		t.Fatal(err)
	}
	if p, err := s.TranscodeProfile(ctx, "cinema"); err != nil || p != big {
		t.Errorf("read back %+v, %v", p, err)
	}
	if _, err := s.db.Exec("UPDATE transcode_profiles SET ten_bit = 1 WHERE name = 'kitchen'"); err == nil {
		t.Error("H.264 can be at 10 bits")
	}
}

// A fixed profile of D206 is one until the administrator has another by its
// name, which is then changed, renamed and removed like any other; those of
// D110 stay fixed.
func TestFixedProfileGivesWay(t *testing.T) {
	s := openTest(t, newPath(t))
	ctx := context.Background()
	fixed, err := s.TranscodeProfile(ctx, "hevc-4k")
	if err != nil || fixed.Made || fixed.MaxLines != 2160 {
		t.Fatalf("at first: %+v, %v", fixed, err)
	}
	mine := madeProfile(t, streamprofile.Profile{Name: "mine", Codec: streamprofile.HEVC})
	named := mine
	named.Name, named.Label = "hevc-4k", "hevc-4k"
	if err := s.ChangeTranscodeProfile(ctx, "hevc-4k", named); !errors.Is(err, ErrProfileFixed) {
		t.Errorf("changing the fixed one: %v", err)
	}
	if err := s.RemoveTranscodeProfile(ctx, "hevc-4k"); !errors.Is(err, ErrProfileFixed) {
		t.Errorf("removing the fixed one: %v", err)
	}
	if err := s.AddTranscodeProfile(ctx, named); err != nil {
		t.Fatal(err)
	}
	if p, err := s.TranscodeProfile(ctx, "hevc-4k"); err != nil || p != named {
		t.Errorf("the household's own: %+v, %v", p, err)
	}
	if err := s.SetAccountOutputProfile(ctx, HouseholdAccount, "hevc-4k"); err != nil {
		t.Fatal(err)
	}
	named.Quality = streamprofile.Low
	if err := s.ChangeTranscodeProfile(ctx, "hevc-4k", named); err != nil {
		t.Errorf("changing it: %v", err)
	}
	if err := s.RemoveTranscodeProfile(ctx, "hevc-4k"); !errors.Is(err, ErrProfileInUse) {
		t.Errorf("removing it in use: %v", err)
	}
	mine.Quality = streamprofile.Low
	if err := s.ChangeTranscodeProfile(ctx, "hevc-4k", mine); err != nil {
		t.Errorf("renaming it: %v", err)
	}
	if p, err := s.AccountOutputProfile(ctx, HouseholdAccount); err != nil || p != mine {
		t.Errorf("the account's after the rename: %+v, %v", p, err)
	}
	if p, err := s.TranscodeProfile(ctx, "hevc-4k"); err != nil || p != fixed {
		t.Errorf("the fixed one again: %+v, %v", p, err)
	}
	if err := s.ChangeTranscodeProfile(ctx, "mine", named); !errors.Is(err, ErrProfileExists) {
		t.Errorf("renaming one to a fixed one's name: %v", err)
	}
}
