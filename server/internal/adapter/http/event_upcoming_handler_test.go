package http

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jherrma/caldav-server/internal/adapter/repository"
	"github.com/jherrma/caldav-server/internal/domain/calendar"
	"github.com/jherrma/caldav-server/internal/infrastructure/database"
)

// storeUpcoming stores an event object whose VCALENDAR holds body, with every
// denormalized column derived as the writers derive them.
func storeUpcoming(t *testing.T, db database.Database, cal *calendar.Calendar, uuid, body string) *calendar.CalendarObject {
	t.Helper()
	o := &calendar.CalendarObject{UUID: uuid, CalendarID: cal.ID, Path: uuid + ".ics", ETag: uuid,
		ICalData: "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//test//EN\r\n" + body + "END:VCALENDAR\r\n"}
	require.NoError(t, o.PopulateDenormFieldsFromICal())
	require.NoError(t, db.DB().Create(o).Error)
	return o
}

func upcomingVEvent(uid, summary, props string) string {
	return "BEGIN:VEVENT\r\nUID:" + uid + "\r\nSUMMARY:" + summary + "\r\n" + props + "END:VEVENT\r\n"
}

func upcomingSummaries(page upcomingPage) []string {
	out := make([]string, 0, len(page.Events))
	for _, e := range page.Events {
		out = append(out, e.Summary)
	}
	return out
}

func TestUpcomingExactlyLimit(t *testing.T) {
	app, db, _, cal, token := setupEventHandlerTest(t)
	defer db.Close()
	for _, s := range []string{"1", "2", "3"} {
		storeUpcoming(t, db, cal, "e"+s, upcomingVEvent("e"+s, "e"+s,
			"DTSTART:2027010"+s+"T090000Z\r\nDTEND:2027010"+s+"T100000Z\r\n"))
	}
	page := getUpcoming(t, app, token, "?from=2027-01-01T00:00:00Z&limit=3", 200)
	assert.Equal(t, []string{"e1", "e2", "e3"}, upcomingSummaries(page))
	assert.False(t, page.Truncated, "exactly limit occurrences is a complete page")

	page = getUpcoming(t, app, token, "?from=2027-01-01T00:00:00Z&limit=2", 200)
	assert.Equal(t, []string{"e1", "e2"}, upcomingSummaries(page))
	assert.True(t, page.Truncated)
}

// TestUpcomingSinglesAndSeriesAroundTheCut mixes many single events with a
// series and with overrides that move an occurrence across `from`. The single
// events are read a page at a time; the overridden objects are never part of
// those pages, so one whose only occurrence moved into the past cannot take a
// place there, and one moved into the future is found although its master
// ended long ago.
func TestUpcomingSinglesAndSeriesAroundTheCut(t *testing.T) {
	app, db, _, cal, token := setupEventHandlerTest(t)
	defer db.Close()
	for _, h := range []string{"10", "11", "12", "13", "14", "15", "16", "17"} {
		storeUpcoming(t, db, cal, "s"+h, upcomingVEvent("s"+h, "single "+h,
			"DTSTART:20270101T"+h+"0000Z\r\nDTEND:20270101T"+h+"3000Z\r\n"))
	}
	storeUpcoming(t, db, cal, "series", upcomingVEvent("series", "series",
		"DTSTART:20261201T121500Z\r\nDTEND:20261201T124500Z\r\nRRULE:FREQ=DAILY\r\n"))
	// Indexed start 09:00 today, but the only occurrence moved to last month.
	storeUpcoming(t, db, cal, "moved-past", upcomingVEvent("mp", "moved-past",
		"DTSTART:20270101T090000Z\r\nDTEND:20270101T093000Z\r\n")+
		upcomingVEvent("mp", "moved-past", "RECURRENCE-ID:20270101T090000Z\r\nDTSTART:20261201T090000Z\r\nDTEND:20261201T093000Z\r\n"))
	// Indexed in 2020, but the occurrence moved to 11:15 today.
	storeUpcoming(t, db, cal, "moved-future", upcomingVEvent("mf", "moved-future",
		"DTSTART:20200101T090000Z\r\nDTEND:20200101T093000Z\r\n")+
		upcomingVEvent("mf", "moved-future", "RECURRENCE-ID:20200101T090000Z\r\nDTSTART:20270101T111500Z\r\nDTEND:20270101T113000Z\r\n"))

	page := getUpcoming(t, app, token, "?from=2027-01-01T09:30:00Z&limit=4", 200)
	assert.Equal(t, []string{"single 10", "single 11", "moved-future", "single 12"}, upcomingSummaries(page))
	assert.True(t, page.Truncated)

	page = getUpcoming(t, app, token, "?from=2027-01-01T09:30:00Z&limit=6", 200)
	assert.Equal(t, []string{"single 10", "single 11", "moved-future", "single 12", "series", "single 13"}, upcomingSummaries(page))
	require.NotNil(t, page.Events[4].RecurrenceID)
	assert.Equal(t, "20270101T121500Z", *page.Events[4].RecurrenceID)
}

