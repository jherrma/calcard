package repository_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/jherrma/caldav-server/internal/adapter/repository"
	"github.com/jherrma/caldav-server/internal/config"
	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/jherrma/caldav-server/internal/domain/calendar"
	"github.com/jherrma/caldav-server/internal/domain/user"
	"github.com/jherrma/caldav-server/internal/infrastructure/database"
	contactuc "github.com/jherrma/caldav-server/internal/usecase/contact"
	"github.com/jherrma/caldav-server/internal/usecase/importexport"
	"gorm.io/gorm"
)

// Benchmarks behind #268. They run on the production SQLite setup (a file
// database with the server's PRAGMAs and the full schema), seeded with
// thousands of objects, and are not part of the default test run. They only
// measure: the indexes, bulk inserts, photo reads and query counts behind the
// numbers are asserted by ordinary tests (path_index_test.go,
// import_batch_test.go, photo_presence_test.go, webdav/query_count_test.go).
//
//	go test ./internal/adapter/repository/ -run XXX -bench Perf268 -benchtime 200x

// perfDB opens a migrated production-style SQLite database in a temp dir, or,
// when CALCARD_TEST_POSTGRES_DSN names a throwaway PostgreSQL database, a
// schema of its own there (dropped afterwards), so the #268 repository tests
// and benchmarks run on both drivers. User id 1 owns every seeded collection.
func perfDB(tb testing.TB) *gorm.DB {
	tb.Helper()
	var gdb *gorm.DB
	if dsn := os.Getenv(alarmIndexPostgresEnv); dsn != "" {
		gdb = openPostgresTestSchema(tb, dsn, "perf268")
		if err := gdb.AutoMigrate(database.Models()...); err != nil {
			tb.Fatal(err)
		}
	} else {
		db, err := database.New(&config.Config{DataDir: tb.TempDir(), Database: config.DatabaseConfig{Driver: "sqlite"}})
		if err != nil {
			tb.Fatal(err)
		}
		tb.Cleanup(func() { _ = db.Close() })
		if err := db.Migrate(database.Models()...); err != nil {
			tb.Fatal(err)
		}
		gdb = db.DB()
	}
	if err := gdb.Create(&user.User{UUID: "perf-owner", Email: "perf@example.com", Username: "perfowner", PasswordHash: "x", IsActive: true}).Error; err != nil {
		tb.Fatal(err)
	}
	return gdb
}

// perfEvent is a small, realistic VEVENT object.
func perfEvent(i int) string {
	day := 1 + i%28
	return fmt.Sprintf("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//bench//EN\r\nBEGIN:VEVENT\r\nUID:ev-%d@bench\r\nDTSTAMP:20260101T000000Z\r\n"+
		"DTSTART:202601%02dT%02d0000Z\r\nDTEND:202601%02dT%02d3000Z\r\nSUMMARY:Event %d\r\nDESCRIPTION:Some text for event %d\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n",
		i, day, i%24, day, i%24, i, i)
}

// seedPerfCalendars creates nCals calendars of perCal events each (directly,
// without change-log rows) and returns their ids.
func seedPerfCalendars(tb testing.TB, db *gorm.DB, nCals, perCal int) []uint {
	tb.Helper()
	ids := make([]uint, 0, nCals)
	for c := 0; c < nCals; c++ {
		cal := &calendar.Calendar{UUID: fmt.Sprintf("cal-%d", c), UserID: 1, Path: fmt.Sprintf("cal-%d", c), Name: "c", Color: "#000000", Timezone: "UTC", SupportedComponents: calendar.ComponentEvent, SyncToken: fmt.Sprintf("tok-%d", c), CTag: "c"}
		if err := db.Omit("Owner").Create(cal).Error; err != nil {
			tb.Fatal(err)
		}
		ids = append(ids, cal.ID)
		objs := make([]*calendar.CalendarObject, 0, perCal)
		for i := 0; i < perCal; i++ {
			n := c*perCal + i
			o := &calendar.CalendarObject{UUID: fmt.Sprintf("o-%d", n), CalendarID: cal.ID, Path: fmt.Sprintf("ev-%d.ics", n), UID: fmt.Sprintf("ev-%d@bench", n), ETag: fmt.Sprintf("etag-%d", n), ICalData: perfEvent(n)}
			if err := o.PopulateDenormFieldsFromICal(); err != nil {
				tb.Fatal(err)
			}
			objs = append(objs, o)
		}
		if err := db.CreateInBatches(objs, 500).Error; err != nil {
			tb.Fatal(err)
		}
	}
	return ids
}

// perfCard is a small vCard.
func perfCard(i int) string {
	return fmt.Sprintf("BEGIN:VCARD\r\nVERSION:3.0\r\nUID:card-%d@bench\r\nFN:Person %d\r\nN:Person;%d;;;\r\nEMAIL:p%d@example.com\r\nTEL:+49 30 %06d\r\nEND:VCARD\r\n", i, i, i, i, i)
}

