package repository_test

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jherrma/caldav-server/internal/adapter/repository"
	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/jherrma/caldav-server/internal/domain/calendar"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// duringImport runs an import (or another bulk write) and, right after it
// first inserted into logTable but before it commits, put on another connection. It then waits
// until put has committed or waits for a lock, calls sync (a client's sync at
// that moment) and lets the import go on.
func duringImport(t *testing.T, db *gorm.DB, logTable string, runImport, put func() error, sync func()) {
	t.Helper()
	putDone := make(chan error, 1)
	var fired atomic.Bool
	name := "import_batch_postgres:" + logTable
	require.NoError(t, db.Callback().Create().After("gorm:create").Register(name, func(tx *gorm.DB) {
		if tx.Statement.Table != logTable || !fired.CompareAndSwap(false, true) {
			return
		}
		go func() { putDone <- put() }()
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if len(putDone) > 0 {
				break
			}
			var waiting int64
			if err := db.Raw("SELECT COUNT(*) FROM pg_stat_activity WHERE datname = current_database() " +
				"AND wait_event_type = 'Lock' AND query LIKE 'UPDATE%' AND pid <> pg_backend_pid()").Scan(&waiting).Error; err != nil {
				_ = tx.AddError(err)
				return
			}
			if waiting > 0 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		sync()
	}))
	defer func() { require.NoError(t, db.Callback().Create().Remove(name)) }()
	require.NoError(t, runImport())
	require.True(t, fired.Load(), "the import logged its changes")
	select {
	case err := <-putDone:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("the concurrent write never finished")
	}
}

// TestApplyImportConcurrentWriteHidesNothingPostgres (#268): a client that
// syncs while an import is uncommitted is told about every imported object by
// its next sync, also when another write commits meanwhile. The change log is
// read by id, so ids of one collection must be committed in order; the lock on
// the collection row, taken before the log rows are written, sees to that.
// SQLite has one writer at a time, so only PostgreSQL can show it.
func TestApplyImportConcurrentWriteHidesNothingPostgres(t *testing.T) {
	postgresTestDSN(t) // skips, or fails in CI, without PostgreSQL
	const n = 5

	t.Run("calendar", func(t *testing.T) {
		db := perfDB(t)
		ctx := context.Background()
		repo := repository.NewCalendarRepository(db)
		cal, _ := calendarLog(t, db, repo, "race", 0)
		mk := func(name string) *calendar.CalendarObject {
			o := &calendar.CalendarObject{UUID: name, CalendarID: cal.ID, Path: name + ".ics", UID: name, ETag: "e", ICalData: perfEvent(1)}
			require.NoError(t, o.PopulateDenormFieldsFromICal())
			return o
		}
		var writes []calendar.ImportWrite
		want := []string{"put.ics"}
		for i := 0; i < n; i++ {
			o := mk(fmt.Sprintf("imported-%d", i))
			writes = append(writes, calendar.ImportWrite{Create: o})
			want = append(want, o.Path)
		}
		put := mk("put")

		var got []string
		var token string
		duringImport(t, db, "sync_change_logs",
			func() error { return repo.ApplyImport(ctx, cal.ID, writes) },
			func() error { return repo.CreateCalendarObject(ctx, put) },
			func() {
				assert.NoError(t, db.Model(&calendar.Calendar{}).Where("id = ?", cal.ID).Pluck("sync_token", &token).Error)
				assert.NoError(t, db.Model(&calendar.CalendarObject{}).Where("calendar_id = ?", cal.ID).Pluck("path", &got).Error)
			})

		changes, err := repo.GetChangesSinceToken(ctx, cal.ID, token)
		require.NoError(t, err)
		for _, c := range changes {
			got = append(got, c.ResourcePath)
		}
		assert.ElementsMatch(t, want, got, "the first sync and the delta after it cover every object")

		var last calendar.SyncChangeLog
		require.NoError(t, db.Where("calendar_id = ?", cal.ID).Order("id DESC").First(&last).Error)
		var after calendar.Calendar
		require.NoError(t, db.First(&after, cal.ID).Error)
		assert.Equal(t, last.SyncToken, after.SyncToken, "the calendar's token is the newest log row's")
	})

	t.Run("address book", func(t *testing.T) {
		db := perfDB(t)
		ctx := context.Background()
		repo := repository.NewAddressBookRepository(db)
		ab := &addressbook.AddressBook{UUID: "race-ab", UserID: 1, Path: "race-ab", Name: "ab"}
		require.NoError(t, repo.Create(ctx, ab))
		mk := func(name string) *addressbook.AddressObject {
			card := strings.Join([]string{"BEGIN:VCARD", "VERSION:3.0", "UID:" + name, "FN:" + name, "END:VCARD", ""}, "\r\n")
			return &addressbook.AddressObject{UUID: name, AddressBookID: ab.ID, Path: name + ".vcf", UID: name, ETag: "e", VCardData: card, VCardVersion: "3.0"}
		}
		var writes []addressbook.ImportWrite
		want := []string{"put.vcf"}
		for i := 0; i < n; i++ {
			o := mk(fmt.Sprintf("imported-%d", i))
			writes = append(writes, addressbook.ImportWrite{Create: o})
			want = append(want, o.Path)
		}
		put := mk("put")

		var got []string
		var token string
		duringImport(t, db, "addressbook_sync_change_logs",
			func() error { _, err := repo.ApplyImport(ctx, ab.ID, writes); return err },
			func() error { return repo.CreateObject(ctx, put) },
			func() {
				assert.NoError(t, db.Model(&addressbook.AddressBook{}).Where("id = ?", ab.ID).Pluck("sync_token", &token).Error)
				assert.NoError(t, db.Model(&addressbook.AddressObject{}).Where("address_book_id = ?", ab.ID).Pluck("path", &got).Error)
			})

		changes, err := repo.GetChangesSinceToken(ctx, ab.ID, token)
		require.NoError(t, err)
		for _, c := range changes {
			got = append(got, c.ResourcePath)
		}
		assert.ElementsMatch(t, want, got, "the first sync and the delta after it cover every contact")

		var last addressbook.SyncChangeLog
		require.NoError(t, db.Where("address_book_id = ?", ab.ID).Order("id DESC").First(&last).Error)
		var after addressbook.AddressBook
		require.NoError(t, db.First(&after, ab.ID).Error)
		assert.Equal(t, last.SyncToken, after.SyncToken, "the book's token is the newest log row's")
	})
}

