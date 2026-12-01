-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Schema 57: what each channel of the household's own could play when its
-- schedule was last laid out (D162), as a hash, so that a change made to
-- its libraries while the server was off lays the schedule out again from
-- the end of the programme that is on, as a change made while it runs
-- does. It is '' until the first layout after the upgrade, which lays
-- nothing out again.
ALTER TABLE own_channels ADD COLUMN laid_with TEXT NOT NULL DEFAULT '';
