-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Schema 70: recordings that repeat (D194): a programme of a channel every
-- week, at about the same time, or each time that it is on, which is a
-- whole series. The recorder schedules what the guide shows of them.
CREATE TABLE recording_repeats (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	account_id INTEGER NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
	entry_id INTEGER NOT NULL, -- the lineup entry, as recordings have it
	channel TEXT NOT NULL,     -- the channel's name when it was asked for
	title TEXT NOT NULL,       -- the programme's, as the guide had it
	kind TEXT NOT NULL CHECK (kind IN ('weekly', 'series')),
	weekday INTEGER NOT NULL DEFAULT 0, -- weekly: 0 for Sunday, by the server's clock
	minute INTEGER NOT NULL DEFAULT 0,  -- weekly: of the day, by the server's clock
	created_at INTEGER NOT NULL
);
CREATE INDEX recording_repeats_by_account ON recording_repeats (account_id);

-- What each has scheduled: an episode, or a showing by its start where the
-- guide does not say which episode it is. It outlasts the recording, so
-- that what was deleted once it was watched, or called off, is not recorded
-- again; a recording that fails takes it back.
CREATE TABLE recording_repeat_episodes (
	repeat_id INTEGER NOT NULL REFERENCES recording_repeats (id) ON DELETE CASCADE,
	episode TEXT NOT NULL,
	recording_id INTEGER NOT NULL, -- 0 once the recording is gone
	start INTEGER NOT NULL,
	PRIMARY KEY (repeat_id, episode)
) WITHOUT ROWID;
CREATE INDEX recording_repeat_episodes_by_recording ON recording_repeat_episodes (recording_id);

-- Which of them scheduled a recording, 0 for one that somebody asked for by
-- itself.
ALTER TABLE recordings ADD COLUMN repeat_id INTEGER NOT NULL DEFAULT 0;
