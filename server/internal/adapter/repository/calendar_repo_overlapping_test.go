package repository_test

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-ical"
	"github.com/emersion/go-webdav/caldav"
	"github.com/jherrma/caldav-server/internal/adapter/repository"
	"github.com/jherrma/caldav-server/internal/domain/calendar"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// overlapFixtures are VCALENDAR bodies around the windows the test queries:
// singles inside and far outside, running and ended series, RDATE, an override
// moved far from its master, floating and all-day values, a +14:00 zone, a
// task, an event whose row has no start_time, one without DTEND and one whose DTEND lies days before its
// DTSTART (go-webdav matches it on its start alone).
var overlapFixtures = map[string]string{
	"single-jan":  "BEGIN:VEVENT\r\nUID:single-jan\r\nDTSTAMP:20260101T000000Z\r\nDTSTART:20260110T100000Z\r\nDTEND:20260110T110000Z\r\nEND:VEVENT\r\n",
	"single-2020": "BEGIN:VEVENT\r\nUID:single-2020\r\nDTSTAMP:20260101T000000Z\r\nDTSTART:20200110T100000Z\r\nDTEND:20200110T110000Z\r\nEND:VEVENT\r\n",
	"daily":       "BEGIN:VEVENT\r\nUID:daily\r\nDTSTAMP:20260101T000000Z\r\nDTSTART:20190101T080000Z\r\nDTEND:20190101T083000Z\r\nRRULE:FREQ=DAILY\r\nEND:VEVENT\r\n",
	"count-ended": "BEGIN:VEVENT\r\nUID:count-ended\r\nDTSTAMP:20260101T000000Z\r\nDTSTART:20200101T080000Z\r\nDTEND:20200101T090000Z\r\nRRULE:FREQ=WEEKLY;COUNT=3\r\nEND:VEVENT\r\n",
	"until-2021":  "BEGIN:VEVENT\r\nUID:until-2021\r\nDTSTAMP:20260101T000000Z\r\nDTSTART:20200101T080000Z\r\nDTEND:20200101T090000Z\r\nRRULE:FREQ=MONTHLY;UNTIL=20210101T000000Z\r\nEND:VEVENT\r\n",
	"rdate":       "BEGIN:VEVENT\r\nUID:rdate\r\nDTSTAMP:20260101T000000Z\r\nDTSTART:20200101T080000Z\r\nDTEND:20200101T090000Z\r\nRDATE:20260111T080000Z\r\nEND:VEVENT\r\n",
	"override": "BEGIN:VEVENT\r\nUID:override\r\nDTSTAMP:20260101T000000Z\r\nDTSTART:20200101T080000Z\r\nDTEND:20200101T090000Z\r\nRRULE:FREQ=DAILY;COUNT=2\r\nEND:VEVENT\r\n" +
		"BEGIN:VEVENT\r\nUID:override\r\nDTSTAMP:20260101T000000Z\r\nRECURRENCE-ID:20200102T080000Z\r\nDTSTART:20260112T080000Z\r\nDTEND:20260112T090000Z\r\nEND:VEVENT\r\n",
	"allday":     "BEGIN:VEVENT\r\nUID:allday\r\nDTSTAMP:20260101T000000Z\r\nDTSTART;VALUE=DATE:20260113\r\nDTEND;VALUE=DATE:20260114\r\nEND:VEVENT\r\n",
	"floating":   "BEGIN:VEVENT\r\nUID:floating\r\nDTSTAMP:20260101T000000Z\r\nDTSTART:20260113T233000\r\nDTEND:20260114T003000\r\nEND:VEVENT\r\n",
	"kiritimati": "BEGIN:VEVENT\r\nUID:kiritimati\r\nDTSTAMP:20260101T000000Z\r\nDTSTART;TZID=Pacific/Kiritimati:20260115T010000\r\nDTEND;TZID=Pacific/Kiritimati:20260115T020000\r\nEND:VEVENT\r\n",
	"no-dtend":   "BEGIN:VEVENT\r\nUID:no-dtend\r\nDTSTAMP:20260101T000000Z\r\nDTSTART:20260116T100000Z\r\nEND:VEVENT\r\n",
	"inverted":   "BEGIN:VEVENT\r\nUID:inverted\r\nDTSTAMP:20260101T000000Z\r\nDTSTART:20260115T100000Z\r\nDTEND:20260110T100000Z\r\nEND:VEVENT\r\n",
	"unindexed":  "BEGIN:VEVENT\r\nUID:unindexed\r\nDTSTAMP:20260101T000000Z\r\nDTSTART:20260111T100000Z\r\nDTEND:20260111T110000Z\r\nEND:VEVENT\r\n",
	"task-2020":  "BEGIN:VTODO\r\nUID:task-2020\r\nDTSTAMP:20260101T000000Z\r\nDTSTART:20200101T080000Z\r\nDUE:20200102T080000Z\r\nEND:VTODO\r\n",
}

