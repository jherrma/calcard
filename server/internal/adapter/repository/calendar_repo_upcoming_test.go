package repository_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/jherrma/caldav-server/internal/adapter/repository"
	"github.com/jherrma/caldav-server/internal/domain/calendar"
)

// upcomingObject stores an event object built from body (VEVENT components)
// with every denormalized column derived as the writers derive them.
func upcomingObject(t *testing.T, db *gorm.DB, calID uint, uuid, body string) *calendar.CalendarObject {
	t.Helper()
	o := &calendar.CalendarObject{UUID: uuid, CalendarID: calID, Path: uuid + ".ics", ETag: "e",
		ICalData: "BEGIN:VCALENDAR\r\nVERSION:2.0\r\n" + body + "END:VCALENDAR\r\n"}
	require.NoError(t, o.PopulateDenormFieldsFromICal())
	require.NoError(t, db.Create(o).Error)
	return o
}

func vevent(uid, start, end, extra string) string {
	return "BEGIN:VEVENT\r\nUID:" + uid + "\r\nDTSTART:" + start + "\r\nDTEND:" + end + "\r\n" + extra + "END:VEVENT\r\n"
}

func objectUUIDs(objs []*calendar.CalendarObject) []string {
	out := make([]string, 0, len(objs))
	for _, o := range objs {
		out = append(out, o.UUID)
	}
	return out
}

// TestUpcomingCandidates (#269): which objects GET /events/upcoming reads as
// series (expanded in full) and as singles (paged by start), with no LIKE over
// i_cal_data.
func TestUpcomingCandidates(t *testing.T) {
	db := newFeedDB(t)
	repo := repository.NewCalendarRepository(db)
	ctx := context.Background()
	from := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)

	upcomingObject(t, db, 1, "single-b", vevent("b", "20270103T090000Z", "20270103T100000Z", ""))
	upcomingObject(t, db, 1, "single-a", vevent("a", "20270102T090000Z", "20270102T100000Z", ""))
	upcomingObject(t, db, 1, "single-a2", vevent("a2", "20270102T090000Z", "20270102T093000Z", ""))
	upcomingObject(t, db, 1, "ongoing", vevent("ongoing", "20270101T110000Z", "20270101T130000Z", ""))
	upcomingObject(t, db, 1, "ends-at-from", vevent("eaf", "20270101T110000Z", "20270101T120000Z", ""))
	upcomingObject(t, db, 1, "past", vevent("past", "20261201T090000Z", "20261201T100000Z", ""))
	upcomingObject(t, db, 1, "running", vevent("running", "20200101T090000Z", "20200101T100000Z", "RRULE:FREQ=WEEKLY\r\n"))
	upcomingObject(t, db, 1, "ended", vevent("ended", "20200101T090000Z", "20200101T100000Z", "RRULE:FREQ=DAILY;COUNT=3\r\n"))
	upcomingObject(t, db, 1, "ended-overridden", vevent("eo", "20200101T090000Z", "20200101T100000Z", "RRULE:FREQ=DAILY;COUNT=3\r\n")+
		vevent("eo", "20270301T090000Z", "20270301T100000Z", "RECURRENCE-ID:20200102T090000Z\r\n"))
	// A single master whose one occurrence was moved into the past: its
	// indexed times say "upcoming", its occurrence does not. Not a single.
	upcomingObject(t, db, 1, "single-moved", vevent("sm", "20270105T090000Z", "20270105T100000Z", "")+
		vevent("sm", "20261101T090000Z", "20261101T100000Z", "RECURRENCE-ID:20270105T090000Z\r\n"))
	upcomingObject(t, db, 1, "orphan", vevent("orphan", "20261101T090000Z", "20261101T100000Z", "RECURRENCE-ID:20261101T090000Z\r\n"))
	upcomingObject(t, db, 2, "other-calendar", vevent("oc", "20270102T090000Z", "20270102T100000Z", ""))
	deleted := upcomingObject(t, db, 1, "deleted", vevent("del", "20270102T090000Z", "20270102T100000Z", ""))
	require.NoError(t, db.Delete(deleted).Error)
	task := &calendar.CalendarObject{UUID: "task", CalendarID: 1, Path: "task.ics", ETag: "e",
		ICalData: "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VTODO\r\nUID:t\r\nDTSTART:20270102T090000Z\r\nDUE:20270102T100000Z\r\nEND:VTODO\r\nEND:VCALENDAR\r\n"}
	require.NoError(t, task.PopulateDenormFieldsFromICal())
	require.NoError(t, db.Create(task).Error)

	series, err := repo.UpcomingSeries(ctx, []uint{1}, from)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"running", "ended-overridden", "single-moved", "orphan"}, objectUUIDs(series))

	singles, err := repo.UpcomingSingles(ctx, []uint{1}, from, 0, 100)
	require.NoError(t, err)
	assert.Equal(t, []string{"ongoing", "single-a", "single-a2", "single-b"}, objectUUIDs(singles), "by start_time, then id")

	page, err := repo.UpcomingSingles(ctx, []uint{1}, from, 1, 2)
	require.NoError(t, err)
	assert.Equal(t, []string{"single-a", "single-a2"}, objectUUIDs(page))

	for _, ids := range [][]uint{nil, {}} {
		got, err := repo.UpcomingSeries(ctx, ids, from)
		require.NoError(t, err)
		assert.Empty(t, got)
		got, err = repo.UpcomingSingles(ctx, ids, from, 0, 10)
		require.NoError(t, err)
		assert.Empty(t, got)
	}
}

