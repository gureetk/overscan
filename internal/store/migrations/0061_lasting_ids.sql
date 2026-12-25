-- SPDX-License-Identifier: AGPL-3.0-or-later
-- overscan: foreign keys off

-- Schema 61: the IDs of films, series, episodes and channels are never given
-- twice (D178).
--
-- Players know a title, an episode and a channel by its ID: they keep what
-- they were told of it, how far it was watched, and favourites. Without
-- AUTOINCREMENT, SQLite gives the highest ID again once its row has gone, so
-- a new film could take the place of one that its source dropped. The tables
-- are rebuilt for it, with every row and its ID as they were, and their
-- columns in one list.

CREATE TABLE titles_new (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    source_id     INTEGER NOT NULL REFERENCES sources (id) ON DELETE CASCADE,
    kind          TEXT    NOT NULL CHECK (kind IN ('movie', 'series')),
    source_key    TEXT    NOT NULL, -- the source's ID: a film's stream ID, a series' ID
    category_id   INTEGER REFERENCES library_categories (id) ON DELETE SET NULL,
    name          TEXT    NOT NULL CHECK (name <> ''),
    folded        TEXT    NOT NULL DEFAULT '', -- the name as searches compare it (D176); '' for one in ASCII
    year          INTEGER NOT NULL DEFAULT 0, -- 0 if not known
    rating        INTEGER NOT NULL DEFAULT 0 CHECK (rating BETWEEN 0 AND 100), -- out of 100, 0 if not known
    poster        TEXT    NOT NULL DEFAULT '', -- the source's address of its picture
    poster_fill   TEXT    NOT NULL DEFAULT '', -- TMDB's, which replaces it (D143)
    backdrop_fill TEXT    NOT NULL DEFAULT '', -- TMDB's wide picture
    container     TEXT    NOT NULL DEFAULT '', -- a film's file extension, such as mkv; '' if not known
    file          TEXT    NOT NULL DEFAULT '', -- the source's path of a film's file, where source_key cannot play it
    added_at      INTEGER NOT NULL DEFAULT 0, -- when the source added or changed it, Unix seconds; 0 if not known
    summary       TEXT    NOT NULL DEFAULT '{}' CHECK (json_valid(summary)), -- what the list says beyond this
    adult         INTEGER NOT NULL DEFAULT 0 CHECK (adult IN (0, 1)),
    position      INTEGER NOT NULL, -- the source's order
    generation    INTEGER NOT NULL, -- the read that last listed it
    missing_since TEXT, -- set when a read stops listing it
    details       TEXT CHECK (details IS NULL OR json_valid(details)), -- read when a device opens it
    details_at    TEXT, -- when they were read
    hidden        INTEGER NOT NULL DEFAULT 0 CHECK (hidden IN (0, 1)),
    locked        INTEGER NOT NULL DEFAULT 0 CHECK (locked IN (0, 1)),
    transcode     TEXT CHECK (transcode IS NULL OR transcode <> ''), -- how its video is transcoded (D150); NULL: as needed
    UNIQUE (source_id, kind, source_key)
) STRICT;

INSERT INTO titles_new (id, source_id, kind, source_key, category_id, name, folded, year, rating, poster, poster_fill,
        backdrop_fill, container, file, added_at, summary, adult, position, generation, missing_since, details, details_at,
        hidden, locked, transcode)
    SELECT id, source_id, kind, source_key, category_id, name, folded, year, rating, poster, poster_fill,
        backdrop_fill, container, file, added_at, summary, adult, position, generation, missing_since, details, details_at,
        hidden, locked, transcode
    FROM titles;
DROP TABLE titles;
ALTER TABLE titles_new RENAME TO titles;
CREATE INDEX titles_by_category ON titles (category_id, position);
CREATE INDEX titles_by_added ON titles (kind, added_at);
CREATE INDEX titles_by_poster ON titles (source_id, kind, poster);

