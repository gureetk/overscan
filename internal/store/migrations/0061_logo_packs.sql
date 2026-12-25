-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Schema 61: logo packs (D178).
--
-- A logo pack is a ZIP file of channels' logos that the administrator
-- uploads. Its file stays as it came in the data directory's folder of
-- packs, and the database keeps only what the admin shows of it, the
-- countries that its pictures are of, and which channel uses which picture
-- (channel_logo_matches), worked out again as sources, guides and packs
-- change. address names the picture: the pack, the CRC of its content and
-- its path in the pack.
--
-- Which logo comes first, the source's, the guide's or a pack's, is a
-- setting, logo_source: the source's until the administrator chooses. No
-- pack is added, so every logo stays as it was.

-- AUTOINCREMENT, so that a deleted pack's ID never names another: the
-- addresses of its pictures hold it.
CREATE TABLE logo_packs (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    name        TEXT    NOT NULL UNIQUE CHECK (name <> ''),
    file        TEXT    NOT NULL, -- in the folder of packs: its own folder, and its name there
    bytes       INTEGER NOT NULL CHECK (bytes >= 0),
    pictures    INTEGER NOT NULL CHECK (pictures >= 0), -- those that can be logos
    svg         INTEGER NOT NULL DEFAULT 0 CHECK (svg >= 0), -- pictures left out, and why
    large       INTEGER NOT NULL DEFAULT 0 CHECK (large >= 0),
    unread      INTEGER NOT NULL DEFAULT 0 CHECK (unread >= 0),
    enabled     INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    position    INTEGER NOT NULL, -- the order in which packs match, the first first
    added_at    TEXT    NOT NULL,
    replaced_at TEXT -- when its file was last replaced, NULL if it was not
) STRICT;

-- The countries that a pack's pictures are of, by their two-letter codes.
-- ticked says that a channel that shows no country can take one of them by
-- its name alone. fits counts the channels without a logo from a pack that
-- would then find one there.
CREATE TABLE logo_pack_countries (
    pack_id  INTEGER NOT NULL REFERENCES logo_packs (id) ON DELETE CASCADE,
    country  TEXT    NOT NULL CHECK (length(country) = 2),
    pictures INTEGER NOT NULL DEFAULT 0 CHECK (pictures >= 0),
    ticked   INTEGER NOT NULL DEFAULT 0 CHECK (ticked IN (0, 1)),
    fits     INTEGER NOT NULL DEFAULT 0 CHECK (fits >= 0),
    PRIMARY KEY (pack_id, country)
) STRICT, WITHOUT ROWID;

-- The picture that a pack has for a source's channel, and how it was found:
-- by the channel's guide ID, by its name and country, or by its name alone.
CREATE TABLE channel_logo_matches (
    channel_id INTEGER PRIMARY KEY REFERENCES channels (id) ON DELETE CASCADE,
    pack_id    INTEGER NOT NULL REFERENCES logo_packs (id) ON DELETE CASCADE,
    address    TEXT    NOT NULL CHECK (address <> ''),
    how        TEXT    NOT NULL CHECK (how IN ('id', 'name', 'name_alone'))
) STRICT;

CREATE INDEX channel_logo_matches_pack ON channel_logo_matches (pack_id);
