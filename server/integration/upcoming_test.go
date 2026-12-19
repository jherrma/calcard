//go:build integration

package integration_test

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// upcomingResponse mirrors GET /api/v1/events/upcoming (#159), raw JSON.
type upcomingResponse struct {
	Events []struct {
		ID            string    `json:"id"`
		UID           string    `json:"uid"`
		Summary       string    `json:"summary"`
		Start         time.Time `json:"start"`
		RecurrenceID  *string   `json:"recurrence_id"`
		CalendarUUID  string    `json:"calendar_uuid"`
		CalendarName  string    `json:"calendar_name"`
		CalendarColor string    `json:"calendar_color"`
	} `json:"events"`
	Truncated bool `json:"truncated"`
}

func upcoming(t *testing.T, token, query string) upcomingResponse {
	t.Helper()
	var out upcomingResponse
	require.Equal(t, http.StatusOK, doJSONRaw(t, http.MethodGet, "/events/upcoming"+query, token, nil, &out))
	return out
}

func (r upcomingResponse) summaries() []string {
	out := make([]string, 0, len(r.Events))
	for _, e := range r.Events {
		out = append(out, e.Summary)
	}
	return out
}

// putUpcomingObject PUTs a VCALENDAR made of the given VEVENT blocks over CalDAV.
func putUpcomingObject(t *testing.T, collection, user, pass, uid, vevents string) {
	t.Helper()
	body := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//CalCard Integration Tests//EN\r\n" + vevents + "END:VCALENDAR\r\n"
	status, _, raw := davCall(t, "PUT", collection+uid+".ics", user, pass, body, map[string]string{
		"Content-Type": "text/calendar; charset=utf-8",
	})
	require.Containsf(t, []int{http.StatusCreated, http.StatusNoContent, http.StatusOK}, status, "PUT %s: %s", uid, string(raw))
}

func upcomingBlock(uid, summary, props string) string {
	return "BEGIN:VEVENT\r\nUID:" + uid + "\r\nDTSTAMP:20330101T000000Z\r\nSUMMARY:" + summary + "\r\n" + props + "END:VEVENT\r\n"
}