CREATE TABLE episodes_new (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    title_id      INTEGER NOT NULL REFERENCES titles (id) ON DELETE CASCADE,
    source_key    TEXT    NOT NULL, -- the source's ID for the episode
    season        INTEGER NOT NULL CHECK (season >= 0),
    number        INTEGER NOT NULL CHECK (number >= 0),
    name          TEXT    NOT NULL DEFAULT '',
    container     TEXT    NOT NULL DEFAULT '',
    file          TEXT    NOT NULL DEFAULT '', -- as titles.file
    duration      INTEGER NOT NULL DEFAULT 0 CHECK (duration >= 0), -- seconds, 0 if not known
    plot          TEXT    NOT NULL DEFAULT '',
    picture       TEXT    NOT NULL DEFAULT '', -- the source's address of a picture from it
    position      INTEGER NOT NULL, -- the source's order
    missing_since TEXT, -- set when the series' details stop listing it
    UNIQUE (title_id, source_key)
) STRICT;

INSERT INTO episodes_new (id, title_id, source_key, season, number, name, container, file, duration, plot, picture,
        position, missing_since)
    SELECT id, title_id, source_key, season, number, name, container, file, duration, plot, picture,
        position, missing_since
    FROM episodes;
DROP TABLE episodes; -- and its trigger, made again below
ALTER TABLE episodes_new RENAME TO episodes;
CREATE TRIGGER media_of_episode AFTER DELETE ON episodes BEGIN
    DELETE FROM media WHERE title_id = OLD.title_id AND episode_id = OLD.id;
END;

CREATE TABLE lineup_entries_new (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    lineup_id        INTEGER NOT NULL REFERENCES lineups (id) ON DELETE CASCADE,
    channel_id       INTEGER NOT NULL REFERENCES channels (id) ON DELETE CASCADE,
    number           INTEGER CHECK (number > 0), -- NULL while it has none
    pinned           INTEGER NOT NULL DEFAULT 0 CHECK (pinned IN (0, 1)),
    numbered_in      INTEGER REFERENCES lineup_groups (id) ON DELETE SET NULL, -- the group whose range numbered it
    name             TEXT CHECK (name <> ''), -- NULL: the channel's own name
    logo             TEXT, -- NULL: the channel's own logo, '' for none at all (D141)
    group_id         INTEGER REFERENCES lineup_groups (id) ON DELETE SET NULL, -- NULL: its category's group
    hidden           INTEGER CHECK (hidden IN (0, 1)), -- NULL: hidden if its group is
    locked           INTEGER NOT NULL DEFAULT 0 CHECK (locked IN (0, 1)),
    -- What the lineup's rules give it (D107, D108); NULL where none does.
    rule_hidden      INTEGER CHECK (rule_hidden IN (0, 1)),
    rule_name        TEXT CHECK (rule_name <> ''),
    rule_group_id    INTEGER REFERENCES lineup_groups (id) ON DELETE SET NULL,
    rule_logo        TEXT CHECK (rule_logo <> ''),
    rule_pinned      INTEGER NOT NULL DEFAULT 0 CHECK (rule_pinned IN (0, 1)),
    rule_guide_id    INTEGER REFERENCES channels (id) ON DELETE SET NULL,
    rule_guide_shift INTEGER CHECK (rule_guide_shift <> 0),
    CHECK (pinned = 0 OR number IS NOT NULL),
    UNIQUE (lineup_id, channel_id),
    UNIQUE (lineup_id, number)
) STRICT;

INSERT INTO lineup_entries_new (id, lineup_id, channel_id, number, pinned, numbered_in, name, logo, group_id, hidden,
        locked, rule_hidden, rule_name, rule_group_id, rule_logo, rule_pinned, rule_guide_id, rule_guide_shift)
    SELECT id, lineup_id, channel_id, number, pinned, numbered_in, name, logo, group_id, hidden,
        locked, rule_hidden, rule_name, rule_group_id, rule_logo, rule_pinned, rule_guide_id, rule_guide_shift
    FROM lineup_entries;
DROP TABLE lineup_entries;
ALTER TABLE lineup_entries_new RENAME TO lineup_entries;
CREATE INDEX lineup_entries_channel_id ON lineup_entries (channel_id);
CREATE INDEX lineup_entries_group_id ON lineup_entries (group_id);
CREATE INDEX lineup_entries_rule_group_id ON lineup_entries (rule_group_id);
CREATE INDEX lineup_entries_rule_guide_id ON lineup_entries (rule_guide_id);
CREATE INDEX lineup_entries_numbered_in ON lineup_entries (numbered_in) WHERE numbered_in IS NOT NULL;
