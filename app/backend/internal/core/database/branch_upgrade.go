package database

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// branchUpgrade moves this fork's own migration out of the way of upstream's.
// The fork ran it under a number upstream later gave to another step, so that
// data would skip upstream's step and then add the column twice. Only the
// pending list changes, so migrate still takes its backup first. The fork's
// number can change again, so only the name is matched.
func branchUpgrade(db *sql.DB, label string, ms, pending []migration) ([]migration, error) {
	own := func(m migration) bool { return strings.HasSuffix(m.name, "_partial_tracks.sql") }
	if label != "main" || !slices.ContainsFunc(ms, own) {
		return pending, nil
	}
	var v int
	var name string
	err := db.QueryRow(`SELECT version, name FROM schema_migrations WHERE name LIKE '%\_partial\_tracks.sql' ESCAPE '\'
		ORDER BY version DESC LIMIT 1`).Scan(&v, &name)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	// Upstream's step at that number runs after all, and takes the old row with it
	// in its own transaction.
	if i := slices.IndexFunc(ms, func(m migration) bool { return m.version == v }); i >= 0 && ms[i].name != name {
		redo := ms[i]
		redo.sql = fmt.Sprintf("DELETE FROM schema_migrations WHERE version = %d AND name = '%s';\n%s", v, strings.ReplaceAll(name, "'", "''"), redo.sql)
		pending = append([]migration{redo}, pending...)
	}
	// The column alone says the fork's step already ran: the old row is gone when
	// an update was cut off after the step above.
	var column int
	if err := db.QueryRow("SELECT count(*) FROM pragma_table_info('downloads') WHERE name = 'partial_tracks'").Scan(&column); err != nil {
		return nil, err
	}
	if column > 0 {
		for i := range pending {
			if own(pending[i]) {
				pending[i].sql = "SELECT 1;" // recorded under its number, nothing to change
			}
		}
	}
	return pending, nil
}
