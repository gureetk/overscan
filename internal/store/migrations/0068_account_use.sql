-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Schema 68: when an account's login, and the addresses of its playlist and
-- guide, were last used (D190), so that the administrator can tell which TV
-- apps still use them. NULL until the next use.

ALTER TABLE accounts ADD COLUMN login_used_at TEXT;
ALTER TABLE accounts ADD COLUMN links_used_at TEXT;
