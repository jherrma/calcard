package repository_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/jherrma/caldav-server/internal/domain/calendar"
)

// alarmIndexPostgresEnv names the DSN of a throwaway PostgreSQL database for the
// partial-index test; the PostgreSQL half is skipped when it is unset.
const alarmIndexPostgresEnv = "CALCARD_TEST_POSTGRES_DSN"

// postgresTestDSN returns the DSN of the throwaway PostgreSQL database, or
// skips the test when none is set. CI sets CALCARD_TEST_REQUIRE_POSTGRES as
// well, which turns that skip into a failure, so a job meant to run the
// PostgreSQL tests cannot pass by skipping them (#277, finding 15).
func postgresTestDSN(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv(alarmIndexPostgresEnv)
	if dsn == "" {
		if os.Getenv("CALCARD_TEST_REQUIRE_POSTGRES") != "" {
			t.Fatal(alarmIndexPostgresEnv + " not set, but CALCARD_TEST_REQUIRE_POSTGRES is")
		}
		t.Skip(alarmIndexPostgresEnv + " not set")
	}
	return dsn
}

const alarmBoundsQuery = "SELECT id FROM calendar_objects WHERE calendar_id IN (1, 2, 3) " +
	"AND alarm_last_at >= ? AND alarm_first_at <= ? AND deleted_at IS NULL"

// openPostgresTestSchema opens the database dsn names with search_path set to
// a schema of its own, created here and dropped with everything in it when the
// test ends, so a test never creates or drops tables in the database's own
// schemas (as has_overrides_migration_test.go does).
func openPostgresTestSchema(t *testing.T, dsn, prefix string) *gorm.DB {
	t.Helper()
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	schema := fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
	require.NoError(t, admin.Exec("CREATE SCHEMA "+schema).Error)
	t.Cleanup(func() {
		_ = admin.Exec("DROP SCHEMA " + schema + " CASCADE")
		if sqlDB, err := admin.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	scoped := dsn + " search_path=" + schema
	if strings.Contains(dsn, "://") {
		sep := "?"
		if strings.Contains(dsn, "?") {
			sep = "&"
		}
		scoped = dsn + sep + "search_path=" + schema
	}
	db, err := gorm.Open(postgres.Open(scoped), &gorm.Config{})
	require.NoError(t, err)
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	var current string
	require.NoError(t, db.Raw("SELECT current_schema()").Scan(&current).Error)
	require.Equal(t, schema, current, "tests must run in their own schema")
	return db
}

// seedAlarmRows fills calendar_objects with a few thousand rows of which one in
// twenty carries bounds, mostly in the past, as in production.
func seedAlarmRows(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.AutoMigrate(&calendar.CalendarObject{}))
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	rows := make([]calendar.CalendarObject, 0, 3000)
	for i := 0; i < 3000; i++ {
		o := calendar.CalendarObject{UUID: fmt.Sprintf("u-%05d", i), CalendarID: uint(i%40 + 1), Path: fmt.Sprintf("%d.ics", i),
			UID: fmt.Sprintf("uid-%d", i), ETag: "e", ComponentType: "VEVENT", ICalData: "x"}
		if i%20 == 0 {
			first := base.Add(time.Duration(i) * time.Hour)
			last := first.Add(time.Hour)
			o.AlarmFirstAt, o.AlarmLastAt = &first, &last
		}
		rows = append(rows, o)
	}
	require.NoError(t, db.CreateInBatches(rows, 200).Error)
}

func TestCalendarObjectAlarmIndexSQLite(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "idx.db")), &gorm.Config{})
	require.NoError(t, err)
	seedAlarmRows(t, db)

	var def string
	require.NoError(t, db.Raw("SELECT sql FROM sqlite_master WHERE type = 'index' AND name = 'idx_calobj_cal_alarm'").Scan(&def).Error)
	require.NotEmpty(t, def, "idx_calobj_cal_alarm exists")
	require.Contains(t, def, "WHERE alarm_last_at IS NOT NULL")
	var comp string
	require.NoError(t, db.Raw("SELECT sql FROM sqlite_master WHERE type = 'index' AND name = 'idx_calobj_cal_comp'").Scan(&comp).Error)
	require.Contains(t, comp, "`calendar_id`,`component_type`")

	require.NoError(t, db.Exec("ANALYZE").Error)
	from := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	var plan []struct {
		Detail string `gorm:"column:detail"`
	}
	require.NoError(t, db.Raw("EXPLAIN QUERY PLAN "+alarmBoundsQuery, from, from.Add(48*time.Hour)).Scan(&plan).Error)
	var all []string
	for _, p := range plan {
		all = append(all, p.Detail)
	}
	t.Logf("SQLite plan:\n%s", strings.Join(all, "\n"))
	require.Contains(t, strings.Join(all, "\n"), "idx_calobj_cal_alarm")
}

func TestCalendarObjectAlarmIndexPostgres(t *testing.T) {
	dsn := postgresTestDSN(t)
	db := openPostgresTestSchema(t, dsn, "alarmidx")
	seedAlarmRows(t, db)

	var def string
	require.NoError(t, db.Raw("SELECT indexdef FROM pg_indexes WHERE schemaname = current_schema() AND tablename = 'calendar_objects' AND indexname = 'idx_calobj_cal_alarm'").Scan(&def).Error)
	require.NotEmpty(t, def, "idx_calobj_cal_alarm exists")
	require.Contains(t, def, "WHERE (alarm_last_at IS NOT NULL)")

	require.NoError(t, db.Exec("ANALYZE calendar_objects").Error)
	from := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	var plan []string
	require.NoError(t, db.Raw("EXPLAIN "+alarmBoundsQuery, from, from.Add(48*time.Hour)).Scan(&plan).Error)
	t.Logf("PostgreSQL plan:\n%s", strings.Join(plan, "\n"))
	require.Contains(t, strings.Join(plan, "\n"), "idx_calobj_cal_alarm")
}
