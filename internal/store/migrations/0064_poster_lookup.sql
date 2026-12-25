-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Schema 64: looking up posters in the background (D183).
--
-- sources.poster_lookup says whether Overscan asks an Xtream server for the
-- details of the films and series that have no poster of their own, one at a
-- time; off until the administrator turns it on. titles.looked_up_at is when
-- it last asked about a title so, NULL if it never did.

ALTER TABLE sources ADD COLUMN poster_lookup INTEGER NOT NULL DEFAULT 0 CHECK (poster_lookup IN (0, 1));

ALTER TABLE titles ADD COLUMN looked_up_at TEXT;
