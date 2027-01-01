-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Schema 74: reading categories of a Stalker portal's films and series ahead
-- (D204).
--
-- source_categories.ahead says that the administrator picked a portal's
-- category for players, which take whole lists: Overscan reads it in the
-- background, a page at a time. None is picked until somebody does.
ALTER TABLE source_categories ADD COLUMN ahead INTEGER NOT NULL DEFAULT 0 CHECK (ahead IN (0, 1));

-- How far that is with a category. ahead_from is when the reading of the
-- whole of it that is under way began, NULL if none is: a page read since
-- then need not be read for it again. ahead_at is when it was last read
-- whole, and ahead_checked when it was last looked at for changes.
-- ahead_total is how many items it then held, with the new ones read since.
ALTER TABLE library_categories ADD COLUMN ahead_from TEXT;
ALTER TABLE library_categories ADD COLUMN ahead_at TEXT;
ALTER TABLE library_categories ADD COLUMN ahead_checked TEXT;
ALTER TABLE library_categories ADD COLUMN ahead_total INTEGER CHECK (ahead_total IS NULL OR ahead_total >= 0);

-- Whether a page that was read ahead lacks some of its titles, which have
-- their places on another shelf or moved on as new ones came: it is read
-- again when a device asks for it.
ALTER TABLE portal_pages ADD COLUMN partial INTEGER NOT NULL DEFAULT 0 CHECK (partial IN (0, 1));

-- The titles that the pages of a portal's category listed, and when one last
-- did. A title has its place on one shelf, titles.category_id, where a box
-- finds it, and can be listed in several categories.
CREATE TABLE portal_titles (
    category_id INTEGER NOT NULL REFERENCES library_categories (id) ON DELETE CASCADE,
    title_id    INTEGER NOT NULL REFERENCES titles (id) ON DELETE CASCADE,
    seen_at     TEXT    NOT NULL,
    PRIMARY KEY (category_id, title_id)
) STRICT, WITHOUT ROWID;

CREATE INDEX portal_titles_by_title ON portal_titles (title_id);

-- What boxes read until now is listed on the shelf where it is.
INSERT INTO portal_titles (category_id, title_id, seen_at)
SELECT t.category_id, t.id, '1970-01-01T00:00:00Z'
FROM titles t JOIN sources s ON s.id = t.source_id
WHERE s.type = 'stalker' AND t.category_id IS NOT NULL AND t.position > 0 AND t.missing_since IS NULL;
