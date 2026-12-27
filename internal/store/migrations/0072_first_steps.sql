-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Schema 72: the first steps (D200), which the admin's Home shows on a new
-- server until its administrator is through with them. A server that has a
-- source, or that a device has reached, is not new.
INSERT OR REPLACE INTO settings (key, value)
SELECT 'first_steps', 'done' WHERE EXISTS (SELECT 1 FROM sources) OR EXISTS (SELECT 1 FROM devices);
