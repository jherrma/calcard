package database

import (
	"fmt"
	"strings"
	"testing"

	"github.com/jherrma/caldav-server/internal/config"
	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/jherrma/caldav-server/internal/domain/calendar"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// queryPlan answers EXPLAIN QUERY PLAN for the SQL GORM runs for q.
func queryPlan(t *testing.T, db *gorm.DB, q func(tx *gorm.DB) *gorm.DB) string {
	t.Helper()
	sql := db.ToSQL(q)
	var rows []struct {
		Detail string
	}
	require.NoError(t, db.Raw("EXPLAIN QUERY PLAN "+sql).Scan(&rows).Error)
	parts := make([]string, 0, len(rows))
	for _, r := range rows {
		parts = append(parts, r.Detail)
	}
	return strings.Join(parts, " | ")
}

// TestPathIndexes (#268, finding 2): an existing database whose objects share
// paths (soft-deleted and live duplicates) gains the (collection, path)
// indexes on the next AutoMigrate, the path lookups of the repositories use
// them, also after the boot-time Optimize, and Optimize writes statistics.
func TestPathIndexes(t *testing.T) {
	db, err := New(&config.Config{DataDir: t.TempDir(), Database: config.DatabaseConfig{Driver: "sqlite"}})
	require.NoError(t, err)
	defer db.Close()
	gdb := db.DB()

	// The schema before #268 (the new indexes dropped again), holding rows an
	// index must cope with: soft-deleted and live objects sharing a path. One
	// connection, so foreign_keys=OFF holds for the seeding.
	sqlDB, err := gdb.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.Migrate(Models()...))
	require.NoError(t, gdb.Migrator().DropIndex(&calendar.CalendarObject{}, "idx_calobj_cal_path"))
	require.NoError(t, gdb.Migrator().DropIndex(&addressbook.AddressObject{}, "idx_addrobj_book_path"))
	require.NoError(t, gdb.Exec("PRAGMA foreign_keys = OFF").Error)
	var objs []calendar.CalendarObject
	var cards []addressbook.AddressObject
	for i := 0; i < 3000; i++ {
		objs = append(objs, calendar.CalendarObject{UUID: fmt.Sprintf("c-%d", i), CalendarID: uint(i%30 + 1), Path: fmt.Sprintf("%d.ics", i%2900), UID: fmt.Sprint(i), ETag: "e", ComponentType: "VEVENT", ICalData: "x"})
		cards = append(cards, addressbook.AddressObject{UUID: fmt.Sprintf("a-%d", i), AddressBookID: uint(i%30 + 1), Path: fmt.Sprintf("%d.vcf", i%2900), UID: fmt.Sprint(i), ETag: "e", VCardData: "x", VCardVersion: "3.0"})
	}
	require.NoError(t, gdb.Omit("Calendar", "AddressBook").CreateInBatches(objs, 500).Error)
	require.NoError(t, gdb.Omit("AddressBook").CreateInBatches(cards, 500).Error)
	require.NoError(t, gdb.Exec("UPDATE calendar_objects SET deleted_at = CURRENT_TIMESTAMP WHERE id % 7 = 0").Error)
	require.NoError(t, gdb.Exec("PRAGMA foreign_keys = ON").Error)

	require.NoError(t, db.Migrate(Models()...))
	assert.True(t, gdb.Migrator().HasIndex(&calendar.CalendarObject{}, "idx_calobj_cal_path"))
	assert.True(t, gdb.Migrator().HasIndex(&addressbook.AddressObject{}, "idx_addrobj_book_path"))

	byPath := func(tx *gorm.DB) *gorm.DB {
		var o calendar.CalendarObject
		return tx.Where("calendar_id = ? AND path = ?", 3, "42.ics").First(&o)
	}
	cardByPath := func(tx *gorm.DB) *gorm.DB {
		var o addressbook.AddressObject
		return tx.Where("address_book_id = ? AND path = ?", 3, "42.vcf").First(&o)
	}
	etags := func(tx *gorm.DB) *gorm.DB {
		var rows []struct{ Path, ETag string }
		return tx.Model(&calendar.CalendarObject{}).Select("path", "e_tag").Where("calendar_id = ? AND path IN ?", 3, []string{"1.ics", "2.ics"}).Find(&rows)
	}
	check := func(stage string) {
		assert.Contains(t, queryPlan(t, gdb, byPath), "idx_calobj_cal_path (calendar_id=? AND path=?)", stage)
		assert.Contains(t, queryPlan(t, gdb, cardByPath), "idx_addrobj_book_path (address_book_id=? AND path=?)", stage)
		assert.Contains(t, queryPlan(t, gdb, etags), "idx_calobj_cal_path (calendar_id=? AND path=?)", stage)
	}
	check("without statistics")

	require.NoError(t, Optimize(gdb))
	var stats int64
	require.NoError(t, gdb.Raw("SELECT COUNT(*) FROM sqlite_stat1 WHERE tbl = 'calendar_objects'").Scan(&stats).Error)
	assert.Positive(t, stats, "Optimize must analyze the object tables")
	check("after Optimize")
}

// TestSyncTokenIndexes (#268, finding 6): the lookup of a client's sync token
// searches the composite (collection, sync_token) index of both change logs by
// both columns, with and without statistics.
func TestSyncTokenIndexes(t *testing.T) {
	db, err := New(&config.Config{DataDir: t.TempDir(), Database: config.DatabaseConfig{Driver: "sqlite"}})
	require.NoError(t, err)
	defer db.Close()
	gdb := db.DB()
	require.NoError(t, db.Migrate(Models()...))
	sqlDB, err := gdb.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, gdb.Exec("PRAGMA foreign_keys = OFF").Error)
	var cals []calendar.SyncChangeLog
	var books []addressbook.SyncChangeLog
	for i := 0; i < 2000; i++ {
		cals = append(cals, calendar.SyncChangeLog{CalendarID: uint(i%4 + 1), ResourcePath: "p", ChangeType: "created", SyncToken: fmt.Sprintf("t-%d", i)})
		books = append(books, addressbook.SyncChangeLog{AddressBookID: uint(i%4 + 1), ResourcePath: "p", ChangeType: "created", SyncToken: fmt.Sprintf("t-%d", i)})
	}
	require.NoError(t, gdb.CreateInBatches(cals, 500).Error)
	require.NoError(t, gdb.CreateInBatches(books, 500).Error)

	check := func(stage string) {
		assert.Contains(t, queryPlan(t, gdb, func(tx *gorm.DB) *gorm.DB {
			var row calendar.SyncChangeLog
			return tx.Where("calendar_id = ? AND sync_token = ?", 3, "t-42").First(&row)
		}), "idx_sync_log_cal_token (calendar_id=? AND sync_token=?)", stage)
		assert.Contains(t, queryPlan(t, gdb, func(tx *gorm.DB) *gorm.DB {
			var row addressbook.SyncChangeLog
			return tx.Where("address_book_id = ? AND sync_token = ?", 3, "t-42").First(&row)
		}), "idx_ab_sync_log_book_token (address_book_id=? AND sync_token=?)", stage)
	}
	check("without statistics")
	require.NoError(t, Optimize(gdb))
	check("after Optimize")
}
