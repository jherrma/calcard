package database

import "gorm.io/gorm"

// sqliteOptimize is PRAGMA optimize with 0x10000 added to the default mask:
// check every table, not only those this connection has used, and run ANALYZE
// (with an analysis limit, so it stays quick) on those whose statistics are
// missing or out of date (SQLite 3.46+; mattn/go-sqlite3 bundles a newer one).
const sqliteOptimize = "PRAGMA optimize=0x10002"

// Optimize refreshes the query planner's statistics at boot (#268, finding 2).
// Without statistics SQLite guesses index selectivity, and it used to answer
// a lookup by (calendar_id, path) through the deleted_at index, which holds
// every live object of the server. It is cheap: tables whose statistics are
// current are skipped. PostgreSQL keeps its own statistics (autovacuum's
// ANALYZE), so it does nothing there.
func Optimize(db *gorm.DB) error {
	if db.Dialector.Name() != "sqlite" {
		return nil
	}
	return db.Exec(sqliteOptimize).Error
}
