package database

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/jherrma/caldav-server/internal/domain"
	"github.com/jherrma/caldav-server/internal/domain/calendar"
)

// hasOverridesPostgresEnv names the DSN of a throwaway PostgreSQL database
// (the variable the repository index tests read); the PostgreSQL half is
// skipped when it is unset. The test works in a schema of its own and drops it.
const hasOverridesPostgresEnv = "CALCARD_TEST_POSTGRES_DSN"

func TestHasOverridesUpgradeSQLite(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "upgrade.db")), &gorm.Config{})
	require.NoError(t, err)
	testHasOverridesUpgrade(t, db, func(def string) {
		assert.Contains(t, def, "WHERE has_overrides = true")
	}, "SELECT sql FROM sqlite_master WHERE type = 'index' AND name = ?")
}

func TestHasOverridesUpgradePostgres(t *testing.T) {
	dsn := os.Getenv(hasOverridesPostgresEnv)
	if dsn == "" {
		// CI sets CALCARD_TEST_REQUIRE_POSTGRES, so its PostgreSQL job cannot
		// pass by skipping (#277, finding 15).
		if os.Getenv("CALCARD_TEST_REQUIRE_POSTGRES") != "" {
			t.Fatal(hasOverridesPostgresEnv + " not set, but CALCARD_TEST_REQUIRE_POSTGRES is")
		}
		t.Skip(hasOverridesPostgresEnv + " not set")
	}
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	schema := fmt.Sprintf("hasov_%d", time.Now().UnixNano())
	require.NoError(t, admin.Exec("CREATE SCHEMA "+schema).Error)
	t.Cleanup(func() { _ = admin.Exec("DROP SCHEMA " + schema + " CASCADE") })
	db, err := gorm.Open(postgres.Open(dsn+" search_path="+schema), &gorm.Config{})
	require.NoError(t, err)
	testHasOverridesUpgrade(t, db, func(def string) {
		assert.Contains(t, def, "WHERE (has_overrides = true)")
	}, "SELECT indexdef FROM pg_indexes WHERE schemaname = current_schema() AND indexname = ?")
}

// testHasOverridesUpgrade stores rows the way a database before #269 held them
// (no has_overrides column), runs the schema migration that adds the column and
// its partial index, then backfillHasOverrides: only live rows whose iCalendar
// really has an override become true, nothing else is written, and the step
// runs once.
func testHasOverridesUpgrade(t *testing.T, db *gorm.DB, checkIndex func(def string), indexQuery string) {
	t.Helper()
	require.NoError(t, db.AutoMigrate(&calendar.CalendarObject{}, &domain.SystemSetting{}))
	m := db.Migrator()
	require.NoError(t, m.DropIndex(&calendar.CalendarObject{}, "idx_calobj_cal_overrides"))
	require.NoError(t, m.DropColumn(&calendar.CalendarObject{}, "has_overrides"))
	require.False(t, m.HasColumn(&calendar.CalendarObject{}, "has_overrides"))

	old := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	const master = "BEGIN:VEVENT\r\nUID:%[1]s\r\nDTSTART:20260101T100000Z\r\nDTEND:20260101T110000Z\r\nRRULE:FREQ=DAILY\r\nEND:VEVENT\r\n"
	const override = "BEGIN:VEVENT\r\nUID:%[1]s\r\nRECURRENCE-ID:20260102T100000Z\r\nDTSTART:20260301T100000Z\r\nDTEND:20260301T110000Z\r\nEND:VEVENT\r\n"
	seeded := map[string]string{}
	seed := func(uuid, body string) {
		t.Helper()
		data := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//test//EN\r\n" + fmt.Sprintf(body, uuid) + "END:VCALENDAR\r\n"
		seeded[uuid] = data
		require.NoError(t, db.Omit("has_overrides").Create(&calendar.CalendarObject{UUID: uuid, CalendarID: 1, Path: uuid + ".ics",
			UID: uuid, ETag: "etag-" + uuid, ComponentType: calendar.ComponentEvent, ICalData: data,
			ContentLength: len(data), CreatedAt: old, UpdatedAt: old}).Error)
	}
	seed("series", master+override)
	seed("plain", master)
	seed("orphan", override)
	seed("lower", "BEGIN:VEVENT\r\nUID:%[1]s\r\nrecurrence-id:20260102T100000Z\r\nDTSTART:20260301T100000Z\r\nEND:VEVENT\r\n")
	seed("mention", "BEGIN:VEVENT\r\nUID:%[1]s\r\nDTSTART:20260101T100000Z\r\nSUMMARY:no RECURRENCE-ID here\r\nEND:VEVENT\r\n")
	seed("broken", "BEGIN:VEVENT\r\nUID:%[1]s\r\nRECURRENCE-ID:20260102T100000Z\r\n")
	seed("deleted", master+override)
	require.NoError(t, db.Where("uuid = ?", "deleted").Delete(&calendar.CalendarObject{}).Error)
	const bulk = 250 // more than one migrationBatchSize round
	for i := 0; i < bulk; i++ {
		seed(fmt.Sprintf("bulk-%03d", i), master+override)
	}

	// The schema migration adds the column as false for every row, and the
	// partial index.
	require.NoError(t, db.AutoMigrate(&calendar.CalendarObject{}))
	var trueRows int64
	require.NoError(t, db.Unscoped().Model(&calendar.CalendarObject{}).Where("has_overrides = ?", true).Count(&trueRows).Error)
	assert.Zero(t, trueRows)
	var def string
	require.NoError(t, db.Raw(indexQuery, "idx_calobj_cal_overrides").Scan(&def).Error)
	require.NotEmpty(t, def, "idx_calobj_cal_overrides exists")
	checkIndex(def)

	require.NoError(t, backfillHasOverrides(db, time.Now().UTC()))
	get := func(uuid string) calendar.CalendarObject {
		t.Helper()
		var o calendar.CalendarObject
		require.NoError(t, db.Unscoped().Where("uuid = ?", uuid).First(&o).Error)
		return o
	}
	for uuid, want := range map[string]bool{
		"series": true, "orphan": true, "lower": true, "bulk-000": true, fmt.Sprintf("bulk-%03d", bulk-1): true,
		"plain": false, "mention": false, "broken": false, "deleted": false,
	} {
		assert.Equal(t, want, get(uuid).HasOverrides, uuid)
	}
	for uuid, data := range seeded {
		o := get(uuid)
		assert.Equal(t, "etag-"+uuid, o.ETag, uuid)
		assert.True(t, o.UpdatedAt.Equal(old), "%s updated_at = %v", uuid, o.UpdatedAt)
		assert.Equal(t, data, o.ICalData, uuid)
	}

	// One-shot: once marked, a row reset to false stays false.
	require.NoError(t, db.Model(&calendar.CalendarObject{}).Where("uuid = ?", "series").UpdateColumn("has_overrides", false).Error)
	require.NoError(t, backfillHasOverrides(db, time.Now().UTC()))
	assert.False(t, get("series").HasOverrides, "the second run reads nothing")
	var markers int64
	require.NoError(t, db.Model(&domain.SystemSetting{}).Where("key = ?", backfillHasOverridesMarkerKey).Count(&markers).Error)
	assert.EqualValues(t, 1, markers)
}
