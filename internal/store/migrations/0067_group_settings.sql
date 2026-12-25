-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Schema 67: names and failover for each group of a lineup (D186).
--
-- names and failover are JSON objects that internal/rules checks: which
-- texts to take out of the names of a group's channels and whether to put
-- the short name of their source before them; and which of its channels are
-- copies of one, with the order of the sources to play first. A lineup's
-- own hold for its groups that have none, NULL. A source's short name is ''
-- when its name stands for it. No lineup, group or source has any yet, so
-- nothing changes.

ALTER TABLE sources ADD COLUMN short_name TEXT NOT NULL DEFAULT '';

ALTER TABLE lineups ADD COLUMN names TEXT CHECK (names IS NULL OR json_valid(names));
ALTER TABLE lineups ADD COLUMN failover TEXT CHECK (failover IS NULL OR json_valid(failover));

ALTER TABLE lineup_groups ADD COLUMN names TEXT CHECK (names IS NULL OR json_valid(names));
ALTER TABLE lineup_groups ADD COLUMN failover TEXT CHECK (failover IS NULL OR json_valid(failover));
