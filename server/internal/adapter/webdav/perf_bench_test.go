package webdav

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/emersion/go-webdav/caldav"
	"github.com/jherrma/caldav-server/internal/adapter/repository"
	"github.com/jherrma/caldav-server/internal/config"
	"github.com/jherrma/caldav-server/internal/domain/calendar"
	"github.com/jherrma/caldav-server/internal/domain/user"
	"github.com/jherrma/caldav-server/internal/infrastructure/database"
)

// BenchmarkPerf268CalendarListing is the backend work of a Depth 1 PROPFIND
// for ETags and of a one-week VEVENT calendar-query on a calendar of 5,000
// events spread over a year (#268, finding 5). "full" is the old path (every
// body loaded and decoded); the others are what the handler does now. It is a
// measurement only; TestPropfindWithoutCalendarDataReadsNoBodies and
// TestTimeRangeQueryReadsOnlyCandidates assert what is read.
//
//	go test ./internal/adapter/webdav/ -run XXX -bench Perf268 -benchtime 20x
func BenchmarkPerf268CalendarListing(b *testing.B) {
	db, err := database.New(&config.Config{DataDir: b.TempDir(), Database: config.DatabaseConfig{Driver: "sqlite"}})
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(database.Models()...); err != nil {
		b.Fatal(err)
	}
	gdb := db.DB()
	u := &user.User{UUID: "bench", Email: "bench@example.com", Username: "bench", PasswordHash: "x", IsActive: true}
	if err := gdb.Create(u).Error; err != nil {
		b.Fatal(err)
	}
	calRepo := repository.NewCalendarRepository(gdb)
	cal := &calendar.Calendar{UUID: "bench-cal", UserID: u.ID, Path: "bench", Name: "b", Color: "#000000", Timezone: "UTC", SupportedComponents: calendar.ComponentEvent}
	if err := calRepo.Create(context.Background(), cal); err != nil {
		b.Fatal(err)
	}
	base := time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)
	objs := make([]*calendar.CalendarObject, 0, 5000)
	for i := 0; i < 5000; i++ {
		start := base.Add(time.Duration(i) * 105 * time.Minute) // about a year
		body := fmt.Sprintf("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//b//EN\r\nBEGIN:VEVENT\r\nUID:b-%d\r\nDTSTAMP:20260101T000000Z\r\nDTSTART:%s\r\nDTEND:%s\r\nSUMMARY:Event %d\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n",
			i, start.Format("20060102T150405Z"), start.Add(time.Hour).Format("20060102T150405Z"), i)
		o := &calendar.CalendarObject{UUID: fmt.Sprintf("b-%d", i), CalendarID: cal.ID, Path: fmt.Sprintf("b-%d.ics", i), UID: fmt.Sprintf("b-%d", i), ETag: "e", ICalData: body}
		if err := o.PopulateDenormFieldsFromICal(); err != nil {
			b.Fatal(err)
		}
		objs = append(objs, o)
	}
	if err := gdb.CreateInBatches(objs, 500).Error; err != nil {
		b.Fatal(err)
	}
	be := NewCalDAVBackend(calRepo, repository.NewUserRepository(gdb), repository.NewCalendarShareRepository(gdb))
	ctx := WithUser(context.Background(), u)
	p := "/dav/bench/calendars/bench/"
	week := &caldav.CalendarQuery{CompFilter: caldav.CompFilter{Name: "VCALENDAR", Comps: []caldav.CompFilter{{Name: "VEVENT", Start: base.AddDate(0, 3, 0), End: base.AddDate(0, 3, 7)}}}}

	run := func(name string, f func() int) {
		b.Run(name, func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				if f() == 0 {
					b.Fatal("nothing listed")
				}
			}
		})
	}
	run("propfind-etags/full", func() int {
		objs, err := be.ListCalendarObjects(ctx, p, nil)
		if err != nil {
			b.Fatal(err)
		}
		return len(objs)
	})
	run("propfind-etags/no-calendar-data", func() int {
		objs, err := be.ListCalendarObjects(withoutCalendarData(ctx), p, nil)
		if err != nil {
			b.Fatal(err)
		}
		return len(objs)
	})
	run("query-week/full", func() int {
		members, err := be.collectionMembers(ctx, p, nil)
		if err != nil {
			b.Fatal(err)
		}
		out, err := filterCalendarQuery(week, members)
		if err != nil {
			b.Fatal(err)
		}
		return len(out)
	})
	run("query-week/prefiltered", func() int {
		out, err := be.QueryCalendarObjects(ctx, p, week)
		if err != nil {
			b.Fatal(err)
		}
		return len(out)
	})
}
