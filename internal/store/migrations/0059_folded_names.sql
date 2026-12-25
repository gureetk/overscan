-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Schema 59: the names of films, series and programmes as searches compare
-- them, in lower case and without accents (D176).
--
-- folded is '' for a name in ASCII, in which a search finds the same
-- without it. fold_name is Overscan's own function (fold.go).

ALTER TABLE titles ADD COLUMN folded TEXT NOT NULL DEFAULT '';
ALTER TABLE programmes ADD COLUMN folded TEXT NOT NULL DEFAULT '';
ALTER TABLE guide_programmes ADD COLUMN folded TEXT NOT NULL DEFAULT '';

UPDATE titles SET folded = fold_name(name) WHERE name GLOB '*[^ -~]*';
UPDATE programmes SET folded = fold_name(title) WHERE title GLOB '*[^ -~]*';
UPDATE guide_programmes SET folded = fold_name(title) WHERE title GLOB '*[^ -~]*';
