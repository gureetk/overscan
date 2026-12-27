-- SPDX-License-Identifier: AGPL-3.0-or-later

-- Schema 69: the last change that a read of a source found in what it brings
-- (D191), so that the administrator can tell what came and what went: when,
-- how many channels, films or series were new to the list, and how many left
-- it. changed_at is NULL until a read after the first finds one.

ALTER TABLE sources ADD COLUMN changed_at TEXT;
ALTER TABLE sources ADD COLUMN changed_new INTEGER NOT NULL DEFAULT 0 CHECK (changed_new >= 0);
ALTER TABLE sources ADD COLUMN changed_gone INTEGER NOT NULL DEFAULT 0 CHECK (changed_gone >= 0);

ALTER TABLE library_reads ADD COLUMN changed_at TEXT;
ALTER TABLE library_reads ADD COLUMN changed_new INTEGER NOT NULL DEFAULT 0 CHECK (changed_new >= 0);
ALTER TABLE library_reads ADD COLUMN changed_gone INTEGER NOT NULL DEFAULT 0 CHECK (changed_gone >= 0);
