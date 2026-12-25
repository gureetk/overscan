-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Schema 62: one poster for each film and series (D179).
--
-- poster_found is the poster that a title's details name, as its source gave
-- them when the title was opened. poster_shown is the one that every device
-- and player is given, chosen as a list is read, as details come in and as a
-- picture turns out not to load: the list's, the details', TMDB's, or none.
-- For an Xtream server's or a Stalker portal's title, a poster that ten or
-- more titles of the source share is a placeholder and never shown, and one
-- that did not load gives way to the next.
--
-- The details of a portal's title only repeat what its page said, so they
-- name no poster of their own.

ALTER TABLE titles ADD COLUMN poster_found TEXT NOT NULL DEFAULT '';
ALTER TABLE titles ADD COLUMN poster_shown TEXT NOT NULL DEFAULT '';

UPDATE titles SET poster_found = json_extract(details, '$.poster')
    WHERE json_type(details, '$.poster') = 'text'
        AND source_id NOT IN (SELECT id FROM sources WHERE type = 'stalker');

CREATE INDEX titles_by_poster_found ON titles (source_id, kind, poster_found) WHERE poster_found <> '';

UPDATE titles SET poster_shown = CASE WHEN poster <> '' THEN poster ELSE poster_found END
    WHERE source_id NOT IN (SELECT id FROM sources WHERE type IN ('xtream', 'stalker'));

WITH shared AS MATERIALIZED (
    SELECT source_id, kind, address FROM (
        SELECT source_id, kind, poster AS address FROM titles WHERE missing_since IS NULL AND poster <> ''
        UNION ALL
        SELECT source_id, kind, poster_found FROM titles
            WHERE missing_since IS NULL AND poster_found <> '' AND poster_found <> poster)
    GROUP BY source_id, kind, address HAVING count(*) >= 10)
UPDATE titles AS t SET poster_shown = CASE
        WHEN t.poster <> '' AND (t.source_id, t.kind, t.poster) NOT IN (SELECT source_id, kind, address FROM shared)
                AND (t.source_id, t.poster) NOT IN (SELECT source_id, address FROM picture_checks) THEN t.poster
        WHEN t.poster_found <> '' AND (t.source_id, t.kind, t.poster_found) NOT IN (SELECT source_id, kind, address FROM shared)
                AND (t.source_id, t.poster_found) NOT IN (SELECT source_id, address FROM picture_checks) THEN t.poster_found
        WHEN t.poster_fill <> '' THEN t.poster_fill
        WHEN (t.source_id, t.kind, t.poster) NOT IN (SELECT source_id, kind, address FROM shared) THEN t.poster
        ELSE '' END
    WHERE t.source_id IN (SELECT id FROM sources WHERE type IN ('xtream', 'stalker'));