func exactMatches(t *testing.T, objs []*calendar.CalendarObject, query *caldav.CalendarQuery) []string {
	t.Helper()
	var cos []caldav.CalendarObject
	for _, o := range objs {
		data, err := ical.NewDecoder(strings.NewReader(o.ICalData)).Decode()
		require.NoError(t, err)
		cos = append(cos, caldav.CalendarObject{Path: o.Path, Data: data})
	}
	matched, err := caldav.Filter(query, cos)
	require.NoError(t, err)
	out := []string{}
	for _, co := range matched {
		out = append(out, co.Path)
	}
	sort.Strings(out)
	return out
}

// TestGetCalendarObjectsOverlapping (#268, finding 5): for every window, go-webdav's
// exact VEVENT time-range filter picks the same objects from the prefiltered
// rows as from the whole calendar, and the prefilter does leave rows out.
func TestGetCalendarObjectsOverlapping(t *testing.T) {
	db := perfDB(t)
	ctx := context.Background()
	repo := repository.NewCalendarRepository(db)
	cal := &calendar.Calendar{UUID: "overlap", UserID: 1, Path: "overlap", Name: "o", Color: "#000000", Timezone: "UTC", SupportedComponents: calendar.ComponentSetBoth}
	require.NoError(t, repo.Create(ctx, cal))
	for name, body := range overlapFixtures {
		o := &calendar.CalendarObject{UUID: name, CalendarID: cal.ID, Path: name + ".ics", UID: name, ETag: "e",
			ICalData: "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//t//EN\r\n" + body + "END:VCALENDAR\r\n"}
		require.NoError(t, o.PopulateDenormFieldsFromICal())
		require.NoError(t, repo.CreateCalendarObject(ctx, o))
	}
	// A row without the denormalized start: nothing bounds it.
	require.NoError(t, db.Model(&calendar.CalendarObject{}).Where("uuid = ?", "unindexed").Update("start_time", nil).Error)
	all, err := repo.GetCalendarObjects(ctx, cal.ID)
	require.NoError(t, err)

	day := func(d int) time.Time { return time.Date(2026, 1, d, 0, 0, 0, 0, time.UTC) }
	windows := [][2]time.Time{{day(1), time.Time{}}, {day(1), day(31)}, {day(17), day(20)}, {time.Date(2019, 6, 1, 0, 0, 0, 0, time.UTC), time.Date(2019, 6, 2, 0, 0, 0, 0, time.UTC)}}
	for d := 9; d <= 17; d++ {
		for _, h := range []int{0, 9, 23} {
			s := day(d).Add(time.Duration(h) * time.Hour)
			windows = append(windows, [2]time.Time{s, s.Add(90 * time.Minute)}, [2]time.Time{s, s.Add(24 * time.Hour)})
		}
	}
	filteredOut := false
	for _, w := range windows {
		query := &caldav.CalendarQuery{CompFilter: caldav.CompFilter{Name: "VCALENDAR", Comps: []caldav.CompFilter{{Name: "VEVENT", Start: w[0], End: w[1]}}}}
		pre, err := repo.GetCalendarObjectsOverlapping(ctx, cal.ID, w[0], w[1])
		require.NoError(t, err)
		if len(pre) < len(all) {
			filteredOut = true
		}
		assert.Equal(t, exactMatches(t, all, query), exactMatches(t, pre, query), fmt.Sprintf("window %v - %v", w[0], w[1]))
	}
	assert.True(t, filteredOut, "the prefilter must leave rows out")

	pre, err := repo.GetCalendarObjectsOverlapping(ctx, cal.ID, day(17), day(20))
	require.NoError(t, err)
	var paths []string
	for _, o := range pre {
		paths = append(paths, o.Path)
	}
	assert.NotContains(t, paths, "single-2020.ics")
	assert.NotContains(t, paths, "count-ended.ics")
	assert.Contains(t, paths, "daily.ics")
	assert.Contains(t, paths, "override.ics", "an object with overrides is always a candidate")
	assert.Contains(t, paths, "task-2020.ics", "a task is left to the exact filter")
	assert.Contains(t, paths, "unindexed.ics", "a row without start_time is always a candidate")

	pre, err = repo.GetCalendarObjectsOverlapping(ctx, cal.ID, day(15), day(16))
	require.NoError(t, err)
	paths = nil
	for _, o := range pre {
		paths = append(paths, o.Path)
	}
	assert.Contains(t, paths, "inverted.ics", "a DTEND before DTSTART cannot bound the event")
}
