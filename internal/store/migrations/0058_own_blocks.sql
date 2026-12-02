-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Schema 58: orders, and blocks by time of day, for the channels of the
-- household's own (D163).
--
-- A channel's main list plays in the order listed, shuffled, or with its
-- shows mixed (own_channels.play_order). own_blocks holds its blocks: each
-- with its name, its days, the time it starts and the time it ends, in
-- minutes after midnight on the server's clock, whether it starts on
-- time, and an order of its own. own_channel_picks gains the block that
-- each pick belongs to, 0 for the main list, and is rebuilt so that its key
-- holds it. own_programmes gains the list that each programme was laid out
-- from, 0 for the main list, and its round of that list, so that each list
-- goes on from where it stopped. own_channels gains when its schedule was
-- last laid out, so that a clock set back is seen. Every channel keeps
-- what it plays, in its order, and its schedule, so nothing changes for
-- it.

ALTER TABLE own_channels ADD COLUMN play_order TEXT NOT NULL DEFAULT 'listed'
    CHECK (play_order IN ('listed', 'shuffled', 'mixed'));
ALTER TABLE own_channels ADD COLUMN laid_at INTEGER NOT NULL DEFAULT 0; -- Unix milliseconds, 0 before the first layout

CREATE TABLE own_blocks (
    id         INTEGER PRIMARY KEY,
    channel_id INTEGER NOT NULL REFERENCES own_channels (id) ON DELETE CASCADE,
    name       TEXT    NOT NULL CHECK (name <> ''),
    days       INTEGER NOT NULL CHECK (days BETWEEN 1 AND 127), -- Monday 1, Tuesday 2, and so on to Sunday 64
    start      INTEGER NOT NULL CHECK (start BETWEEN 0 AND 1439), -- minutes after midnight
    stop       INTEGER NOT NULL CHECK (stop BETWEEN 0 AND 1439 AND stop <> start), -- before start: the next day
    on_time    INTEGER NOT NULL DEFAULT 0 CHECK (on_time IN (0, 1)),
    play_order TEXT    NOT NULL DEFAULT 'listed' CHECK (play_order IN ('listed', 'shuffled', 'mixed'))
) STRICT;

CREATE INDEX own_blocks_channel ON own_blocks (channel_id);

CREATE TABLE own_channel_picks_new (
    channel_id  INTEGER NOT NULL REFERENCES own_channels (id) ON DELETE CASCADE,
    block       INTEGER NOT NULL DEFAULT 0 CHECK (block >= 0), -- its block's ID, 0 for the main list
    position    INTEGER NOT NULL CHECK (position >= 1), -- its place in its list
    kind        TEXT    NOT NULL CHECK (kind IN ('shelf', 'series', 'season', 'film', 'episode')),
    category_id INTEGER REFERENCES library_categories (id) ON DELETE CASCADE, -- a shelf
    title_id    INTEGER REFERENCES titles (id) ON DELETE CASCADE, -- a film, or a series and its season
    season      INTEGER CHECK (season IS NULL OR season >= 0),
    episode_id  INTEGER REFERENCES episodes (id) ON DELETE CASCADE, -- an episode
    PRIMARY KEY (channel_id, block, position),
    CHECK ((kind = 'shelf') = (category_id IS NOT NULL)),
    CHECK ((kind IN ('series', 'season', 'film')) = (title_id IS NOT NULL)),
    CHECK ((kind = 'season') = (season IS NOT NULL)),
    CHECK ((kind = 'episode') = (episode_id IS NOT NULL))
) STRICT, WITHOUT ROWID;

INSERT INTO own_channel_picks_new (channel_id, block, position, kind, category_id, title_id, season, episode_id)
    SELECT channel_id, 0, position, kind, category_id, title_id, season, episode_id FROM own_channel_picks;
DROP TABLE own_channel_picks;
ALTER TABLE own_channel_picks_new RENAME TO own_channel_picks;

CREATE INDEX own_channel_picks_category ON own_channel_picks (category_id) WHERE category_id IS NOT NULL;
CREATE INDEX own_channel_picks_title ON own_channel_picks (title_id) WHERE title_id IS NOT NULL;
CREATE INDEX own_channel_picks_episode ON own_channel_picks (episode_id) WHERE episode_id IS NOT NULL;

ALTER TABLE own_programmes ADD COLUMN list INTEGER NOT NULL DEFAULT 0; -- its block's ID, 0 for the main list
ALTER TABLE own_programmes ADD COLUMN round INTEGER NOT NULL DEFAULT 0; -- its round of its list
