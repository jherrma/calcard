//go:build integration

package integration_test

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The contact birthday calendar and contact dates (#254) over the real socket.

type birthdayCal struct {
	ID         uint   `json:"id"`
	UUID       string `json:"uuid"`
	Name       string `json:"name"`
	Color      string `json:"color"`
	Path       string `json:"path"`
	CTag       string `json:"ctag"`
	SyncToken  string `json:"sync_token"`
	Generated  bool   `json:"generated"`
	Subscribed bool   `json:"subscribed"`
	Kind       string `json:"kind"`
	Permission string `json:"permission"`
}

// birthdayCalendarOf finds the caller's generated calendar in GET /calendars
// (which creates it on first need).
func birthdayCalendarOf(t *testing.T, token string) birthdayCal {
	t.Helper()
	var resp struct {
		Calendars []birthdayCal `json:"calendars"`
	}
	require.Equal(t, http.StatusOK, doJSONRaw(t, http.MethodGet, "/calendars", token, nil, &resp))
	var found []birthdayCal
	for _, c := range resp.Calendars {
		if c.Generated && c.Permission == "owner" {
			found = append(found, c)
		}
	}
	require.Len(t, found, 1, "exactly one birthday calendar")
	return found[0]
}

// birthdaySummaries lists the summaries of the birthday calendar's events
// (one year back to two years ahead, with margin), sorted.
func birthdaySummaries(t *testing.T, token, calUUID string) []string {
	t.Helper()
	var resp struct {
		Events []eventPayload `json:"events"`
	}
	now := time.Now().UTC()
	path := fmt.Sprintf("/calendars/%s/events?start=%s&end=%s", calUUID,
		now.AddDate(-1, 0, -3).Format(time.RFC3339), now.AddDate(2, 0, 3).Format(time.RFC3339))
	require.Equal(t, http.StatusOK, doJSONRaw(t, http.MethodGet, path, token, nil, &resp))
	out := []string{}
	for _, e := range resp.Events {
		out = append(out, e.Summary)
	}
	sort.Strings(out)
	return out
}

func containsPrefix(list []string, prefix string) bool {
	for _, s := range list {
		if strings.HasPrefix(s, prefix) {
			return true
		}
	}
	return false
}

// soonDay is the first day at least n days from today (UTC) other than Feb 29:
// with a fixed birth year, a birthday on that day would mostly not exist.
func soonDay(n int) time.Time {
	day := time.Now().UTC().AddDate(0, 0, n)
	if day.Month() == time.February && day.Day() == 29 {
		return day.AddDate(0, 0, 1)
	}
	return day
}

// dateInYear is day's month and day in another year, as YYYY-MM-DD.
func dateInYear(year int, day time.Time) string {
	return fmt.Sprintf("%04d-%02d-%02d", year, day.Month(), day.Day())
}

func createContactJSON(t *testing.T, token, abUUID string, body map[string]any) string {
	t.Helper()
	var created struct {
		ID string `json:"id"`
	}
	code := doJSONRaw(t, http.MethodPost, "/addressbooks/"+abUUID+"/contacts", token, body, &created)
	require.Equal(t, http.StatusCreated, code)
	return created.ID
}

func setPreference(t *testing.T, token, key, value string) {
	t.Helper()
	status, body := restCall(t, http.MethodPatch, "/users/me/preferences", token,
		map[string]any{"preferences": map[string]string{key: value}})
	require.Equalf(t, http.StatusOK, status, "preference: %s", body)
}

func TestBirthdayCalendar(t *testing.T) {
	const pw = "BirthdayPass!123"
	ownerEmail := "bday-owner@example.test"
	token, username := registerAndLoginFull(t, ownerEmail, pw, "Bday Owner")
	readerEmail := "bday-reader@example.test"
	reader, _ := registerAndLoginFull(t, readerEmail, pw, "Bday Reader")

	// A birthday two days from now, born 1994: this year's event shows the age.
	soon := soonDay(2)
	bday := dateInYear(1994, soon)
	age := soon.Year() - 1994
	title := fmt.Sprintf("John Doe (%d years)", age)

	cal := birthdayCalendarOf(t, token)
	assert.Equal(t, "Birthdays", cal.Name)
	assert.Equal(t, "#ffc107", cal.Color)
	assert.False(t, cal.Subscribed)
	assert.Equal(t, "events", cal.Kind)

	_, abUUID := createAddressBook(t, token, "Friends")
	johnID := createContactJSON(t, token, abUUID, map[string]any{"formatted_name": "John Doe", "birthday": bday})

	t.Run("events per year with age", func(t *testing.T) {
		// Last year's, this one, and next year's; the one after lies just past
		// the two years ahead.
		assert.Equal(t, []string{
			fmt.Sprintf("John Doe (%d years)", age-1), title, fmt.Sprintf("John Doe (%d years)", age+1),
		}, birthdaySummaries(t, token, cal.UUID))
	})

	t.Run("rename and recolour, not subscribed", func(t *testing.T) {
		status, body := restCall(t, http.MethodPatch, "/calendars/"+cal.UUID, token,
			map[string]any{"name": "Geburtstage", "color": "#123456"})
		require.Equalf(t, http.StatusOK, status, "%s", body)
		after := birthdayCalendarOf(t, token)
		assert.Equal(t, "Geburtstage", after.Name)
		assert.Equal(t, "#123456", after.Color)
		assert.False(t, after.Subscribed)
		// The rename survives a rebuild.
		setPreference(t, token, "birthday_reminder", "same_day_0900")
		assert.Equal(t, "Geburtstage", birthdayCalendarOf(t, token).Name)
	})

	davUser, davPass := createAppPassword(t, token, "bday-dav")
	collection := davURL(davUser, "calendars", cal.Path) + "/"

	t.Run("read-only over REST, CalDAV and MCP", func(t *testing.T) {
		status, _ := restCall(t, http.MethodPost, "/calendars/"+cal.UUID+"/events", token, map[string]any{
			"summary": "Party", "start": time.Now().UTC().Format(time.RFC3339),
			"end": time.Now().UTC().Add(time.Hour).Format(time.RFC3339),
		})
		assert.Equal(t, http.StatusForbidden, status, "REST create")

		var events struct {
			Events []eventPayload `json:"events"`
		}
		now := time.Now().UTC()
		require.Equal(t, http.StatusOK, doJSONRaw(t, http.MethodGet, fmt.Sprintf("/calendars/%s/events?start=%s&end=%s",
			cal.UUID, now.Format(time.RFC3339), now.AddDate(1, 0, 0).Format(time.RFC3339)), token, nil, &events))
		require.NotEmpty(t, events.Events)
		eventID := events.Events[0].ID
		status, _ = restCall(t, http.MethodPatch, "/calendars/"+cal.UUID+"/events/"+eventID, token, map[string]any{"summary": "x"})
		assert.Equal(t, http.StatusForbidden, status, "REST update")
		status, _ = restCall(t, http.MethodDelete, "/calendars/"+cal.UUID+"/events/"+eventID, token, nil)
		assert.Equal(t, http.StatusForbidden, status, "REST delete")

		status, _, body := davCall(t, http.MethodPut, collection+"intruder.ics", ownerEmail, davPass,
			"BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//T//EN\r\nBEGIN:VEVENT\r\nUID:dav@x\r\nDTSTAMP:20260101T000000Z\r\nDTSTART:20260901T100000Z\r\nSUMMARY:DAV\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n",
			map[string]string{"Content-Type": "text/calendar"})
		assert.Equalf(t, http.StatusForbidden, status, "DAV PUT: %s", body)

		uid := fmt.Sprintf("birthday-%s-%d@calcard", johnID, soon.Year())
		objPath := collection + strings.TrimSuffix(uid, "@calcard") + ".ics"
		status, _, body = davCall(t, http.MethodGet, objPath, ownerEmail, davPass, "", nil)
		require.Equalf(t, http.StatusOK, status, "DAV GET: %s", body)
		ics := string(body)
		assert.Contains(t, ics, "UID:"+uid)
		assert.Contains(t, ics, "SUMMARY:"+title)
		assert.Contains(t, ics, "TRIGGER:PT9H")
		status, _, _ = davCall(t, http.MethodDelete, objPath, ownerEmail, davPass, "", nil)
		assert.Equal(t, http.StatusForbidden, status, "DAV DELETE of an event")
		status, _, _ = davCall(t, http.MethodDelete, collection, ownerEmail, davPass, "", nil)
		assert.Equal(t, http.StatusForbidden, status, "DAV DELETE of the collection")

		status, _, body = davCall(t, "PROPFIND", collection, ownerEmail, davPass,
			`<?xml version="1.0" encoding="utf-8"?><propfind xmlns="DAV:"><prop><current-user-privilege-set/><displayname/></prop></propfind>`,
			depthHeader("0"))
		require.Equal(t, http.StatusMultiStatus, status)
		assert.Contains(t, string(body), "<read")
		assert.NotContains(t, string(body), "<write", "read-only privilege set")

		status, body = restCall(t, http.MethodDelete, "/calendars/"+cal.UUID, token, map[string]string{"confirmation": "DELETE"})
		assert.Equalf(t, http.StatusBadRequest, status, "REST delete of the calendar: %s", body)
		status, body = restCall(t, http.MethodPost, "/calendars/"+cal.UUID+"/shares", token,
			map[string]string{"user_identifier": readerEmail, "permission": "read"})
		assert.Equalf(t, http.StatusBadRequest, status, "share: %s", body)
		assert.Contains(t, errorMessage(body), "public link")

		mcp := mcpToken(t, token, "bday-mcp")
		out, isErr := mcpTool(t, mcp, "create_event", map[string]any{
			"calendar_id": cal.UUID, "title": "x",
			"start": "2026-09-01T10:00:00Z", "end": "2026-09-01T11:00:00Z",
		})
		assert.True(t, isErr, "MCP create_event must be refused: %v", out)
	})

	t.Run("CalDAV client sees it in the calendar home", func(t *testing.T) {
		status, _, body := davCall(t, "PROPFIND", davURL(davUser, "calendars")+"/", ownerEmail, davPass,
			propfindCalendarHomeBody, depthHeader("1"))
		require.Equal(t, http.StatusMultiStatus, status)
		assert.Contains(t, string(body), "Geburtstage")
		assert.Contains(t, string(body), cal.Path)
	})

	t.Run("unchanged rebuild keeps the ctag", func(t *testing.T) {
		before := birthdayCalendarOf(t, token)
		// An edit that changes neither the name nor the birthday.
		status, _ := restCall(t, http.MethodPatch, "/addressbooks/"+abUUID+"/contacts/"+johnID, token,
			map[string]any{"notes": "likes cake"})
		require.Equal(t, http.StatusOK, status)
		setPreference(t, token, "birthday_reminder", "same_day_0900") // a full rebuild, same output
		after := birthdayCalendarOf(t, token)
		assert.Equal(t, before.CTag, after.CTag)
		assert.Equal(t, before.SyncToken, after.SyncToken)
	})

	t.Run("reminder options", func(t *testing.T) {
		uid := fmt.Sprintf("birthday-%s-%d", johnID, soon.Year())
		get := func() string {
			_, _, body := davCall(t, http.MethodGet, collection+uid+".ics", ownerEmail, davPass, "", nil)
			return string(body)
		}
		before := birthdayCalendarOf(t, token).CTag
		setPreference(t, token, "birthday_reminder", "none")
		assert.NotContains(t, get(), "VALARM")
		assert.NotEqual(t, before, birthdayCalendarOf(t, token).CTag)
		setPreference(t, token, "birthday_reminder", "same_day_0600")
		assert.Contains(t, get(), "TRIGGER:PT6H")
		setPreference(t, token, "birthday_reminder", "day_before_0900")
		assert.Contains(t, get(), "TRIGGER:-PT15H")
		setPreference(t, token, "birthday_reminder", "same_day_0900")
		assert.Contains(t, get(), "TRIGGER:PT9H")
	})

	t.Run("alarms are listed and can be acknowledged", func(t *testing.T) {
		uid := fmt.Sprintf("birthday-%s-%d@calcard", johnID, soon.Year())
		alarms := alarmsOfUID(upcomingUntil(t, token), uid)
		require.Len(t, alarms, 1, "the birthday alarm is not skipped like a subscription's")
		assert.Equal(t, soon.Format("2006-01-02")+"T09:00:00Z", alarms[0].TriggerAt)
		assert.Equal(t, cal.UUID, alarms[0].CalendarUUID)
		assert.Equal(t, http.StatusNoContent, acknowledge(t, token, alarms[0].Key))
		assert.Empty(t, alarmsOfUID(upcomingUntil(t, token), uid))
	})

	t.Run("public feed", func(t *testing.T) {
		var enable struct {
			Token *string `json:"token"`
		}
		require.Equal(t, http.StatusOK, doJSONRaw(t, http.MethodPost, "/calendars/"+cal.UUID+"/public", token,
			map[string]bool{"enabled": true}, &enable))
		require.NotNil(t, enable.Token)
		first := *enable.Token
		status, headers, body := rawGet(t, baseURL+"/public/calendar/"+first+".ics")
		require.Equal(t, http.StatusOK, status)
		assert.Contains(t, string(body), "SUMMARY:"+title)
		assert.True(t, strings.HasPrefix(headers.Get("Cache-Control"), "private"), headers.Get("Cache-Control"))
		assert.NotContains(t, headers.Get("Cache-Control"), "public")

		var regen struct {
			Token *string `json:"token"`
		}
		require.Equal(t, http.StatusOK, doJSONRaw(t, http.MethodPost, "/calendars/"+cal.UUID+"/public/regenerate", token, nil, &regen))
		status, _, _ = rawGet(t, baseURL+"/public/calendar/"+first+".ics")
		assert.Equal(t, http.StatusNotFound, status, "old token")
		status, _, body = rawGet(t, baseURL+"/public/calendar/"+*regen.Token+".ics")
		require.Equal(t, http.StatusOK, status, "new token")
		assert.Contains(t, string(body), "SUMMARY:"+title)

		require.Equal(t, http.StatusOK, doJSONRaw(t, http.MethodPost, "/calendars/"+cal.UUID+"/public", token,
			map[string]bool{"enabled": false}, &enable))
		status, _, _ = rawGet(t, baseURL+"/public/calendar/"+*regen.Token+".ics")
		assert.Equal(t, http.StatusNotFound, status, "disabled")
	})

	t.Run("shared books, the reader toggle and revoking", func(t *testing.T) {
		readerCal := birthdayCalendarOf(t, reader)
		assert.Empty(t, birthdaySummaries(t, reader, readerCal.UUID))

		shareID := shareAddressBook(t, token, abUUID, readerEmail, "read")
		assert.Contains(t, birthdaySummaries(t, reader, readerCal.UUID), title, "shared read-only book")

		// The reader's events are read-only too.
		status, _ := restCall(t, http.MethodPost, "/calendars/"+readerCal.UUID+"/events", reader, map[string]any{
			"summary": "x", "start": "2026-09-01T10:00:00Z", "end": "2026-09-01T11:00:00Z"})
		assert.Equal(t, http.StatusForbidden, status)

		// The address book list carries the setting.
		shown := func() bool {
			t.Helper()
			var books struct {
				AddressBooks []struct {
					UUID string `json:"UUID"`
					Show *bool  `json:"show_in_birthday_calendar"`
				} `json:"addressbooks"`
			}
			require.Equal(t, http.StatusOK, doJSONRaw(t, http.MethodGet, "/addressbooks", reader, nil, &books))
			for _, b := range books.AddressBooks {
				if b.UUID == abUUID {
					require.NotNil(t, b.Show)
					return *b.Show
				}
			}
			require.Fail(t, "the shared book is not in the reader's list")
			return false
		}
		assert.True(t, shown(), "on by default")

		// Toggle off: gone for the reader only; the widget and MCP still list it.
		status, body := restCall(t, http.MethodPut, "/addressbooks/"+abUUID+"/birthday-calendar", reader,
			map[string]any{"show_in_birthday_calendar": false})
		require.Equalf(t, http.StatusOK, status, "%s", body)
		assert.Empty(t, birthdaySummaries(t, reader, readerCal.UUID))
		assert.Contains(t, birthdaySummaries(t, token, cal.UUID), title, "owner unaffected")
		assert.False(t, shown())
		status, _ = restCall(t, http.MethodPut, "/addressbooks/"+abUUID+"/birthday-calendar", reader,
			map[string]any{"show_in_birthday_calendar": true})
		require.Equal(t, http.StatusOK, status)
		assert.Contains(t, birthdaySummaries(t, reader, readerCal.UUID), title)

		// The toggle is reader-side: the owner's own book is refused, an
		// outsider gets a 404, a missing field a 400.
		status, _ = restCall(t, http.MethodPut, "/addressbooks/"+abUUID+"/birthday-calendar", token,
			map[string]any{"show_in_birthday_calendar": false})
		assert.Equal(t, http.StatusBadRequest, status)
		outsider := registerAndLogin(t, "bday-outsider@example.test", pw, "Outsider")
		status, _ = restCall(t, http.MethodPut, "/addressbooks/"+abUUID+"/birthday-calendar", outsider,
			map[string]any{"show_in_birthday_calendar": false})
		assert.Equal(t, http.StatusNotFound, status)
		status, _ = restCall(t, http.MethodPut, "/addressbooks/"+abUUID+"/birthday-calendar", reader, map[string]any{})
		assert.Equal(t, http.StatusBadRequest, status)

		// The reader's MCP sees the shared birthday.
		readerMCP := mcpToken(t, reader, "bday-reader-mcp")
		out, isErr := mcpTool(t, readerMCP, "list_upcoming_birthdays", map[string]any{"days": 7})
		require.False(t, isErr, "%v", out)
		assert.EqualValues(t, 1, out["count"])

		// The default horizon is a fixed 183 days, not six calendar months.
		out, isErr = mcpTool(t, readerMCP, "list_upcoming_birthdays", map[string]any{})
		require.False(t, isErr, "%v", out)
		today, err := time.Parse("2006-01-02", out["today"].(string))
		require.NoError(t, err)
		assert.Equal(t, today.AddDate(0, 0, 183).Format("2006-01-02"), out["until"])

		// Revoking the share removes the book everywhere for the reader.
		status, _ = restCall(t, http.MethodDelete, "/addressbooks/"+abUUID+"/shares/"+shareID, token, nil)
		require.Equal(t, http.StatusNoContent, status)
		assert.Empty(t, birthdaySummaries(t, reader, readerCal.UUID), "calendar")
		out, isErr = mcpTool(t, readerMCP, "list_upcoming_birthdays", map[string]any{"days": 7})
		require.False(t, isErr)
		assert.EqualValues(t, 0, out["count"], "MCP")
		out, isErr = mcpTool(t, readerMCP, "list_upcoming_birthdays", map[string]any{"address_book_id": abUUID})
		assert.True(t, isErr, "a revoked book is not readable")
		assert.Equal(t, "No address book with id "+abUUID+" is readable by you.", out["message"])
		var widget struct {
			Count int `json:"count"`
		}
		require.Equal(t, http.StatusOK, doJSONRaw(t, http.MethodGet, "/contact-dates/upcoming", reader, nil, &widget))
		assert.Zero(t, widget.Count, "widget")

		// A read-write share shows them as well.
		shareAddressBook(t, token, abUUID, readerEmail, "read-write")
		assert.Contains(t, birthdaySummaries(t, reader, readerCal.UUID), title, "shared read-write book")
	})

	t.Run("contact dates round-trip and stay out of the calendar", func(t *testing.T) {
		annDay := soonDay(3)
		ann := dateInYear(2010, annDay)
		// Far from the 30 days the widget is asked for below.
		farDay := soonDay(200)
		far := fmt.Sprintf("--%02d-%02d", farDay.Month(), farDay.Day())
		status, body := restCall(t, http.MethodPatch, "/addressbooks/"+abUUID+"/contacts/"+johnID, token, map[string]any{
			"dates": []map[string]any{
				{"label": "Birthday", "date": bday},
				{"label": "Wedding anniversary", "date": ann, "reminder": "day_before_0900"},
				{"label": "Anniversary", "date": far},
			},
		})
		require.Equalf(t, http.StatusOK, status, "%s", body)

		var c struct {
			Birthday string `json:"birthday"`
			Dates    []struct {
				Label    string  `json:"label"`
				Date     string  `json:"date"`
				Yearly   bool    `json:"yearly"`
				Reminder *string `json:"reminder"`
			} `json:"dates"`
		}
		require.Equal(t, http.StatusOK, doJSONRaw(t, http.MethodGet, "/addressbooks/"+abUUID+"/contacts/"+johnID, token, nil, &c))
		assert.Equal(t, bday, c.Birthday)
		got := map[string]string{}
		for _, d := range c.Dates {
			got[d.Label] = d.Date
			assert.True(t, d.Yearly)
		}
		assert.Equal(t, map[string]string{"Birthday": bday, "Wedding anniversary": ann, "Anniversary": far}, got)

		// CardDAV serves the labelled date; a client's edit of the label
		// comes back over REST.
		var abPath struct {
			Path string `json:"Path"`
		}
		require.Equal(t, http.StatusOK, doJSONRaw(t, http.MethodGet, "/addressbooks/"+abUUID, token, nil, &abPath))
		var contact struct {
			UID string `json:"uid"`
		}
		require.Equal(t, http.StatusOK, doJSONRaw(t, http.MethodGet, "/addressbooks/"+abUUID+"/contacts/"+johnID, token, nil, &contact))
		cardURL := davURL(davUser, "addressbooks", abPath.Path, contact.UID+".vcf")
		status, headers, vcf := davCall(t, http.MethodGet, cardURL, ownerEmail, davPass, "", nil)
		require.Equalf(t, http.StatusOK, status, "%s", vcf)
		assert.Contains(t, string(vcf), "X-ABDATE")
		assert.Contains(t, string(vcf), "Wedding anniversary")
		edited := strings.Replace(string(vcf), "Wedding anniversary", "Hochzeitstag", 1)
		status, _, body = davCall(t, http.MethodPut, cardURL, ownerEmail, davPass, edited,
			map[string]string{"Content-Type": "text/vcard", "If-Match": headers.Get("ETag")})
		require.Truef(t, status == http.StatusNoContent || status == http.StatusCreated || status == http.StatusOK, "PUT %d %s", status, body)
		require.Equal(t, http.StatusOK, doJSONRaw(t, http.MethodGet, "/addressbooks/"+abUUID+"/contacts/"+johnID, token, nil, &c))
		labels := []string{}
		for _, d := range c.Dates {
			labels = append(labels, d.Label)
		}
		assert.Contains(t, labels, "Hochzeitstag")

		// Only birthdays are in the calendar and its feed.
		assert.Equal(t, []string{
			fmt.Sprintf("John Doe (%d years)", age-1), title, fmt.Sprintf("John Doe (%d years)", age+1),
		}, birthdaySummaries(t, token, cal.UUID))

		// The widget lists both, sorted, with the years only when known.
		var widget struct {
			Dates []struct {
				Name      string `json:"name"`
				Label     string `json:"label"`
				Kind      string `json:"kind"`
				Date      string `json:"date"`
				Years     *int   `json:"years"`
				DaysUntil int    `json:"days_until"`
			} `json:"dates"`
			Count int `json:"count"`
		}
		require.Equal(t, http.StatusOK, doJSONRaw(t, http.MethodGet, "/contact-dates/upcoming?days=30", token, nil, &widget))
		require.Equal(t, 2, widget.Count, "the birthday and the wedding anniversary; the other is far off")
		assert.Equal(t, "Birthday", widget.Dates[0].Label)
		assert.Equal(t, "birthday", widget.Dates[0].Kind)
		assert.Equal(t, "other", widget.Dates[1].Kind)
		assert.Equal(t, age, *widget.Dates[0].Years)
		assert.Equal(t, "Hochzeitstag", widget.Dates[1].Label)
		assert.Equal(t, annDay.Year()-2010, *widget.Dates[1].Years)
		assert.LessOrEqual(t, widget.Dates[0].DaysUntil, widget.Dates[1].DaysUntil)

		status, _ = restCall(t, http.MethodGet, "/contact-dates/upcoming?days=0", token, nil)
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = restCall(t, http.MethodGet, "/contact-dates/upcoming?limit=abc", token, nil)
		assert.Equal(t, http.StatusBadRequest, status)

		// An invalid date is a 400 that changes nothing; an invalid BDAY
		// written by a client still saves.
		status, _ = restCall(t, http.MethodPatch, "/addressbooks/"+abUUID+"/contacts/"+johnID, token, map[string]any{
			"dates": []map[string]any{{"label": "X", "date": "2023-02-29"}},
		})
		assert.Equal(t, http.StatusBadRequest, status)
		badURL := davURL(davUser, "addressbooks", abPath.Path, "bad-bday.vcf")
		status, _, body = davCall(t, http.MethodPut, badURL, ownerEmail, davPass,
			"BEGIN:VCARD\r\nVERSION:3.0\r\nUID:bad-bday\r\nFN:Bad Bday\r\nBDAY:2023-13-40\r\nEND:VCARD\r\n",
			map[string]string{"Content-Type": "text/vcard"})
		assert.Truef(t, status == http.StatusCreated || status == http.StatusNoContent, "%d %s", status, body)
		status, _, vcf = davCall(t, http.MethodGet, badURL, ownerEmail, davPass, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Contains(t, string(vcf), "BDAY:2023-13-40", "stored unchanged")
	})

	t.Run("deleting the contact removes its events", func(t *testing.T) {
		status, _ := restCall(t, http.MethodDelete, "/addressbooks/"+abUUID+"/contacts/"+johnID, token, nil)
		require.Equal(t, http.StatusNoContent, status)
		assert.False(t, containsPrefix(birthdaySummaries(t, token, cal.UUID), "John Doe"))
	})
	_ = username
}

// TestContactDateReminders (#254): an anniversary fires through
// GET /alarms/upcoming with the contact_date_reminder default unless the date
// has its own, and POST /alarms/acknowledge dismisses it.
func TestContactDateReminders(t *testing.T) {
	token := registerAndLogin(t, "cdate-alarm@example.test", "BirthdayPass!123", "Dates")
	_, abUUID := createAddressBook(t, token, "Dates")
	day := soonDay(2)
	date := dateInYear(2010, day)
	contactID := createContactJSON(t, token, abUUID, map[string]any{
		"formatted_name": "Ann Example",
		"dates": []map[string]any{
			{"label": "Wedding anniversary", "date": date},
			{"label": "Silent day", "date": date, "reminder": "none"},
		},
	})

	find := func() []upcomingAlarm {
		var out []upcomingAlarm
		for _, a := range upcomingUntil(t, token).Alarms {
			if a.ObjectType == "contact_date" {
				out = append(out, a)
			}
		}
		return out
	}
	alarms := find()
	require.Len(t, alarms, 1, "the default reminder, not the date set to none")
	a := alarms[0]
	assert.Equal(t, contactID, a.ObjectID)
	assert.Equal(t, day.Format("2006-01-02")+"T09:00:00Z", a.TriggerAt, "same day 09:00 in the user's zone (UTC)")
	require.NotNil(t, a.StartDate)
	assert.Equal(t, day.Format("2006-01-02"), *a.StartDate)
	assert.Contains(t, a.Summary, "Wedding anniversary")
	assert.True(t, a.AllDay)

	setPreference(t, token, "contact_date_reminder", "day_before_0900")
	alarms = find()
	require.Len(t, alarms, 1)
	assert.Equal(t, day.AddDate(0, 0, -1).Format("2006-01-02")+"T09:00:00Z", alarms[0].TriggerAt)

	assert.Equal(t, http.StatusNoContent, acknowledge(t, token, alarms[0].Key))
	assert.Empty(t, find(), "acknowledged")
}

// TestContactFormDates (#274): what the web contact form sends for a contact a
// phone wrote. Unchanged dates go back as read, a relabelled one with the kind
// of its new label; the lines nobody edited, one that is no date included, stay
// as the phone wrote them.
func TestContactFormDates(t *testing.T) {
	const email, pw = "form-dates@example.test", "BirthdayPass!123"
	token := registerAndLogin(t, email, pw, "Form Dates")
	davUser, davPass := createAppPassword(t, token, "form-dates")
	_, abUUID := createAddressBook(t, token, "Form")
	var ab struct {
		Path string `json:"Path"`
	}
	require.Equal(t, http.StatusOK, doJSONRaw(t, http.MethodGet, "/addressbooks/"+abUUID, token, nil, &ab))

	const kept = "BDAY;X-CALCARD-REMINDER=none:19800501"
	cardURL := davURL(davUser, "addressbooks", ab.Path, "form-dates.vcf")
	status, _, body := davCall(t, http.MethodPut, cardURL, email, davPass,
		"BEGIN:VCARD\r\nVERSION:3.0\r\nUID:form-dates\r\nFN:Form Dates\r\n"+kept+"\r\n"+
			"item1.X-ABDATE:2010-06-01\r\nitem1.X-ABLabel:_$!<Anniversary>!$_\r\n"+
			"item2.X-ABDATE;X-CALCARD-REMINDER=same_day_0600:2015-08-01\r\nitem2.X-ABLabel:Trip\r\n"+
			"item3.X-ABDATE:someday\r\nitem3.X-ABLabel:Party\r\nEND:VCARD\r\n",
		map[string]string{"Content-Type": "text/vcard"})
	require.Equalf(t, http.StatusCreated, status, "%s", body)

	type formDate struct {
		Label    string  `json:"label"`
		Date     string  `json:"date"`
		Kind     string  `json:"kind"`
		Yearly   bool    `json:"yearly"`
		Reminder *string `json:"reminder"`
	}
	var list struct {
		Contacts []struct {
			ID    string     `json:"id"`
			Dates []formDate `json:"dates"`
		} `json:"Contacts"`
	}
	require.Equal(t, http.StatusOK, doJSONRaw(t, http.MethodGet, "/addressbooks/"+abUUID+"/contacts", token, nil, &list))
	require.Len(t, list.Contacts, 1)
	read := list.Contacts[0].Dates
	require.Len(t, read, 3, "the unreadable line is not listed")

	// The anniversary becomes a wedding and the trip an anniversary; one is added.
	dayBefore := "day_before_0900"
	want := []formDate{read[0], read[1], read[2], {Label: "Met", Date: "--02-29", Kind: "other", Yearly: true, Reminder: &dayBefore}}
	want[1].Label, want[1].Kind = "Wedding", "other"
	want[2].Label, want[2].Kind = "Anniversary", "anniversary"
	url := "/addressbooks/" + abUUID + "/contacts/" + list.Contacts[0].ID
	status, body = restCall(t, http.MethodPatch, url, token, map[string]any{"dates": want})
	require.Equalf(t, http.StatusOK, status, "%s", body)

	var got struct {
		Dates []formDate `json:"dates"`
	}
	require.Equal(t, http.StatusOK, doJSONRaw(t, http.MethodGet, url, token, nil, &got))
	assert.ElementsMatch(t, want, got.Dates)

	// Removing all but the birthday leaves the two lines the form did not touch.
	status, body = restCall(t, http.MethodPatch, url, token, map[string]any{"dates": read[:1]})
	require.Equalf(t, http.StatusOK, status, "%s", body)
	status, _, vcf := davCall(t, http.MethodGet, cardURL, email, davPass, "", nil)
	require.Equal(t, http.StatusOK, status)
	assert.Contains(t, string(vcf), kept)
	assert.Contains(t, string(vcf), "X-ABDATE:someday")
	assert.Equal(t, 1, strings.Count(string(vcf), "X-ABDATE"), "%s", vcf)
}

// TestBirthdaysLeaveWithDeletedAccount (#254): deleting an account takes its
// shared contacts out of the readers' birthday calendars at once, not at the
// next daily rebuild.
func TestBirthdaysLeaveWithDeletedAccount(t *testing.T) {
	const pw = "BirthdayPass!123"
	owner := registerAndLogin(t, "bday-gone-owner@example.test", pw, "Gone Owner")
	readerEmail := "bday-gone-reader@example.test"
	reader := registerAndLogin(t, readerEmail, pw, "Gone Reader")

	_, abUUID := createAddressBook(t, owner, "Leaving")
	createContactJSON(t, owner, abUUID, map[string]any{
		"formatted_name": "Leaving Larry", "birthday": dateInYear(1980, soonDay(2)),
	})
	shareAddressBook(t, owner, abUUID, readerEmail, "read")
	readerCal := birthdayCalendarOf(t, reader)
	require.True(t, containsPrefix(birthdaySummaries(t, reader, readerCal.UUID), "Leaving Larry"))

	status, body := restCall(t, http.MethodDelete, "/users/me", owner, map[string]string{
		"password": pw, "confirmation": "DELETE",
	})
	require.Equalf(t, http.StatusNoContent, status, "%s", body)
	assert.False(t, containsPrefix(birthdaySummaries(t, reader, readerCal.UUID), "Leaving Larry"),
		"the deleted account's birthdays are gone from the reader's calendar")
}

// TestContactDateTwinReminders (#254): two dates of one contact with the same
// label and date are two reminders, each acknowledged on its own.
func TestContactDateTwinReminders(t *testing.T) {
	token := registerAndLogin(t, "cdate-twin@example.test", "BirthdayPass!123", "Twins")
	_, abUUID := createAddressBook(t, token, "Twins")
	day := soonDay(2)
	date := dateInYear(2010, day)
	createContactJSON(t, token, abUUID, map[string]any{
		"formatted_name": "Twin Dates",
		"dates": []map[string]any{
			{"label": "Party", "date": date},
			{"label": "Party", "date": date},
		},
	})
	find := func() []upcomingAlarm {
		var out []upcomingAlarm
		for _, a := range upcomingUntil(t, token).Alarms {
			if a.ObjectType == "contact_date" {
				out = append(out, a)
			}
		}
		return out
	}
	alarms := find()
	require.Len(t, alarms, 2, "both twin dates keep their reminder")
	assert.NotEqual(t, alarms[0].Key, alarms[1].Key)
	assert.Equal(t, http.StatusNoContent, acknowledge(t, token, alarms[0].Key))
	left := find()
	require.Len(t, left, 1)
	assert.Equal(t, alarms[1].Key, left[0].Key)
}

// TestMCPSearchContactsInOneBook (#254): search_contacts with address_book_id
// searches that book only; a book the caller cannot read is an error.
func TestMCPSearchContactsInOneBook(t *testing.T) {
	const pw = "BirthdayPass!123"
	token := registerAndLogin(t, "mcp-search-book@example.test", pw, "Searcher")
	other := registerAndLogin(t, "mcp-search-other@example.test", pw, "Other")
	_, work := createAddressBook(t, token, "Work")
	_, home := createAddressBook(t, token, "Home")
	_, foreign := createAddressBook(t, other, "Foreign")
	createContactJSON(t, token, work, map[string]any{"formatted_name": "Quentin Worker"})
	createContactJSON(t, token, home, map[string]any{"formatted_name": "Quentin Homebody"})

	mcp := mcpToken(t, token, "search-book")
	names := func(args map[string]any) []string {
		out, isErr := mcpTool(t, mcp, "search_contacts", args)
		require.False(t, isErr, "%v", out)
		var got []string
		for _, m := range out["matches"].([]any) {
			got = append(got, m.(map[string]any)["contact"].(map[string]any)["name"].(string))
		}
		sort.Strings(got)
		return got
	}
	assert.Equal(t, []string{"Quentin Homebody", "Quentin Worker"}, names(map[string]any{"query": "quentin"}))
	assert.Equal(t, []string{"Quentin Worker"}, names(map[string]any{"query": "quentin", "address_book_id": work}))

	out, isErr := mcpTool(t, mcp, "search_contacts", map[string]any{"query": "quentin", "address_book_id": foreign})
	assert.True(t, isErr)
	assert.Equal(t, "No address book with id "+foreign+" is readable by you.", out["message"])
}

// TestMCPContactDates (#254): the MCP contact tools read and write the
// contact's dates with the REST semantics, against the same rows REST
// serves, and list_upcoming_birthdays lists the other dates on request.
func TestMCPContactDates(t *testing.T) {
	const pw = "BirthdayPass!123"
	token := registerAndLogin(t, "mcp-dates-owner@example.test", pw, "Dates Owner")
	readerEmail := "mcp-dates-reader@example.test"
	reader := registerAndLogin(t, readerEmail, pw, "Dates Reader")
	_, abUUID := createAddressBook(t, token, "MCP Dates")
	shareAddressBook(t, token, abUUID, readerEmail, "read")
	mcp := mcpToken(t, token, "dates-owner")
	readerMCP := mcpToken(t, reader, "dates-reader")

	soon := soonDay(3)
	ann := dateInYear(2010, soon)
	// A birthday far outside the ten days asked for below.
	far := time.Now().UTC().AddDate(0, 0, 180)
	bday := fmt.Sprintf("--%02d-%02d", far.Month(), far.Day())

	created, isErr := mcpTool(t, mcp, "create_contact", map[string]any{
		"address_book_id": abUUID, "first_name": "Dora", "last_name": "Dates",
		"dates": []map[string]any{
			{"label": "Birthday", "date": bday},
			{"label": "Wedding anniversary", "date": ann, "reminder": "day_before_0900"},
		},
	})
	require.False(t, isErr, "%v", created)
	id := created["contact"].(map[string]any)["id"].(string)

	// REST reads back exactly what MCP wrote, and MCP shows the REST shape.
	type restDate struct {
		Label    string  `json:"label"`
		Date     string  `json:"date"`
		Yearly   bool    `json:"yearly"`
		Reminder *string `json:"reminder"`
	}
	var rest struct {
		Birthday string     `json:"birthday"`
		Dates    []restDate `json:"dates"`
	}
	require.Equal(t, http.StatusOK, doJSONRaw(t, http.MethodGet, "/addressbooks/"+abUUID+"/contacts/"+id, token, nil, &rest))
	require.Len(t, rest.Dates, 2)
	assert.Equal(t, "Birthday", rest.Dates[0].Label)
	assert.Equal(t, bday, rest.Dates[0].Date)
	assert.Equal(t, "Wedding anniversary", rest.Dates[1].Label)
	assert.Equal(t, ann, rest.Dates[1].Date)
	require.NotNil(t, rest.Dates[1].Reminder)
	assert.Equal(t, "day_before_0900", *rest.Dates[1].Reminder)

	listed, isErr := mcpTool(t, readerMCP, "get_contacts", map[string]any{"address_book_id": abUUID})
	require.False(t, isErr, "%v", listed)
	mcpDates := listed["contacts"].([]any)[0].(map[string]any)["dates"].([]any)
	require.Len(t, mcpDates, 2)
	assert.Equal(t, map[string]any{"label": "Wedding anniversary", "date": ann, "kind": "other", "yearly": true, "reminder": "day_before_0900"}, mcpDates[1])

	// The reader sees the other dates on request; birthdays only by default.
	out, isErr := mcpTool(t, readerMCP, "list_upcoming_birthdays", map[string]any{"days": 10, "include_other_dates": true})
	require.False(t, isErr, "%v", out)
	require.EqualValues(t, 1, out["count"])
	d := out["dates"].([]any)[0].(map[string]any)
	assert.Equal(t, "Wedding anniversary", d["label"])
	assert.Equal(t, "other", d["kind"])
	assert.EqualValues(t, soon.Year()-2010, d["years"])
	today, err := time.Parse("2006-01-02", out["today"].(string))
	require.NoError(t, err)
	assert.EqualValues(t, soon.Truncate(24*time.Hour).Sub(today).Hours()/24, d["days_until"])
	out, isErr = mcpTool(t, readerMCP, "list_upcoming_birthdays", map[string]any{"days": 10})
	require.False(t, isErr, "%v", out)
	assert.EqualValues(t, 0, out["count"])
	assert.Nil(t, out["dates"])

	// The reader cannot change them; the owner replaces the set, and an
	// invalid list is refused with the REST text.
	out, isErr = mcpTool(t, readerMCP, "update_contact", map[string]any{"contact_id": id, "dates": []any{}})
	assert.True(t, isErr)
	assert.Equal(t, "You have read-only access to the address book holding that contact.", out["message"])
	out, isErr = mcpTool(t, mcp, "update_contact", map[string]any{"contact_id": id,
		"dates": []map[string]any{{"label": "X", "date": "2023-02-29"}}})
	assert.True(t, isErr)
	assert.Equal(t, "dates[0]: date must be YYYY-MM-DD or --MM-DD", out["message"])
	out, isErr = mcpTool(t, mcp, "update_contact", map[string]any{"contact_id": id, "notes": "untouched dates"})
	require.False(t, isErr, "%v", out)
	assert.Len(t, out["contact"].(map[string]any)["dates"], 2)
	out, isErr = mcpTool(t, mcp, "update_contact", map[string]any{"contact_id": id,
		"dates": []map[string]any{{"label": "Anniversary", "date": "2001-01-01", "yearly": false}}})
	require.False(t, isErr, "%v", out)
	rest.Birthday, rest.Dates = "", nil
	require.Equal(t, http.StatusOK, doJSONRaw(t, http.MethodGet, "/addressbooks/"+abUUID+"/contacts/"+id, token, nil, &rest))
	assert.Empty(t, rest.Birthday, "the list without a Birthday removes it")
	require.Len(t, rest.Dates, 1)
	assert.Equal(t, restDate{Label: "Anniversary", Date: "2001-01-01", Yearly: false}, rest.Dates[0])
}

// TestBirthdayCalendarForADAVOnlyClient: an account that never asks the REST
// API for its calendars finds the birthday calendar in its first CalDAV listing
// (#254).
func TestBirthdayCalendarForADAVOnlyClient(t *testing.T) {
	email := "bday-dav-first@example.test"
	token, username := registerAndLoginFull(t, email, "BirthdayPass!123", "DAV first")
	_, davPass := createAppPassword(t, token, "dav-first")

	status, _, body := davCall(t, "PROPFIND", "/dav/"+username+"/calendars/", email, davPass,
		`<?xml version="1.0" encoding="utf-8"?><D:propfind xmlns:D="DAV:"><D:prop><D:displayname/></D:prop></D:propfind>`,
		depthHeader("1"))
	require.Equalf(t, http.StatusMultiStatus, status, "PROPFIND: %s", body)
	listed := string(body)
	assert.Contains(t, listed, ">Birthdays<")

	// REST lists the same calendar, not a second one.
	assert.Contains(t, listed, birthdayCalendarOf(t, token).Path)
}