// TestUpcomingTimeZones covers a TZID series across a DST change, a floating
// event and recurring all-day events. Floating and DATE values are compared as
// their wall clock read in UTC (R3), whatever the user's zone.
func TestUpcomingTimeZones(t *testing.T) {
	app, db, _, cal, token := setupEventHandlerTest(t)
	defer db.Close()
	storeUpcoming(t, db, cal, "berlin", upcomingVEvent("berlin", "berlin",
		"DTSTART;TZID=Europe/Berlin:20270104T090000\r\nDTEND;TZID=Europe/Berlin:20270104T100000\r\nRRULE:FREQ=WEEKLY;BYDAY=MO\r\n"))
	storeUpcoming(t, db, cal, "floating", upcomingVEvent("floating", "floating",
		"DTSTART:20270322T080000\r\nDTEND:20270322T083000\r\n"))
	storeUpcoming(t, db, cal, "allday", upcomingVEvent("allday", "allday",
		"DTSTART;VALUE=DATE:20270102\r\nDTEND;VALUE=DATE:20270103\r\nRRULE:FREQ=WEEKLY\r\n"))

	page := getUpcoming(t, app, token, "?from=2027-03-20T12:00:00Z&limit=5", 200)
	require.Len(t, page.Events, 5)
	assert.Equal(t, []string{"allday", "berlin", "floating", "allday", "berlin"}, upcomingSummaries(page))
	at := func(i int) string { return page.Events[i].Start.UTC().Format(time.RFC3339) }
	// Saturday 20 March is still running at noon UTC.
	assert.Equal(t, "2027-03-20T00:00:00Z", at(0))
	assert.True(t, page.Events[0].IsAllDay)
	assert.Equal(t, "2027-03-22T08:00:00Z", at(1), "09:00 CET")
	assert.Equal(t, "2027-03-22T08:00:00Z", at(2), "floating 08:00 read as UTC")
	assert.Equal(t, "2027-03-27T00:00:00Z", at(3))
	assert.Equal(t, "2027-03-29T07:00:00Z", at(4), "09:00 CEST after the change")

	// R3: the all-day event of 27 March runs until 00:00 UTC of the 28th, so
	// at 23:30 UTC (already the 28th in Berlin) it is still listed.
	page = getUpcoming(t, app, token, "?from=2027-03-27T23:30:00Z&limit=1", 200)
	assert.Equal(t, []string{"allday"}, upcomingSummaries(page))
}

func TestUpcomingOverrideWithoutMaster(t *testing.T) {
	app, db, _, cal, token := setupEventHandlerTest(t)
	defer db.Close()
	storeUpcoming(t, db, cal, "orphan", upcomingVEvent("orphan", "orphan one",
		"RECURRENCE-ID:20270105T090000Z\r\nDTSTART:20270106T090000Z\r\nDTEND:20270106T100000Z\r\n")+
		upcomingVEvent("orphan", "orphan two", "RECURRENCE-ID:20270112T090000Z\r\nDTSTART:20270112T090000Z\r\nDTEND:20270112T100000Z\r\n"))
	page := getUpcoming(t, app, token, "?from=2027-01-01T00:00:00Z", 200)
	assert.Equal(t, []string{"orphan one", "orphan two"}, upcomingSummaries(page))
	assert.False(t, page.Truncated)
	require.NotNil(t, page.Events[0].RecurrenceID)
	assert.Equal(t, "20270105T090000Z", *page.Events[0].RecurrenceID)
}

