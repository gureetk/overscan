-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Schema 73: profiles that the administrator makes can be up to 1440 or 2160
-- lines, and make HEVC at 10 bits (D206).
--
-- SQLite cannot change a column's CHECK, so the table is made anew, with
-- every profile as it was, at 8 bits. Nothing refers to its rows by ID:
-- accounts, devices, channels, groups, titles, shelves, own channels and
-- settings name a profile by its name, which stays.

CREATE TABLE transcode_profiles_new (
    id          INTEGER PRIMARY KEY,
    name        TEXT    NOT NULL UNIQUE CHECK (name <> ''),
    codec       TEXT    NOT NULL CHECK (codec IN ('h264', 'hevc')),
    max_lines   INTEGER NOT NULL CHECK (max_lines IN (0, 576, 720, 1080, 1440, 2160)),
    quality     TEXT    NOT NULL CHECK (quality IN ('high', 'medium', 'low')),
    max_kbps    INTEGER NOT NULL CHECK (max_kbps = 0 OR max_kbps BETWEEN 500 AND 40000),
    frame_rate  TEXT    NOT NULL CHECK (frame_rate IN ('source', '30')),
    deinterlace INTEGER NOT NULL CHECK (deinterlace IN (0, 1)),
    tone_map    INTEGER NOT NULL CHECK (tone_map IN (0, 1)),
    ten_bit     INTEGER NOT NULL DEFAULT 0 CHECK (ten_bit = 0 OR ten_bit = 1 AND codec = 'hevc'),
    sound       TEXT    NOT NULL CHECK (sound IN ('aac', 'ac3', 'copy')),
    made_at     TEXT    NOT NULL
) STRICT;

INSERT INTO transcode_profiles_new (id, name, codec, max_lines, quality, max_kbps, frame_rate, deinterlace, tone_map,
        sound, made_at)
    SELECT id, name, codec, max_lines, quality, max_kbps, frame_rate, deinterlace, tone_map, sound, made_at
    FROM transcode_profiles;
DROP TABLE transcode_profiles;
ALTER TABLE transcode_profiles_new RENAME TO transcode_profiles;
