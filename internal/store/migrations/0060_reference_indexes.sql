-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Schema 60: indexes for two columns that refer to rows of other tables.
--
-- SQLite looks for the rows that refer to a row whenever one goes. When a
-- source's list dropped films, or a source was removed, it read all of
-- progress for each film; when a lineup lost a group, all entries of all
-- lineups. No row changes.

CREATE INDEX progress_by_title ON progress (title_id);
CREATE INDEX lineup_entries_numbered_in ON lineup_entries (numbered_in) WHERE numbered_in IS NOT NULL;