func TestUpcomingSubscribedCalendar(t *testing.T) {
	app, db, caller, _, token := setupEventHandlerTest(t)
	defer db.Close()
	feed := &calendar.Calendar{UUID: "feed", Name: "Holidays", Path: "feed", UserID: caller.ID, Color: "#abcdef", Subscribed: true}
	require.NoError(t, repository.NewCalendarRepository(db.DB()).Create(context.Background(), feed))
	storeUpcoming(t, db, feed, "holiday", upcomingVEvent("holiday", "holiday",
		"DTSTART;VALUE=DATE:20270101\r\nDTEND;VALUE=DATE:20270102\r\n"))
	page := getUpcoming(t, app, token, "?from=2027-01-01T08:00:00Z", 200)
	require.Len(t, page.Events, 1)
	assert.Equal(t, "Holidays", page.Events[0].CalendarName)
	assert.Equal(t, "feed", page.Events[0].CalendarUUID)
}

// TestUpcomingRecurrenceBudget: a dense series that began long ago is expanded
// from close to `from` and listed; a COUNT series past the iteration cap is
// reported as truncated without hiding the other events.
func TestUpcomingRecurrenceBudget(t *testing.T) {
	app, db, _, cal, token := setupEventHandlerTest(t)
	defer db.Close()
	storeUpcoming(t, db, cal, "hourly", upcomingVEvent("hourly", "hourly",
		"DTSTART:20000101T001000Z\r\nDTEND:20000101T001500Z\r\nRRULE:FREQ=HOURLY\r\n"))
	page := getUpcoming(t, app, token, "?from=2027-01-01T00:00:00Z&limit=2", 200)
	require.Len(t, page.Events, 2)
	assert.Equal(t, "2027-01-01T00:10:00Z", page.Events[0].Start.UTC().Format(time.RFC3339))
	assert.Equal(t, "2027-01-01T01:10:00Z", page.Events[1].Start.UTC().Format(time.RFC3339))
	assert.True(t, page.Truncated, "the series goes on")

	// Counted from its real DTSTART (a COUNT rule is never fast-forwarded),
	// this series spends the 100,000 iterations 28 hours before `from`.
	require.NoError(t, db.DB().Where("uuid = ?", "hourly").Delete(&calendar.CalendarObject{}).Error)
	storeUpcoming(t, db, cal, "capped", upcomingVEvent("capped", "capped",
		"DTSTART:20261230T000000Z\r\nDTEND:20261230T000001Z\r\nRRULE:FREQ=SECONDLY;COUNT=1000000\r\n"))
	storeUpcoming(t, db, cal, "single", upcomingVEvent("single", "single",
		"DTSTART:20270101T090000Z\r\nDTEND:20270101T100000Z\r\n"))
	page = getUpcoming(t, app, token, "?from=2027-01-01T00:00:00Z&limit=5", 200)
	assert.Equal(t, []string{"single"}, upcomingSummaries(page))
	assert.True(t, page.Truncated, "the cap may have hidden occurrences")
}

// An object whose iCalendar no longer decodes is skipped and logged instead of
// failing the page for everyone who can read its calendar.
func TestUpcomingSkipsUndecodableObjects(t *testing.T) {
	app, db, _, cal, token := setupEventHandlerTest(t)
	defer db.Close()
	bad := storeUpcoming(t, db, cal, "bad", upcomingVEvent("bad", "bad", "DTSTART:20270101T080000Z\r\nDTEND:20270101T083000Z\r\n"))
	require.NoError(t, db.DB().Model(bad).UpdateColumn("i_cal_data", "BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\n").Error)
	storeUpcoming(t, db, cal, "good", upcomingVEvent("good", "good", "DTSTART:20270101T090000Z\r\nDTEND:20270101T093000Z\r\n"))
	page := getUpcoming(t, app, token, "?from=2027-01-01T00:00:00Z&limit=1", 200)
	assert.Equal(t, []string{"good"}, upcomingSummaries(page))
	assert.False(t, page.Truncated)
}
