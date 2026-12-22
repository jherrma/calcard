package database

import "gorm.io/gorm"

// sqliteOptimize is PRAGMA optimize with the mask 0x10002, the value the
// SQLite documentation recommends when a long-lived connection opens: 0x00002
// runs ANALYZE on the tables that might benefit (statistics missing, or the
// row count changed tenfold since the last ANALYZE), and 0x10000 checks every
// table, not only those this connection has used. Unlike the default mask
// (0xfffe), it does not set 0x00010, so no temporary analysis_limit applies:
// a table that needs statistics is analyzed in full. Current statistics make
// it a near no-op (SQLite 3.46+; mattn/go-sqlite3 bundles a newer one).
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