// seedPerfAddressBook creates one address book of n contacts (directly) and
// returns its id.
func seedPerfAddressBook(tb testing.TB, db *gorm.DB, n int) uint {
	tb.Helper()
	ab := &addressbook.AddressBook{UUID: fmt.Sprintf("ab-%d", n), UserID: 1, Path: fmt.Sprintf("ab-%d", n), Name: "ab", SyncToken: "abtok", CTag: "abtok"}
	if err := db.Omit("User").Create(ab).Error; err != nil {
		tb.Fatal(err)
	}
	objs := make([]*addressbook.AddressObject, 0, n)
	for i := 0; i < n; i++ {
		data := perfCard(i)
		o := &addressbook.AddressObject{UUID: fmt.Sprintf("card-%d-%d", ab.ID, i), AddressBookID: ab.ID, Path: fmt.Sprintf("card-%d.vcf", i), UID: fmt.Sprintf("card-%d@bench", i), ETag: fmt.Sprintf("e-%d", i), VCardData: data, VCardVersion: "3.0", ContentLength: len(data)}
		if err := o.PopulateDenormFieldsFromVCard(); err != nil {
			tb.Fatal(err)
		}
		objs = append(objs, o)
	}
	if err := db.Omit("AddressBook").CreateInBatches(objs, 500).Error; err != nil {
		tb.Fatal(err)
	}
	return ab.ID
}

// BenchmarkPerf268PathLookupMiss is the lookup every PUT of a new object
// starts with (finding 2): 18,000 objects server-wide, a path that is not
// there. "without-index" drops idx_calobj_cal_path, the schema before #268.
func BenchmarkPerf268PathLookupMiss(b *testing.B) {
	for _, withIndex := range []bool{false, true} {
		name := "without-index"
		if withIndex {
			name = "with-index"
		}
		b.Run(name, func(b *testing.B) {
			db := perfDB(b)
			ids := seedPerfCalendars(b, db, 6, 3000)
			if !withIndex {
				if err := db.Migrator().DropIndex(&calendar.CalendarObject{}, "idx_calobj_cal_path"); err != nil {
					b.Fatal(err)
				}
			}
			repo := repository.NewCalendarRepository(db)
			ctx := context.Background()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := repo.GetCalendarObjectByPath(ctx, ids[i%len(ids)], "missing.ics"); err == nil {
					b.Fatal("found a missing object")
				}
			}
		})
	}
}

// BenchmarkPerf268InitialSync is the database work of an initial
// sync-collection REPORT on a 5,000-event calendar (finding 3). "before" is
// what the handler did: load every object with its body for the member list,
// then one object load per member for its ETag. "after" is the member list of
// paths plus one ETag query.
func BenchmarkPerf268InitialSync(b *testing.B) {
	db := perfDB(b)
	ids := seedPerfCalendars(b, db, 1, 5000)
	repo := repository.NewCalendarRepository(db)
	ctx := context.Background()
	b.Run("before", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			var objs []*calendar.CalendarObject
			if err := db.Where("calendar_id = ?", ids[0]).Find(&objs).Error; err != nil {
				b.Fatal(err)
			}
			for _, o := range objs {
				if _, err := repo.GetCalendarObjectByPath(ctx, ids[0], o.Path); err != nil {
					b.Fatal(err)
				}
			}
		}
	})
	b.Run("after", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			changes, err := repo.GetChangesSinceToken(ctx, ids[0], "")
			if err != nil || len(changes) != 5000 {
				b.Fatal(err, len(changes))
			}
			etags, err := repo.GetObjectETags(ctx, ids[0], nil)
			if err != nil || len(etags) != 5000 {
				b.Fatal(err, len(etags))
			}
		}
	})
}

// BenchmarkPerf268DeltaSyncNewestToken is a poll by a client holding the
// newest token of a calendar with a 20,000-row change log (finding 6).
// "without-index" drops idx_sync_log_cal_token, the schema before #268.
func BenchmarkPerf268DeltaSyncNewestToken(b *testing.B) {
	for _, withIndex := range []bool{false, true} {
		name := "without-index"
		if withIndex {
			name = "with-index"
		}
		b.Run(name, func(b *testing.B) {
			db := perfDB(b)
			ids := seedPerfCalendars(b, db, 1, 1)
			rows := make([]calendar.SyncChangeLog, 0, 20000)
			for i := 0; i < 20000; i++ {
				rows = append(rows, calendar.SyncChangeLog{CalendarID: ids[0], ResourcePath: fmt.Sprintf("ev-%d.ics", i%500), ChangeType: "modified", SyncToken: fmt.Sprintf("tok-%06d", i)})
			}
			if err := db.CreateInBatches(rows, 1000).Error; err != nil {
				b.Fatal(err)
			}
			if !withIndex {
				if err := db.Migrator().DropIndex(&calendar.SyncChangeLog{}, "idx_sync_log_cal_token"); err != nil {
					b.Fatal(err)
				}
			}
			if err := optimizeIfAsked(db); err != nil {
				b.Fatal(err)
			}
			repo := repository.NewCalendarRepository(db)
			ctx := context.Background()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				changes, err := repo.GetChangesSinceToken(ctx, ids[0], "tok-019999")
				if err != nil || len(changes) != 0 {
					b.Fatal(err, len(changes))
				}
			}
		})
	}
}

