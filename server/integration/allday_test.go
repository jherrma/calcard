//go:build integration

package integration_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDAVAllDayEventOfNoLength (#315): an all-day event a CalDAV client stored
// with DTEND = DTSTART is served back as it was written, while the REST list
// shows it as the one day it means, alone and as a series.
func TestDAVAllDayEventOfNoLength(t *testing.T) {
	email := "allday-dav@example.test"
	token, username := registerAndLoginFull(t, email, "alldaySecret!123", "All Day")
	_, appPass := createAppPassword(t, token, "allday")
	_, calUUID := createCalendar(t, token, "All day", "#3b82f6")
	calPath := calendarPath(t, token, calUUID)

	put := func(uid, extra string) {
		t.Helper()
		ics := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//test//EN\r\nBEGIN:VEVENT\r\nUID:" + uid + "\r\n" +
			"DTSTAMP:20270101T000000Z\r\nDTSTART;VALUE=DATE:20270401\r\nDTEND;VALUE=DATE:20270401\r\n" + extra +
			"SUMMARY:" + uid + "\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
		path := "/dav/" + username + "/calendars/" + calPath + "/" + uid + ".ics"
		status, _, body := davCall(t, http.MethodPut, path, email, appPass, ics, map[string]string{"Content-Type": "text/calendar"})
		require.Equal(t, http.StatusCreated, status, string(body))
		status, _, body = davCall(t, http.MethodGet, path, email, appPass, "", nil)
		require.Equal(t, http.StatusOK, status)
		for _, line := range []string{"DTSTART;VALUE=DATE:20270401\r\n", "DTEND;VALUE=DATE:20270401\r\n"} {
			assert.Contains(t, string(body), line)
		}
	}
	put("single", "")
	put("weekly", "RRULE:FREQ=WEEKLY;COUNT=2\r\n")

	assert.Len(t, listEvents(t, token, calUUID, "?start=2027-04-01T08:00:00Z&end=2027-04-02T00:00:00Z"), 2)
	assert.Len(t, listEvents(t, token, calUUID, "?start=2027-04-08T08:00:00Z&end=2027-04-09T00:00:00Z"), 1, "the last occurrence")
	assert.Empty(t, listEvents(t, token, calUUID, "?start=2027-04-02T00:00:00Z&end=2027-04-03T00:00:00Z"), "the day after")
}