// TestReplaceObjectsConcurrentWriteHidesNothingPostgres (#288): the same for a
// subscription refresh and a rebuild of the generated birthday calendar, with a
// rename of the calendar as the write that commits meanwhile.
func TestReplaceObjectsConcurrentWriteHidesNothingPostgres(t *testing.T) {
	postgresTestDSN(t) // skips, or fails in CI, without PostgreSQL

	for name, replace := range map[string]func(*repository.CalendarRepository, uint, []*calendar.CalendarObject) (calendar.FeedSyncStats, error){
		"feed": func(repo *repository.CalendarRepository, id uint, objs []*calendar.CalendarObject) (calendar.FeedSyncStats, error) {
			return repo.ReplaceFeedObjects(context.Background(), id, objs)
		},
		"generated": func(repo *repository.CalendarRepository, id uint, objs []*calendar.CalendarObject) (calendar.FeedSyncStats, error) {
			return repo.ReplaceGeneratedObjects(context.Background(), id, "", objs)
		},
	} {
		t.Run(name, func(t *testing.T) {
			db := perfDB(t)
			ctx := context.Background()
			repo := repository.NewCalendarRepository(db)
			cal, _ := calendarLog(t, db, repo, "race", 0)
			_, err := replace(repo, cal.ID, []*calendar.CalendarObject{feedObject("kept", "old"), feedObject("dropped", "x")})
			require.NoError(t, err)
			var stored []calendar.CalendarObject
			require.NoError(t, db.Where("calendar_id = ?", cal.ID).Find(&stored).Error)
			require.Len(t, stored, 2)
			added := feedObject("added", "x")
			want := []string{added.Path, stored[0].Path, stored[1].Path}

			var token string
			duringImport(t, db, "sync_change_logs",
				func() error {
					stats, err := replace(repo, cal.ID, []*calendar.CalendarObject{added, feedObject("kept", "new")})
					assert.Equal(t, calendar.FeedSyncStats{Created: 1, Updated: 1, Deleted: 1}, stats)
					return err
				},
				func() error {
					renamed := *cal
					renamed.Name = "renamed"
					return repo.UpdateMetadata(ctx, &renamed)
				},
				func() {
					assert.NoError(t, db.Model(&calendar.Calendar{}).Where("id = ?", cal.ID).Pluck("sync_token", &token).Error)
				})

			changes, err := repo.GetChangesSinceToken(ctx, cal.ID, token)
			require.NoError(t, err)
			var got []string
			for _, c := range changes {
				got = append(got, c.ResourcePath)
			}
			assert.ElementsMatch(t, want, got, "the delta after a sync during the refresh covers every change")

			var last calendar.SyncChangeLog
			require.NoError(t, db.Where("calendar_id = ?", cal.ID).Order("id DESC").First(&last).Error)
			var after calendar.Calendar
			require.NoError(t, db.First(&after, cal.ID).Error)
			assert.Equal(t, last.SyncToken, after.SyncToken, "the calendar's token is the newest log row's")
			assert.Equal(t, "renamed", after.Name)
		})
	}
}
