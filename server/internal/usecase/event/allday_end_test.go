package event

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jherrma/caldav-server/internal/domain/calendar"
)

var dtLine = regexp.MustCompile(`(?m)^(?:DTSTART|DTEND|RECURRENCE-ID)[^\r\n]*`)

// dates lists the DTSTART, DTEND and RECURRENCE-ID lines of the last VEVENT.
func dates(ics string) []string {
	return dtLine.FindAllString(ics[strings.LastIndex(ics, "BEGIN:VEVENT"):], -1)
}

func ptr[T any](v T) *T { return &v }

// DTEND is exclusive, so an all-day event that ends on its start date had no
// length and no range query found it (#315). The dates decide, not the instants.
func TestCreateEvent_AllDayEnd(t *testing.T) {
	for name, c := range map[string]struct {
		start, end, timezone string
		want                 string // DTEND, "" for a refusal; DTSTART is always 2027-04-01
	}{
		"same date":               {"2027-04-01T00:00:00Z", "2027-04-01T00:00:00Z", "", "20270402"},
		"same date, later time":   {"2027-04-01T10:00:00+02:00", "2027-04-01T11:00:00+02:00", "Europe/Berlin", "20270402"},
		"same date, earlier time": {"2027-04-01T10:00:00Z", "2027-04-01T00:00:00Z", "", "20270402"},
		// The dates are kept as written, whatever the timezone (#317).
		"UTC midnights, a zone west of UTC": {"2027-04-01T00:00:00Z", "2027-04-03T00:00:00Z", "America/New_York", "20270403"},
		"late evenings, a zone east of UTC": {"2027-04-01T22:00:00Z", "2027-04-03T22:00:00Z", "Europe/Berlin", "20270403"},
		"the next day stays":                {"2027-04-01T00:00:00Z", "2027-04-02T00:00:00Z", "", "20270402"},
		"several days stay":                 {"2027-04-01T00:00:00+02:00", "2027-04-04T00:00:00+02:00", "Europe/Berlin", "20270404"},
		"an earlier date":                   {"2027-04-01T00:00:00Z", "2027-03-31T23:00:00Z", "", ""},
		"an earlier date, a later instant":  {"2027-04-01T00:00:00+10:00", "2027-03-31T20:00:00-10:00", "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			start, err := time.Parse(time.RFC3339, c.start)
			require.NoError(t, err)
			end, err := time.Parse(time.RFC3339, c.end)
			require.NoError(t, err)
			obj, err := NewCreateEventUseCase(&stubCalendarRepo{}).Execute(context.Background(), CreateEventInput{
				CalendarID: 1, Summary: "Day", Start: start, End: end, IsAllDay: true, Timezone: c.timezone})
			if c.want == "" {
				require.ErrorIs(t, err, ErrInvalidInput)
				return
			}
			require.NoError(t, err)
			assert.ElementsMatch(t, []string{"DTSTART;VALUE=DATE:20270401", "DTEND;VALUE=DATE:" + c.want}, dates(obj.ICalData))
		})
	}
}

