-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Schema 56: channels of the household's own (D157, D158, D161).
--
-- The household's channels belong to a source of Overscan's own, of type
-- own, which Overscan makes with the first such channel and no one adds or
-- removes on the Sources page. There is at most one. A household that
-- makes no channel has none, so nothing changes for it.
--
-- own_channels holds each channel as the administrator made it: its name,
-- its logo, the number that it would like, the profile that its stream is
-- made with, and its frame rate. own_channel_picks holds what it plays, in
-- order: shelves, series, seasons, films and episodes of the library
-- sources. own_programmes is its schedule as laid out, which keeps its
-- place across restarts.
--
-- sources is rebuilt, keeping every source's ID and setting, so that its
-- type can be own. Other tables refer to it, so the rebuild runs with
-- foreign keys off:
-- overscan: foreign keys off

CREATE TABLE sources_new (
    id                    INTEGER PRIMARY KEY,
    name                  TEXT    NOT NULL UNIQUE CHECK (name <> ''),
    type                  TEXT    NOT NULL CHECK (type IN ('m3u', 'xtream', 'jellyfin', 'folder', 'plex', 'stalker', 'own')),
    host                  TEXT    NOT NULL DEFAULT '', -- where its address points, as the admin shows it
    enabled               INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    max_connections       INTEGER NOT NULL DEFAULT 1 CHECK (max_connections >= 0), -- 0: no limit
    user_agent            TEXT    NOT NULL DEFAULT '', -- '' for Overscan's own
    refresh_seconds       INTEGER NOT NULL DEFAULT 21600 CHECK (refresh_seconds >= 900),
    numbers               TEXT    NOT NULL DEFAULT 'playlist' CHECK (numbers IN ('playlist', 'provider')),
    new_categories_hidden INTEGER NOT NULL DEFAULT 0 CHECK (new_categories_hidden IN (0, 1)),
    refreshed_at          TEXT, -- when the last refresh ended, NULL if none has
    refresh_error         TEXT    NOT NULL DEFAULT '', -- why the last refresh failed, '' if it worked
    created_at            TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    account_status        TEXT    NOT NULL DEFAULT '', -- '' until a server says
    account_expires       TEXT, -- NULL if it does not expire, or is not known
    account_connections   INTEGER NOT NULL DEFAULT 0 CHECK (account_connections >= 0), -- 0: not known
    account_time_zone     TEXT    NOT NULL DEFAULT '', -- the server's IANA time zone, '' if not known
    catchup_zone          TEXT    NOT NULL DEFAULT '',
    public_only           INTEGER NOT NULL DEFAULT 0 CHECK (public_only IN (0, 1)),
    guide_logos           TEXT    NOT NULL DEFAULT 'none' CHECK (guide_logos IN ('none', 'fill', 'first'))
) STRICT;

INSERT INTO sources_new (id, name, type, host, enabled, max_connections, user_agent, refresh_seconds, numbers,
        new_categories_hidden, refreshed_at, refresh_error, created_at, account_status, account_expires,
        account_connections, account_time_zone, catchup_zone, public_only, guide_logos)
    SELECT id, name, type, host, enabled, max_connections, user_agent, refresh_seconds, numbers,
        new_categories_hidden, refreshed_at, refresh_error, created_at, account_status, account_expires,
        account_connections, account_time_zone, catchup_zone, public_only, guide_logos
    FROM sources;
DROP TABLE sources;
ALTER TABLE sources_new RENAME TO sources;

-- At most one source of Overscan's own.
CREATE UNIQUE INDEX sources_own ON sources (type) WHERE type = 'own';

CREATE TABLE own_channels (
    id         INTEGER PRIMARY KEY,
    name       TEXT    NOT NULL CHECK (name <> ''),
    logo       TEXT    NOT NULL DEFAULT '', -- its logo's address, '' for none
    number     INTEGER NOT NULL DEFAULT 0 CHECK (number >= 0), -- the number it would like, 0 for none
    profile    TEXT    NOT NULL CHECK (profile <> ''), -- the transcoding profile that makes its stream
    frame_rate TEXT    NOT NULL DEFAULT '23.976' CHECK (frame_rate IN ('23.976', '25', '29.97')),
    position   INTEGER NOT NULL CHECK (position >= 1), -- its place among the household's channels
    created_at TEXT    NOT NULL,
    changed_at TEXT    NOT NULL -- when what it plays last changed
) STRICT;

CREATE TABLE own_channel_picks (
    channel_id  INTEGER NOT NULL REFERENCES own_channels (id) ON DELETE CASCADE,
    position    INTEGER NOT NULL CHECK (position >= 1), -- its place in the channel's list
    kind        TEXT    NOT NULL CHECK (kind IN ('shelf', 'series', 'season', 'film', 'episode')),
    category_id INTEGER REFERENCES library_categories (id) ON DELETE CASCADE, -- a shelf
    title_id    INTEGER REFERENCES titles (id) ON DELETE CASCADE, -- a film, or a series and its season
    season      INTEGER CHECK (season IS NULL OR season >= 0),
    episode_id  INTEGER REFERENCES episodes (id) ON DELETE CASCADE, -- an episode
    PRIMARY KEY (channel_id, position),
    CHECK ((kind = 'shelf') = (category_id IS NOT NULL)),
    CHECK ((kind IN ('series', 'season', 'film')) = (title_id IS NOT NULL)),
    CHECK ((kind = 'season') = (season IS NOT NULL)),
    CHECK ((kind = 'episode') = (episode_id IS NOT NULL))
) STRICT, WITHOUT ROWID;

CREATE INDEX own_channel_picks_category ON own_channel_picks (category_id) WHERE category_id IS NOT NULL;
CREATE INDEX own_channel_picks_title ON own_channel_picks (title_id) WHERE title_id IS NOT NULL;
CREATE INDEX own_channel_picks_episode ON own_channel_picks (episode_id) WHERE episode_id IS NOT NULL;

CREATE TABLE own_programmes (
    channel_id INTEGER NOT NULL REFERENCES own_channels (id) ON DELETE CASCADE,
    start      INTEGER NOT NULL, -- Unix milliseconds
    stop       INTEGER NOT NULL CHECK (stop > start),
    title_id   INTEGER NOT NULL CHECK (title_id > 0), -- the film, or the episode's series
    episode_id INTEGER NOT NULL DEFAULT 0, -- the episode, 0 for a film
    item       INTEGER NOT NULL CHECK (item >= 0), -- its place in the channel's list when it was laid out
    name       TEXT    NOT NULL, -- as it was laid out, for the log and the admin
    PRIMARY KEY (channel_id, start)
) STRICT, WITHOUT ROWID;
