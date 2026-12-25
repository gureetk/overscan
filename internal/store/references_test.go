// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import "testing"

// SQLite looks for the rows that refer to a row whenever one goes, and
// reads the whole table for them unless an index starts with the column that
// refers. An index of the rows alone that refer to something will do, as
// SQLite looks for nothing else.
func TestReferencesAreIndexed(t *testing.T) {
	// Small tables, that refer to rows that seldom go.
	small := map[string]bool{
		"accounts.theme_id":           true,
		"devices.profile_id":          true,
		"lineup_categories.source_id": true,
		"profiles.theme_id":           true,
	}
	s := openTest(t, newPath(t))
	rows, err := s.db.Query(`
		SELECT m.name || '.' || f."from"
		FROM sqlite_master m, pragma_foreign_key_list(m.name) f
		WHERE m.type = 'table' AND f.seq = 0
			AND NOT EXISTS (SELECT 1 FROM pragma_table_info(m.name) c WHERE c.name = f."from" AND c.pk = 1)
			AND NOT EXISTS (
				SELECT 1 FROM pragma_index_list(m.name) i, pragma_index_info(i.name) c
				WHERE c.seqno = 0 AND c.name = f."from" AND (i.partial = 0 OR EXISTS (
					SELECT 1 FROM sqlite_master p
					WHERE p.name = i.name AND p.sql LIKE '% WHERE ' || c.name || ' IS NOT NULL')))
		ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var column string
		if err := rows.Scan(&column); err != nil {
			t.Fatal(err)
		}
		if !small[column] {
			t.Errorf("no index starts with %s", column)
		}
		delete(small, column)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for column := range small {
		t.Errorf("%s has an index, or is gone: take it off the list", column)
	}
}
