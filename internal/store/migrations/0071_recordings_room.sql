-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Schema 71: old recordings that make room for new ones (D199). A recording
-- that somebody keeps never goes by itself.
ALTER TABLE recordings ADD COLUMN keep INTEGER NOT NULL DEFAULT 0;

-- What was deleted to make room, for a month, so that nobody has to wonder
-- where a recording went.
CREATE TABLE recordings_gone (
	id INTEGER PRIMARY KEY,
	channel TEXT NOT NULL,
	title TEXT NOT NULL,
	start INTEGER NOT NULL,   -- Unix seconds, as the recording had it
	watched INTEGER NOT NULL, -- 1 if somebody had watched it to its end
	gone_at INTEGER NOT NULL  -- Unix seconds
);
