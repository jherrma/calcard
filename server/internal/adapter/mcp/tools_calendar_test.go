package mcp

import (
	"strings"
	"testing"
	"time"

	"github.com/jherrma/caldav-server/internal/domain/calendar"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestListCalendarsReturnsOwnedAndShared(t *testing.T) {
	e := newTestEnv(t)
	alice := e.newUser("alice@example.com")
	bob := e.newUser("bob@example.com")

	own := e.newCalendar(alice.ID, "Work")
	bobs := e.newCalendar(bob.ID, "Bob private")
	shared := e.newCalendar(bob.ID, "Bob shared")
	e.shareCalendar(shared, alice.ID, "read")

	payload, isErr := e.call(alice.ID, "list_calendars", nil)
	require.False(t, isErr)

	byID := map[string]map[string]interface{}{}
	for _, raw := range payload["calendars"].([]interface{}) {
		c := raw.(map[string]interface{})
		byID[c["id"].(string)] = c
	}

	require.Contains(t, byID, own.UUID, "the caller's own calendar must be listed")
	assert.Equal(t, "owner", byID[own.UUID]["permission"])
	assert.Equal(t, false, byID[own.UUID]["shared"])

	require.Contains(t, byID, shared.UUID, "a calendar shared with the caller must be listed")
	assert.Equal(t, "read", byID[shared.UUID]["permission"])
	assert.Equal(t, true, byID[shared.UUID]["shared"])

	// The load-bearing assertion: MCP must not widen what the user can see.
	assert.NotContains(t, byID, bobs.UUID, "another user's unshared calendar must not be listed")
}

func TestCreateEventThenGetEvents(t *testing.T) {
	e := newTestEnv(t)
	alice := e.newUser("alice@example.com")
	cal := e.newCalendar(alice.ID, "Work")

	created, isErr := e.call(alice.ID, "create_event", map[string]interface{}{
		"calendar_id": cal.UUID,
		"title":       "Team Standup",
		"start":       "2026-03-06T09:00:00Z",
		"end":         "2026-03-06T09:30:00Z",
		"location":    "Room 1",
	})
	require.False(t, isErr, "create_event failed: %v", created["error"])
	assert.Equal(t, true, created["created"])

	event := created["event"].(map[string]interface{})
	eventID := event["id"].(string)
	require.NotEmpty(t, eventID, "a created event must carry the id needed to update or delete it")
	assert.Equal(t, cal.UUID, event["calendar_id"],
		"the event must report the calendar UUID the caller passed, not an internal id")

	listed, isErr := e.call(alice.ID, "get_events", map[string]interface{}{
		"calendar_id": cal.UUID,
		"start":       "2026-03-01T00:00:00Z",
		"end":         "2026-03-31T00:00:00Z",
	})
	require.False(t, isErr)
	events := listed["events"].([]interface{})
	require.Len(t, events, 1)
	assert.Equal(t, "Team Standup", events[0].(map[string]interface{})["title"])
}

func TestCreateEventRejectedOnReadOnlyShare(t *testing.T) {
	e := newTestEnv(t)
	alice := e.newUser("alice@example.com")
	bob := e.newUser("bob@example.com")
	cal := e.newCalendar(bob.ID, "Bob")
	e.shareCalendar(cal, alice.ID, "read")

	result := e.callRaw(alice.ID, "create_event", map[string]interface{}{
		"calendar_id": cal.UUID,
		"title":       "Sneaky",
		"start":       "2026-03-06T09:00:00Z",
		"end":         "2026-03-06T10:00:00Z",
	})
	require.True(t, result.IsError, "a read-only share must refuse a write")
	assert.Contains(t, result.Content[0].Text, "read-only")

	// And nothing was written.
	listed, _ := e.call(bob.ID, "get_events", map[string]interface{}{"calendar_id": cal.UUID})
	assert.Empty(t, listed["events"])
}

func TestReadWriteShareCanCreateEvent(t *testing.T) {
	e := newTestEnv(t)
	alice := e.newUser("alice@example.com")
	bob := e.newUser("bob@example.com")
	cal := e.newCalendar(bob.ID, "Bob")
	e.shareCalendar(cal, alice.ID, "read-write")

	created, isErr := e.call(alice.ID, "create_event", map[string]interface{}{
		"calendar_id": cal.UUID,
		"title":       "Joint review",
		"start":       "2026-03-06T09:00:00Z",
		"end":         "2026-03-06T10:00:00Z",
	})
	require.False(t, isErr, "a read-write share must permit a write: %v", created["error"])
	assert.Equal(t, true, created["created"])
}

func TestEventToolsRefuseForeignCalendar(t *testing.T) {
	e := newTestEnv(t)
	alice := e.newUser("alice@example.com")
	bob := e.newUser("bob@example.com")
	bobsCal := e.newCalendar(bob.ID, "Bob private")

	for _, tc := range []struct {
		tool string
		args map[string]interface{}
	}{
		{"get_events", map[string]interface{}{"calendar_id": bobsCal.UUID}},
		{"create_event", map[string]interface{}{
			"calendar_id": bobsCal.UUID, "title": "x",
			"start": "2026-03-06T09:00:00Z", "end": "2026-03-06T10:00:00Z",
		}},
	} {
		result := e.callRaw(alice.ID, tc.tool, tc.args)
		assert.True(t, result.IsError, "%s must refuse another user's calendar", tc.tool)
		require.NotEmpty(t, result.Content)
		// The same answer as for a calendar that does not exist (#277, finding 21).
		unknown := e.callRaw(alice.ID, tc.tool, withCalendarID(tc.args, "00000000-0000-0000-0000-000000000000"))
		require.NotEmpty(t, unknown.Content)
		assert.Equal(t, "No calendar with id "+bobsCal.UUID+" is readable by you.", result.Content[0].Text, tc.tool)
		assert.Equal(t, "No calendar with id 00000000-0000-0000-0000-000000000000 is readable by you.",
			unknown.Content[0].Text, "%s must not tell a foreign calendar from an unknown one", tc.tool)
	}
}

// withCalendarID returns a copy of args naming another calendar.
func withCalendarID(args map[string]interface{}, id string) map[string]interface{} {
	out := make(map[string]interface{}, len(args))
	for k, v := range args {
		out[k] = v
	}
	out["calendar_id"] = id
	return out
}

func TestUpdateAndDeleteEvent(t *testing.T) {
	e := newTestEnv(t)
	alice := e.newUser("alice@example.com")
	cal := e.newCalendar(alice.ID, "Work")

	created, _ := e.call(alice.ID, "create_event", map[string]interface{}{
		"calendar_id": cal.UUID,
		"title":       "Draft",
		"start":       "2026-03-06T09:00:00Z",
		"end":         "2026-03-06T10:00:00Z",
	})
	eventID := created["event"].(map[string]interface{})["id"].(string)

	updated, isErr := e.call(alice.ID, "update_event", map[string]interface{}{
		"event_id": eventID,
		"title":    "Final",
		"location": "Room 2",
	})
	require.False(t, isErr, "update_event failed: %v", updated["error"])
	event := updated["event"].(map[string]interface{})
	assert.Equal(t, "Final", event["title"])
	assert.Equal(t, "Room 2", event["location"])
	assert.Equal(t, "2026-03-06T09:00:00Z", event["start"],
		"a partial update must leave untouched fields alone")

	deleted, isErr := e.call(alice.ID, "delete_event", map[string]interface{}{"event_id": eventID})
	require.False(t, isErr, "delete_event failed: %v", deleted["error"])
	assert.Equal(t, true, deleted["deleted"])

	listed, _ := e.call(alice.ID, "get_events", map[string]interface{}{"calendar_id": cal.UUID})
	assert.Empty(t, listed["events"])
}

func TestUpdateEventRejectsMalformedTime(t *testing.T) {
	e := newTestEnv(t)
	alice := e.newUser("alice@example.com")
	cal := e.newCalendar(alice.ID, "Work")
	created, _ := e.call(alice.ID, "create_event", map[string]interface{}{
		"calendar_id": cal.UUID, "title": "x",
		"start": "2026-03-06T09:00:00Z", "end": "2026-03-06T10:00:00Z",
	})
	eventID := created["event"].(map[string]interface{})["id"].(string)

	result := e.callRaw(alice.ID, "update_event", map[string]interface{}{
		"event_id": eventID,
		"start":    "tomorrow morning",
	})
	require.True(t, result.IsError)
	assert.Contains(t, result.Content[0].Text, "start",
		"the error must name the offending field so the model can fix the right one")
}

func TestSearchEventsSpansCalendarsAndIgnoresDateWindow(t *testing.T) {
	e := newTestEnv(t)
	alice := e.newUser("alice@example.com")
	bob := e.newUser("bob@example.com")
	own := e.newCalendar(alice.ID, "Work")
	shared := e.newCalendar(bob.ID, "Bob shared")
	e.shareCalendar(shared, alice.ID, "read")
	hidden := e.newCalendar(bob.ID, "Bob private")

	// One match well in the past, one in a shared calendar, one unreachable.
	mustCreate(t, e, alice.ID, own.UUID, "Budget review 2019", "2019-05-06T09:00:00Z", "2019-05-06T10:00:00Z")
	mustCreate(t, e, bob.ID, shared.UUID, "Budget planning", "2026-05-06T09:00:00Z", "2026-05-06T10:00:00Z")
	mustCreate(t, e, bob.ID, hidden.UUID, "Budget secret", "2026-05-07T09:00:00Z", "2026-05-07T10:00:00Z")

	payload, isErr := e.call(alice.ID, "search_events", map[string]interface{}{"query": "budget"})
	require.False(t, isErr, "search_events failed: %v", payload["error"])

	titles := map[string]bool{}
	for _, raw := range payload["matches"].([]interface{}) {
		m := raw.(map[string]interface{})
		titles[m["event"].(map[string]interface{})["title"].(string)] = true
	}

	assert.True(t, titles["Budget review 2019"], "search has no implicit date bound, so a 2019 event must be found")
	assert.True(t, titles["Budget planning"], "a shared calendar must be searched")
	assert.False(t, titles["Budget secret"], "an unshared calendar must not be searched")
}

func TestSearchEventsRejectsShortQuery(t *testing.T) {
	e := newTestEnv(t)
	alice := e.newUser("alice@example.com")

	result := e.callRaw(alice.ID, "search_events", map[string]interface{}{"query": "a"})
	require.True(t, result.IsError)
	assert.Contains(t, result.Content[0].Text, "2 characters")
}

// TestEventTextIsPlain pins DECISIONS 9 on the MCP event tools: the title,
// description and location a model sends are plain text, stored escaped ONCE
// (RFC 5545 §3.3.11) and answered back exactly as sent by create_event,
// get_events and search_events, so a value the model read can be sent back
// unchanged without gaining a backslash.
func TestEventTextIsPlain(t *testing.T) {
	e := newTestEnv(t)
	alice := e.newUser("alice@example.com")
	cal := e.newCalendar(alice.ID, "Work")

	const (
		title       = `Buy milk, eggs; x \ y`
		description = "Line one, a; b \\ c\nline two"
		location    = `Room 1, floor 2; east \ wing`
	)
	created, isErr := e.call(alice.ID, "create_event", map[string]interface{}{
		"calendar_id": cal.UUID,
		"title":       title,
		"description": description,
		"location":    location,
		"start":       "2026-03-06T09:00:00Z",
		"end":         "2026-03-06T09:30:00Z",
	})
	require.False(t, isErr, "create_event failed: %v", created["error"])

	plain := func(where string, ev map[string]interface{}) {
		t.Helper()
		assert.Equal(t, title, ev["title"], "%s: the title is plain text", where)
		assert.Equal(t, description, ev["description"], "%s: the description is plain text", where)
		assert.Equal(t, location, ev["location"], "%s: the location is plain text", where)
	}
	event := created["event"].(map[string]interface{})
	plain("create_event", event)

	stored, err := e.calRepo.GetCalendarObjectByUUID(e.ctx(), event["id"].(string))
	require.NoError(t, err)
	assert.Contains(t, stored.ICalData, `SUMMARY:Buy milk\, eggs\; x \\ y`+"\r\n",
		"the stored iCalendar escapes the title exactly once")
	assert.Contains(t, stored.ICalData, `DESCRIPTION:Line one\, a\; b \\ c\nline two`+"\r\n",
		"the description's newline is stored as \\n, its specials escaped once")
	assert.Contains(t, stored.ICalData, `LOCATION:Room 1\, floor 2\; east \\ wing`+"\r\n")

	listed, isErr := e.call(alice.ID, "get_events", map[string]interface{}{
		"calendar_id": cal.UUID,
		"start":       "2026-03-01T00:00:00Z",
		"end":         "2026-03-31T00:00:00Z",
	})
	require.False(t, isErr, "get_events failed: %v", listed["error"])
	events := listed["events"].([]interface{})
	require.Len(t, events, 1)
	plain("get_events", events[0].(map[string]interface{}))

	// The search matches the plain text, specials included.
	found, isErr := e.call(alice.ID, "search_events", map[string]interface{}{"query": "milk, eggs; x"})
	require.False(t, isErr, "search_events failed: %v", found["error"])
	matches := found["matches"].([]interface{})
	require.Len(t, matches, 1, "search_events must find the event by its plain title")
	plain("search_events", matches[0].(map[string]interface{})["event"].(map[string]interface{}))
}

// mustCreate creates an event through the tool surface and fails the test if it
// does not land.
func mustCreate(t *testing.T, e *testEnv, userID uint, calendarUUID, title, start, end string) string {
	t.Helper()
	created, isErr := e.call(userID, "create_event", map[string]interface{}{
		"calendar_id": calendarUUID,
		"title":       title,
		"start":       start,
		"end":         end,
	})
	require.False(t, isErr, "create_event(%s) failed: %v", title, created["error"])
	return created["event"].(map[string]interface{})["id"].(string)
}

// TestGetEventsWithoutAWindow (#293): the description promises the whole
// calendar when start and end are omitted; the answer used to be empty. One
// bound alone leaves the other side open, and the 200-event cap keeps the
// earliest ones whatever order the objects are stored in.
func TestGetEventsWithoutAWindow(t *testing.T) {
	e := newTestEnv(t)
	alice := e.newUser("alice@example.com")
	cal := e.newCalendar(alice.ID, "Work")
	mustCreate(t, e, alice.ID, cal.UUID, "Second", "2026-03-06T09:00:00Z", "2026-03-06T10:00:00Z")
	mustCreate(t, e, alice.ID, cal.UUID, "First", "1999-03-06T09:00:00Z", "1999-03-06T10:00:00Z")

	for name, tc := range map[string]struct {
		window map[string]interface{}
		want   []string
	}{
		"no bounds":  {map[string]interface{}{}, []string{"First", "Second"}},
		"start only": {map[string]interface{}{"start": "2026-01-01"}, []string{"Second"}},
		"end only":   {map[string]interface{}{"end": "2026-01-01"}, []string{"First"}},
	} {
		tc.window["calendar_id"] = cal.UUID
		got, isErr := e.call(alice.ID, "get_events", tc.window)
		require.False(t, isErr, "%s: %v", name, got["error"])
		assert.Equal(t, tc.want, eventTitles(t, got, "events"), name)
		assert.NotContains(t, got, "truncated", name)
	}

	endless := &calendar.CalendarObject{UUID: "endless", CalendarID: cal.ID, UID: "endless", Path: "endless.ics", ETag: "e",
		ICalData: "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Test//EN\r\nBEGIN:VEVENT\r\nUID:endless\r\nDTSTAMP:20260101T000000Z\r\n" +
			"DTSTART:20000101T080000Z\r\nDTEND:20000101T081500Z\r\nRRULE:FREQ=DAILY\r\nSUMMARY:Endless\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"}
	require.NoError(t, endless.PopulateDenormFieldsFromICal())
	require.NoError(t, e.calRepo.CreateCalendarObject(e.ctx(), endless))

	got, isErr := e.call(alice.ID, "get_events", map[string]interface{}{"calendar_id": cal.UUID, "start": "2026-03-06"})
	require.False(t, isErr, "%v", got["error"])
	titles := eventTitles(t, got, "events")
	require.Len(t, titles, maxEventResults)
	assert.Equal(t, []string{"Endless", "Second", "Endless"}, titles[:3], "the cap must keep the earliest events of every object")
	assert.Equal(t, true, got["truncated"])
	assert.Contains(t, got["note"], "later start")
}

// An all-day event whose end is its start date is one day: get_events lists it
// and find_free_slots counts the day as busy (#315). A row stored before the fix
// (DTEND = DTSTART, end_time = start_time) is found too.
func TestAllDayEventEndingOnItsStartDate(t *testing.T) {
	e := newTestEnv(t)
	alice := e.newUser("alice@example.com")
	cal := e.newCalendar(alice.ID, "Private")
	create := func(title, day, timezone string) string {
		created, isErr := e.call(alice.ID, "create_event", map[string]interface{}{
			"calendar_id": cal.UUID, "title": title, "start": day, "end": day, "all_day": true, "timezone": timezone})
		require.False(t, isErr, "%v", created)
		return created["event"].(map[string]interface{})["id"].(string)
	}
	create("New", "2027-04-01", "")
	create("West of UTC", "2027-04-03", "America/New_York")
	old := create("Old", "2027-04-05", "")
	var row calendar.CalendarObject
	require.NoError(t, e.db.Where("uuid = ?", old).First(&row).Error)
	row.EndTime = row.StartTime
	row.ICalData = strings.Replace(row.ICalData, "DTEND;VALUE=DATE:20270406", "DTEND;VALUE=DATE:20270405", 1)
	require.NoError(t, e.db.Save(&row).Error)

	for day, title := range map[string]string{"2027-04-01": "New", "2027-04-03": "West of UTC", "2027-04-05": "Old"} {
		date, err := time.Parse(time.DateOnly, day)
		require.NoError(t, err)
		next := date.AddDate(0, 0, 1).Format(time.DateOnly)
		listed, isErr := e.call(alice.ID, "get_events", map[string]interface{}{
			"calendar_id": cal.UUID, "start": day + "T08:00:00Z", "end": next})
		require.False(t, isErr, "%v", listed)
		events := listed["events"].([]interface{})
		require.Len(t, events, 1, day)
		event := events[0].(map[string]interface{})
		assert.Equal(t, []interface{}{title, day + "T00:00:00Z", next + "T00:00:00Z"},
			[]interface{}{event["title"], event["start"], event["end"]})

		free, isErr := e.call(alice.ID, "find_free_slots", map[string]interface{}{
			"start": day, "end": next, "duration_minutes": 60, "include_all_day": true})
		require.False(t, isErr, "%v", free)
		assert.Empty(t, free["free_slots"], day)
	}
}

// The dates of an all-day event are kept as written by create_event and
// update_event, in any form and with a timezone on either side of UTC (#317).
func TestAllDayDatesKeptInEveryTimezone(t *testing.T) {
	e := newTestEnv(t)
	alice := e.newUser("alice@example.com")
	cal := e.newCalendar(alice.ID, "Private")
	dates := func(t *testing.T, tool string, args map[string]interface{}) (string, []interface{}) {
		t.Helper()
		got, isErr := e.call(alice.ID, tool, args)
		require.False(t, isErr, "%s: %v", tool, got)
		event := got["event"].(map[string]interface{})
		return event["id"].(string), []interface{}{event["all_day"], event["start"], event["end"]}
	}
	for _, zone := range []string{"Pacific/Pago_Pago", "America/New_York", "Europe/Berlin", "Pacific/Kiritimati"} { // UTC-11 to UTC+14
		for _, clock := range []string{"", "T00:00:00Z", "T23:30:00Z", "T00:00:00+14:00", "T23:30:00-11:00"} {
			t.Run(zone+" "+clock, func(t *testing.T) {
				id, got := dates(t, "create_event", map[string]interface{}{"calendar_id": cal.UUID, "title": "Trip",
					"start": "2027-04-01" + clock, "end": "2027-04-03" + clock, "all_day": true, "timezone": zone})
				assert.Equal(t, []interface{}{true, "2027-04-01T00:00:00Z", "2027-04-03T00:00:00Z"}, got, "created")
				_, got = dates(t, "update_event", map[string]interface{}{"event_id": id,
					"start": "2027-04-12" + clock, "end": "2027-04-14" + clock, "timezone": zone})
				assert.Equal(t, []interface{}{true, "2027-04-12T00:00:00Z", "2027-04-14T00:00:00Z"}, got, "updated")
			})
		}
	}
}

// A plain date is also taken for a timed event that the same update_event makes
// all-day (#317).
func TestUpdateEventMadeAllDayWithPlainDates(t *testing.T) {
	e := newTestEnv(t)
	alice := e.newUser("alice@example.com")
	cal := e.newCalendar(alice.ID, "Private")
	created, isErr := e.call(alice.ID, "create_event", map[string]interface{}{"calendar_id": cal.UUID, "title": "Call",
		"start": "2027-04-01T10:00:00Z", "end": "2027-04-01T11:00:00Z"})
	require.False(t, isErr, "%v", created)
	updated, isErr := e.call(alice.ID, "update_event", map[string]interface{}{
		"event_id": created["event"].(map[string]interface{})["id"], "start": "2027-04-12", "end": "2027-04-14", "all_day": true})
	require.False(t, isErr, "%v", updated)
	event := updated["event"].(map[string]interface{})
	assert.Equal(t, []interface{}{true, "2027-04-12T00:00:00Z", "2027-04-14T00:00:00Z"},
		[]interface{}{event["all_day"], event["start"], event["end"]})
}
