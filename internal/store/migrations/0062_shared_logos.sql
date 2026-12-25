-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Schema 62: logos that many channels share (D179).
--
-- A source's logo that many of its channels share can be taken for a
-- placeholder, which gives way to every other logo: a setting,
-- logo_placeholders, that is off until the administrator turns it on. The
-- index finds the channels that share a logo without reading the others.
--
-- A logo chosen by hand from a pack is its picture's address
-- (channel_logo_matches says how it is made) in lineup_entries.logo, or in
-- own_channels.logo, where an address of the web was already.

CREATE INDEX channels_shared_logo ON channels (source_id, logo) WHERE logo <> '' AND missing_since IS NULL;