// TestUpcomingEvents runs GET /api/v1/events/upcoming as routes.go wires it
// (#159, #269): own and shared calendars only, overrides written over REST
// and over CalDAV (the has_overrides column set by both write paths), an
// override that moves a single event out of the window and one that moves it
// in, and `truncated` exactly at the limit.
func TestUpcomingEvents(t *testing.T) {
	const password = "upcomingSecret!123"
	email := "upcoming-269@example.test"
	token, username := registerAndLoginFull(t, email, password, "Upcoming Owner")
	_, calUUID := createCalendar(t, token, "Upcoming", "#112233")
	collection := "/dav/" + username + "/calendars/" + calendarPath(t, token, calUUID) + "/"
	_, appPass := createAppPassword(t, token, "upcoming")

	// A weekly series with one occurrence edited over REST (scope=this).
	start := time.Date(2033, 8, 1, 9, 0, 0, 0, time.UTC)
	var series struct {
		ID string `json:"id"`
	}
	require.Equal(t, http.StatusCreated, doJSONRaw(t, http.MethodPost, "/calendars/"+calUUID+"/events/", token, map[string]any{
		"summary": "Weekly", "start": start.Format(time.RFC3339), "end": start.Add(time.Hour).Format(time.RFC3339),
		"timezone": "UTC", "recurrence": map[string]any{"frequency": "WEEKLY", "count": 4},
	}, &series))
	status, raw := restCall(t, http.MethodPatch, fmt.Sprintf("/calendars/%s/events/%s?scope=this&recurrence_id=%s",
		calUUID, series.ID, start.AddDate(0, 0, 7).Format("20060102T150405Z")), token, map[string]any{"summary": "Weekly (edited)"})
	require.Equalf(t, http.StatusOK, status, "edit one occurrence: %s", errorMessage(raw))

	// Over CalDAV: a single event whose only occurrence moved into the past
	// (its indexed start says "upcoming"), and one stored in 2020 whose
	// occurrence moved into the window.
	putUpcomingObject(t, collection, email, appPass, "upcoming-moved-past",
		upcomingBlock("upcoming-moved-past", "Moved away", "DTSTART:20330801T080000Z\r\nDTEND:20330801T083000Z\r\n")+
			upcomingBlock("upcoming-moved-past", "Moved away", "RECURRENCE-ID:20330801T080000Z\r\nDTSTART:20330701T080000Z\r\nDTEND:20330701T083000Z\r\n"))
	putUpcomingObject(t, collection, email, appPass, "upcoming-moved-in",
		upcomingBlock("upcoming-moved-in", "Moved in", "DTSTART:20200101T100000Z\r\nDTEND:20200101T103000Z\r\n")+
			upcomingBlock("upcoming-moved-in", "Moved in", "RECURRENCE-ID:20200101T100000Z\r\nDTSTART:20330801T100000Z\r\nDTEND:20330801T103000Z\r\n"))

	// A calendar shared read-only with the owner, and one that is not shared.
	sharerToken := registerAndLogin(t, "upcoming-269-sharer@example.test", password, "Sharer")
	_, sharedUUID := createCalendar(t, sharerToken, "Team", "#445566")
	require.Equal(t, http.StatusCreated, doJSONRaw(t, http.MethodPost, "/calendars/"+sharedUUID+"/events/", sharerToken, map[string]any{
		"summary": "Team sync", "start": "2033-08-01T11:00:00Z", "end": "2033-08-01T11:30:00Z", "timezone": "UTC",
	}, nil))
	shareCalendarWith(t, sharerToken, sharedUUID, email, "read")
	strangerToken := registerAndLogin(t, "upcoming-269-stranger@example.test", password, "Stranger")
	_, strangerUUID := createCalendar(t, strangerToken, "Private", "#778899")
	require.Equal(t, http.StatusCreated, doJSONRaw(t, http.MethodPost, "/calendars/"+strangerUUID+"/events/", strangerToken, map[string]any{
		"summary": "Not yours", "start": "2033-08-01T08:50:00Z", "end": "2033-08-01T09:50:00Z", "timezone": "UTC",
	}, nil))

	const from = "?from=2033-08-01T00:00:00Z"
	page := upcoming(t, token, from+"&limit=4")
	assert.Equal(t, []string{"Weekly", "Moved in", "Team sync", "Weekly (edited)"}, page.summaries())
	assert.True(t, page.Truncated)
	require.Len(t, page.Events, 4)
	assert.Equal(t, sharedUUID, page.Events[2].CalendarUUID)
	assert.Equal(t, "Team", page.Events[2].CalendarName)
	require.NotNil(t, page.Events[3].RecurrenceID)
	assert.Equal(t, "20330808T090000Z", *page.Events[3].RecurrenceID)

	page = upcoming(t, token, from+"&limit=6")
	assert.Equal(t, []string{"Weekly", "Moved in", "Team sync", "Weekly (edited)", "Weekly", "Weekly"}, page.summaries())
	assert.False(t, page.Truncated, "exactly limit occurrences")

	// Both write paths stored has_overrides.
	var rows []struct {
		UID          string
		HasOverrides bool
	}
	require.NoError(t, testDB.Raw("SELECT uid, has_overrides FROM calendar_objects WHERE calendar_id = (SELECT id FROM calendars WHERE uuid = ?) AND deleted_at IS NULL ORDER BY uid", calUUID).
		Scan(&rows).Error)
	got := map[string]bool{}
	for _, r := range rows {
		got[r.UID] = r.HasOverrides
	}
	assert.Len(t, got, 3)
	assert.True(t, got["upcoming-moved-past"])
	assert.True(t, got["upcoming-moved-in"])
	for uid, has := range got {
		if uid != "upcoming-moved-past" && uid != "upcoming-moved-in" {
			assert.True(t, has, "the REST series with its edited occurrence (%s)", uid)
		}
	}
}

// TestUpcomingLongRunningSeries: a minutely series that began years before
// `from` used to exhaust the 100,000-iteration budget counted from DTSTART
// and vanish behind truncated=true. It is now expanded from close to `from`.
func TestUpcomingLongRunningSeries(t *testing.T) {
	const password = "upcomingSecret!123"
	email := "upcoming-269-dense@example.test"
	token, username := registerAndLoginFull(t, email, password, "Dense")
	_, calUUID := createCalendar(t, token, "Dense", "#123123")
	collection := "/dav/" + username + "/calendars/" + calendarPath(t, token, calUUID) + "/"
	_, appPass := createAppPassword(t, token, "dense")
	putUpcomingObject(t, collection, email, appPass, "upcoming-every-15-minutes",
		upcomingBlock("upcoming-every-15-minutes", "Every 15 minutes",
			"DTSTART;TZID=Europe/Berlin:20250101T000500\r\nDTEND;TZID=Europe/Berlin:20250101T001000\r\nRRULE:FREQ=MINUTELY;INTERVAL=15\r\n"))

	page := upcoming(t, token, "?from=2033-08-01T00:00:00Z&limit=3")
	require.Len(t, page.Events, 3)
	for i, want := range []string{"2033-08-01T00:05:00Z", "2033-08-01T00:20:00Z", "2033-08-01T00:35:00Z"} {
		assert.Equal(t, want, page.Events[i].Start.UTC().Format(time.RFC3339))
	}
	assert.True(t, page.Truncated, "the series goes on")
}