func optimizeIfAsked(db *gorm.DB) error {
	if os.Getenv("PERF268_NO_OPTIMIZE") != "" {
		return nil
	}
	return database.Optimize(db)
}

// BenchmarkPerf268ContactImport stores 5,000 contacts into an empty address
// book (finding 7). "per-object" is what the import did before #268 for each
// card (a UID lookup, a path lookup, one CreateObject transaction); "import"
// runs the import use case as it is now (keys read once, transactions of 200).
func BenchmarkPerf268ContactImport(b *testing.B) {
	var vcf strings.Builder
	for i := 0; i < 5000; i++ {
		vcf.WriteString(perfCard(i))
	}
	b.Run("per-object", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			b.StopTimer()
			db := perfDB(b)
			repo := repository.NewAddressBookRepository(db)
			abID := seedPerfAddressBook(b, db, 0)
			ctx := context.Background()
			b.StartTimer()
			for c := 0; c < 5000; c++ {
				uid := fmt.Sprintf("card-%d@bench", c)
				if _, err := repo.GetObjectByUID(ctx, abID, uid); err != nil {
					b.Fatal(err)
				}
				if _, err := repo.GetObjectByPath(ctx, abID, uid+".vcf"); err != nil {
					b.Fatal(err)
				}
				data := perfCard(c)
				if err := repo.CreateObject(ctx, &addressbook.AddressObject{UUID: fmt.Sprintf("u-%d", c), AddressBookID: abID, Path: uid + ".vcf", UID: uid, ETag: "e", VCardData: data, VCardVersion: "3.0"}); err != nil {
					b.Fatal(err)
				}
			}
		}
	})
	b.Run("import", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			b.StopTimer()
			db := perfDB(b)
			repo := repository.NewAddressBookRepository(db)
			abID := seedPerfAddressBook(b, db, 0)
			uc := importexport.NewContactImportUseCase(repo)
			b.StartTimer()
			res, err := uc.Execute(context.Background(), 1, abID, []byte(vcf.String()), importexport.ImportOptions{})
			if err != nil || res.Imported != 5000 {
				b.Fatal(err, res)
			}
		}
	})
}

// BenchmarkPerf268ContactList is the REST contact list (500 contacts per page,
// a 60 KB photo on every fifth) mapped to contacts (finding 8): "hydrated"
// injects every PHOTO into its vCard as before, "presence" reads only which
// contacts have one.
func BenchmarkPerf268ContactList(b *testing.B) {
	db := perfDB(b)
	repo := repository.NewAddressBookRepository(db)
	ctx := context.Background()
	ab := &addressbook.AddressBook{UUID: "list-ab", UserID: 1, Path: "list-ab", Name: "ab"}
	if err := repo.Create(ctx, ab); err != nil {
		b.Fatal(err)
	}
	photo := strings.Repeat("QUJD", 15000) // 60 KB of base64
	for i := 0; i < 500; i++ {
		card := strings.TrimSuffix(perfCard(i), "END:VCARD\r\n")
		if i%5 == 0 {
			card += "PHOTO;ENCODING=b;TYPE=JPEG:" + photo + "\r\n"
		}
		card += "END:VCARD\r\n"
		o := &addressbook.AddressObject{UUID: fmt.Sprintf("l-%d", i), AddressBookID: ab.ID, Path: fmt.Sprintf("l-%d.vcf", i), UID: fmt.Sprintf("l-%d", i), ETag: "e", VCardData: card, VCardVersion: "3.0"}
		if err := o.PopulateDenormFieldsFromVCard(); err != nil {
			b.Fatal(err)
		}
		if err := repo.CreateObject(ctx, o); err != nil {
			b.Fatal(err)
		}
	}
	list := func(b *testing.B, ctx context.Context) {
		for i := 0; i < b.N; i++ {
			objs, _, err := repo.ListObjects(ctx, ab.ID, 500, 0, "name", "asc")
			if err != nil || len(objs) != 500 {
				b.Fatal(err)
			}
			for j := range objs {
				_ = contactuc.FromAddressObject(&objs[j])
			}
		}
	}
	b.Run("hydrated", func(b *testing.B) { list(b, ctx) })
	b.Run("presence", func(b *testing.B) { list(b, addressbook.WithPhotoPresenceOnly(ctx)) })
}
