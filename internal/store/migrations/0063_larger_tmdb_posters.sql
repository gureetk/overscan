-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Schema 63: TMDB's posters at 500 pixels wide instead of 342, for players
-- that draw them larger than boxes do (D182). TMDB gives each picture at
-- both widths, so only the addresses change, and nothing is looked up again.

UPDATE tmdb_titles
    SET details = replace(details, 'https://image.tmdb.org/t/p/w342/', 'https://image.tmdb.org/t/p/w500/')
    WHERE instr(details, 'https://image.tmdb.org/t/p/w342/') > 0;

UPDATE titles SET
        poster_shown = CASE WHEN poster_shown = poster_fill
            THEN replace(poster_fill, 'https://image.tmdb.org/t/p/w342/', 'https://image.tmdb.org/t/p/w500/')
            ELSE poster_shown END,
        poster_fill = replace(poster_fill, 'https://image.tmdb.org/t/p/w342/', 'https://image.tmdb.org/t/p/w500/')
    WHERE poster_fill LIKE 'https://image.tmdb.org/t/p/w342/%';

-- A film or series in a folder keeps TMDB's poster as the one that its
-- details name.
UPDATE titles SET
        poster_shown = CASE WHEN poster_shown = poster_found
            THEN replace(poster_found, 'https://image.tmdb.org/t/p/w342/', 'https://image.tmdb.org/t/p/w500/')
            ELSE poster_shown END,
        poster_found = replace(poster_found, 'https://image.tmdb.org/t/p/w342/', 'https://image.tmdb.org/t/p/w500/')
    WHERE poster_found LIKE 'https://image.tmdb.org/t/p/w342/%'
        AND source_id IN (SELECT id FROM sources WHERE type = 'folder');