func TestUpdateEvent_AllDayEnd(t *testing.T) {
	const (
		oneDay  = "DTSTART;VALUE=DATE:20270401\r\nDTEND;VALUE=DATE:20270402\r\n"
		threes  = "DTSTART;VALUE=DATE:20270401\r\nDTEND;VALUE=DATE:20270404\r\n"
		noDay   = "DTSTART;VALUE=DATE:20270401\r\nDTEND;VALUE=DATE:20270401\r\n"
		timed   = "DTSTART:20270401T100000Z\r\nDTEND:20270401T110000Z\r\n"
		weekly  = "RRULE:FREQ=WEEKLY\r\n"
		noDTEND = "END:VEVENT\r\nBEGIN:VEVENT\r\nUID:u\r\nDTSTAMP:20270101T000000Z\r\n" +
			"RECURRENCE-ID;VALUE=DATE:20270408\r\nDTSTART;VALUE=DATE:20270409\r\n"
	)
	for name, c := range map[string]struct {
		stored string
		in     UpdateEventInput
		want   []string // of the last VEVENT; nil for a refusal
	}{
		"end moved to the start date": {threes, UpdateEventInput{End: ptr("2027-04-01T00:00:00Z")},
			[]string{"DTSTART;VALUE=DATE:20270401", "DTEND;VALUE=DATE:20270402"}},
		"start moved to the end date": {threes, UpdateEventInput{Start: ptr("2027-04-04T00:00:00Z")},
			[]string{"DTSTART;VALUE=DATE:20270404", "DTEND;VALUE=DATE:20270405"}},
		"end before the start": {threes, UpdateEventInput{End: ptr("2027-03-31T00:00:00Z")}, nil},
		"timed made all-day": {timed, UpdateEventInput{IsAllDay: ptr(true)},
			[]string{"DTSTART;VALUE=DATE:20270401", "DTEND;VALUE=DATE:20270402"}},
		"a stored event of no length, renamed": {noDay, UpdateEventInput{Summary: ptr("New")},
			[]string{"DTSTART;VALUE=DATE:20270401", "DTEND;VALUE=DATE:20270402"}},
		"several days, renamed in a zone west of UTC": {threes,
			UpdateEventInput{Summary: ptr("New"), Timezone: ptr("America/New_York")},
			[]string{"DTSTART;VALUE=DATE:20270401", "DTEND;VALUE=DATE:20270404"}},
		"one end moved in a zone west of UTC": {threes,
			UpdateEventInput{End: ptr("2027-04-06T00:00:00-04:00"), Timezone: ptr("America/New_York")},
			[]string{"DTSTART;VALUE=DATE:20270401", "DTEND;VALUE=DATE:20270406"}},
		// Sent dates are kept as written, whatever the timezone (#317).
		"moved with UTC midnights in a zone west of UTC": {threes, UpdateEventInput{
			Start: ptr("2027-04-12T00:00:00Z"), End: ptr("2027-04-14T00:00:00Z"), Timezone: ptr("America/New_York")},
			[]string{"DTSTART;VALUE=DATE:20270412", "DTEND;VALUE=DATE:20270414"}},
		"timed made all-day with UTC midnights in a zone west of UTC": {timed, UpdateEventInput{IsAllDay: ptr(true),
			Start: ptr("2027-04-12T00:00:00Z"), End: ptr("2027-04-14T00:00:00Z"), Timezone: ptr("America/New_York")},
			[]string{"DTSTART;VALUE=DATE:20270412", "DTEND;VALUE=DATE:20270414"}},
		"one occurrence moved in a zone east of the sent offset": {oneDay + weekly, UpdateEventInput{Scope: "this",
			RecurrenceID: "20270408T000000Z", Start: ptr("2027-04-10T00:00:00-10:00"), End: ptr("2027-04-12T00:00:00-10:00"),
			Timezone: ptr("Pacific/Kiritimati")},
			[]string{"DTSTART;VALUE=DATE:20270410", "DTEND;VALUE=DATE:20270412", "RECURRENCE-ID;VALUE=DATE:20270408"}},
		"this and future moved in a zone west of UTC": {oneDay + weekly, UpdateEventInput{Scope: "this_and_future",
			RecurrenceID: "20270408T000000Z", Start: ptr("2027-04-10T00:00:00Z"), End: ptr("2027-04-12T00:00:00Z"),
			Timezone: ptr("America/New_York")},
			[]string{"DTSTART;VALUE=DATE:20270410", "DTEND;VALUE=DATE:20270412"}},
		"one occurrence, same-day end": {oneDay + weekly, UpdateEventInput{Scope: "this", RecurrenceID: "20270408T000000Z",
			Start: ptr("2027-04-10T00:00:00Z"), End: ptr("2027-04-10T00:00:00Z")},
			[]string{"DTSTART;VALUE=DATE:20270410", "DTEND;VALUE=DATE:20270411", "RECURRENCE-ID;VALUE=DATE:20270408"}},
		"a stored override without DTEND, renamed": {oneDay + weekly + noDTEND, UpdateEventInput{Scope: "this",
			RecurrenceID: "20270408T000000Z", Summary: ptr("New")},
			[]string{"DTSTART;VALUE=DATE:20270409", "DTEND;VALUE=DATE:20270410", "RECURRENCE-ID;VALUE=DATE:20270408"}},
		"this and future of a series of no length": {noDay + weekly, UpdateEventInput{Scope: "this_and_future",
			RecurrenceID: "20270408T000000Z", Summary: ptr("New")},
			[]string{"DTSTART;VALUE=DATE:20270408", "DTEND;VALUE=DATE:20270409"}},
	} {
		t.Run(name, func(t *testing.T) {
			obj := &calendar.CalendarObject{UUID: "o", UID: "u", ICalData: "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//test//EN\r\n" +
				"BEGIN:VEVENT\r\nUID:u\r\nDTSTAMP:20270101T000000Z\r\nSUMMARY:Old\r\n" + c.stored + "END:VEVENT\r\nEND:VCALENDAR\r\n"}
			require.NoError(t, obj.PopulateDenormFieldsFromICal())
			if c.in.Scope == "" {
				c.in.Scope = "all"
			}
			got, err := NewUpdateEventUseCase(&stubCalendarRepo{obj: obj}).Execute(context.Background(), c.in)
			if c.want == nil {
				require.ErrorIs(t, err, ErrInvalidInput)
				return
			}
			require.NoError(t, err)
			assert.ElementsMatch(t, c.want, dates(got.ICalData))
		})
	}
}