// sqlCapture is a GORM logger that keeps every statement with its arguments
// inlined, so the index tests can EXPLAIN exactly what the repository runs.
type sqlCapture struct {
	logger.Interface
	statements []string
}

func (c *sqlCapture) LogMode(logger.LogLevel) logger.Interface { return c }

func (c *sqlCapture) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	sql, _ := fc()
	c.statements = append(c.statements, sql)
}

// seedUpcomingRows fills calendar_objects like a real installation: thousands
// of finished single events over 40 calendars, a few series, fewer overrides.
func seedUpcomingRows(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.AutoMigrate(&calendar.CalendarObject{}))
	base := time.Date(2020, 1, 1, 9, 0, 0, 0, time.UTC)
	rows := make([]calendar.CalendarObject, 0, 4000)
	for i := 0; i < 4000; i++ {
		start := base.Add(time.Duration(i) * 6 * time.Hour)
		end := start.Add(time.Hour)
		o := calendar.CalendarObject{UUID: fmt.Sprintf("u-%05d", i), CalendarID: uint(i%40 + 1), Path: fmt.Sprintf("%d.ics", i),
			UID: fmt.Sprintf("uid-%d", i), ETag: "e", ComponentType: "VEVENT", ICalData: "x", StartTime: &start, EndTime: &end}
		if i%50 == 0 {
			rec := end.Add(90 * 24 * time.Hour)
			o.RecurrenceEndTime = &rec
		}
		if i%200 == 0 {
			o.HasOverrides = true
		}
		rows = append(rows, o)
	}
	require.NoError(t, db.CreateInBatches(rows, 200).Error)
}

// upcomingStatements runs the repository's two upcoming queries on db and
// returns their SQL: the running-series query, the overrides query and the
// singles page.
func upcomingStatements(t *testing.T, db *gorm.DB) []string {
	t.Helper()
	capture := &sqlCapture{Interface: logger.Discard}
	repo := repository.NewCalendarRepository(db.Session(&gorm.Session{Logger: capture}))
	from := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	ids := []uint{1, 2, 3}
	_, err := repo.UpcomingSeries(context.Background(), ids, from)
	require.NoError(t, err)
	_, err = repo.UpcomingSingles(context.Background(), ids, from, 0, 8)
	require.NoError(t, err)
	require.Len(t, capture.statements, 3)
	for _, s := range capture.statements {
		assert.NotContains(t, strings.ToUpper(s), "LIKE", "no scan of i_cal_data")
	}
	return capture.statements
}

func TestUpcomingIndexesSQLite(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "upcoming.db")), &gorm.Config{})
	require.NoError(t, err)
	seedUpcomingRows(t, db)
	for name, want := range map[string]string{
		"idx_calobj_cal_overrides": "WHERE has_overrides = true",
		"idx_calobj_cal_recur_end": "WHERE recurrence_end_time IS NOT NULL",
		"idx_calobj_cal_end":       "WHERE recurrence_end_time IS NULL",
	} {
		var def string
		require.NoError(t, db.Raw("SELECT sql FROM sqlite_master WHERE type = 'index' AND name = ?", name).Scan(&def).Error)
		require.NotEmpty(t, def, name)
		assert.Contains(t, def, want, name)
	}
	require.NoError(t, db.Exec("ANALYZE").Error)
	statements := upcomingStatements(t, db)
	for i, want := range []string{"idx_calobj_cal_recur_end", "idx_calobj_cal_overrides", "idx_calobj_cal_end"} {
		var plan []struct {
			Detail string `gorm:"column:detail"`
		}
		require.NoError(t, db.Raw("EXPLAIN QUERY PLAN "+statements[i]).Scan(&plan).Error)
		var lines []string
		for _, p := range plan {
			lines = append(lines, p.Detail)
		}
		t.Logf("SQLite plan for %s:\n%s", statements[i], strings.Join(lines, "\n"))
		assert.Contains(t, strings.Join(lines, "\n"), want)
	}
}

func TestUpcomingIndexesPostgres(t *testing.T) {
	dsn := os.Getenv(alarmIndexPostgresEnv)
	if dsn == "" {
		t.Skip(alarmIndexPostgresEnv + " not set")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.Exec("DROP TABLE IF EXISTS calendar_objects").Error)
	t.Cleanup(func() { _ = db.Exec("DROP TABLE IF EXISTS calendar_objects") })
	seedUpcomingRows(t, db)
	for name, want := range map[string]string{
		"idx_calobj_cal_overrides": "WHERE (has_overrides = true)",
		"idx_calobj_cal_recur_end": "WHERE (recurrence_end_time IS NOT NULL)",
		"idx_calobj_cal_end":       "(calendar_id, end_time) WHERE (recurrence_end_time IS NULL)",
	} {
		var def string
		require.NoError(t, db.Raw("SELECT indexdef FROM pg_indexes WHERE tablename = 'calendar_objects' AND indexname = ?", name).Scan(&def).Error)
		require.NotEmpty(t, def, name)
		assert.Contains(t, def, want, name)
	}
	require.NoError(t, db.Exec("ANALYZE calendar_objects").Error)
	statements := upcomingStatements(t, db)
	for i, want := range []string{"idx_calobj_cal_recur_end", "idx_calobj_cal_overrides", "idx_calobj_cal_end"} {
		var plan []string
		require.NoError(t, db.Raw("EXPLAIN "+statements[i]).Scan(&plan).Error)
		t.Logf("PostgreSQL plan for %s:\n%s", statements[i], strings.Join(plan, "\n"))
		assert.Contains(t, strings.Join(plan, "\n"), want)
	}
}
