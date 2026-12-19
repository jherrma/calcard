package calendar

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teambition/rrule-go"
)

func TestWalkUpcoming(t *testing.T) {
	obj := &CalendarObject{ICalData: `BEGIN:VCALENDAR
VERSION:2.0
BEGIN:VEVENT
UID:series
DTSTART;TZID=Europe/Berlin:20260101T100000
DTEND;TZID=Europe/Berlin:20260101T110000
RRULE:FREQ=DAILY
EXDATE;TZID=Europe/Berlin:20260102T100000
END:VEVENT
BEGIN:VEVENT
UID:series
RECURRENCE-ID;TZID=Europe/Berlin:20260130T100000
DTSTART:20260101T080000Z
SUMMARY:Moved
END:VEVENT
END:VCALENDAR`}
	var got []EventInstance
	from := time.Date(2026, 1, 1, 8, 30, 0, 0, time.UTC)
	incomplete, err := WalkUpcoming(obj, from, 2, func(e EventInstance) bool { got = append(got, e); return true })
	require.NoError(t, err)
	assert.False(t, incomplete)
	require.Len(t, got, 3)
	assert.Equal(t, "20260130T090000Z", got[0].RecurrenceID)
	assert.Equal(t, "Moved", got[0].Summary)
	assert.Equal(t, time.Hour, got[0].End.Sub(got[0].Start))
	assert.Equal(t, "20260101T090000Z", got[1].RecurrenceID)
	assert.Equal(t, "20260103T090000Z", got[2].RecurrenceID)
}

// walkRIDs runs WalkUpcoming and returns the recurrence ids it visited.
func walkRIDs(t *testing.T, data string, from time.Time, count int) ([]string, bool) {
	t.Helper()
	var rids []string
	incomplete, err := WalkUpcoming(&CalendarObject{ICalData: data}, from, count, func(e EventInstance) bool {
		rids = append(rids, e.RecurrenceID)
		return true
	})
	require.NoError(t, err)
	return rids, incomplete
}

// bruteUpcoming expands rule from its real DTSTART without any cap and returns
// the first count beats that end after from: what WalkUpcoming must find.
func bruteUpcoming(t *testing.T, rule string, dtstart time.Time, dur time.Duration, from time.Time, count int) []string {
	t.Helper()
	r, err := rrule.StrToRRule(rule)
	require.NoError(t, err)
	r.DTStart(dtstart)
	next := r.Iterator()
	var out []string
	for len(out) < count {
		dt, ok := next()
		if !ok {
			break
		}
		if dt.Add(dur).After(from) {
			out = append(out, dt.UTC().Format(RecurrenceIDLayout))
		}
	}
	return out
}

// TestWalkUpcomingLongRunningSeries covers series whose DTSTART lies so far
// before `from` that counting from it exceeds maxRecurrenceIterations: the
// walk must still find the beats near `from`, exactly the ones a full
// expansion from DTSTART finds, across DST changes and with BY* parts.
func TestWalkUpcomingLongRunningSeries(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	require.NoError(t, err)
	newYork, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)

	froms := []time.Time{
		time.Date(2026, 3, 29, 0, 10, 0, 0, time.UTC),  // Berlin spring-forward at 01:00Z
		time.Date(2026, 3, 29, 1, 20, 0, 0, time.UTC),  // just after it
		time.Date(2026, 3, 8, 6, 59, 30, 0, time.UTC),  // New York spring-forward at 07:00Z
		time.Date(2026, 10, 25, 0, 40, 0, 0, time.UTC), // Berlin fall-back at 01:00Z
		time.Date(2026, 10, 25, 1, 10, 0, 0, time.UTC),
		time.Date(2026, 11, 1, 5, 45, 0, 0, time.UTC), // New York fall-back at 06:00Z
		time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC),
	}
	cases := []struct {
		name    string
		tzid    string
		loc     *time.Location
		dtstart string // local wall time, iCalendar basic form
		dur     time.Duration
		rule    string
	}{
		{"hourly since 2000", "Europe/Berlin", berlin, "20000101T003000", 45 * time.Minute, "FREQ=HOURLY"},
		{"every 5 hours from a gap time", "Europe/Berlin", berlin, "20010203T023000", time.Hour, "FREQ=HOURLY;INTERVAL=5"},
		{"hourly on weekdays", "America/New_York", newYork, "19990104T020000", 10 * time.Minute, "FREQ=HOURLY;BYDAY=MO,TU,WE,TH,FR"},
		{"every 7 minutes", "UTC", time.UTC, "20250101T000013", time.Minute, "FREQ=MINUTELY;INTERVAL=7"},
		{"six times a day since 1900", "Europe/Berlin", berlin, "19000101T080000", 15 * time.Minute, "FREQ=DAILY;BYHOUR=2,8,12,18;BYMINUTE=0,30"},
		{"every third week, dense", "America/New_York", newYork, "19800101T000000", 5 * time.Minute,
			"FREQ=WEEKLY;INTERVAL=3;WKST=SU;BYDAY=TU,TH;BYHOUR=1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23;BYMINUTE=0,15,30,45"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start, err := time.ParseInLocation("20060102T150405", tc.dtstart, tc.loc)
			require.NoError(t, err)
			end := start.Add(tc.dur)
			tz := ";TZID=" + tc.tzid
			if tc.tzid == "UTC" {
				tz = ""
			}
			stamp := func(v time.Time) string {
				if tc.tzid == "UTC" {
					return v.UTC().Format(RecurrenceIDLayout)
				}
				return v.In(tc.loc).Format("20060102T150405")
			}
			data := wrap(fmt.Sprintf("BEGIN:VEVENT\r\nUID:long\r\nDTSTART%s:%s\r\nDTEND%s:%s\r\nRRULE:%s\r\nEND:VEVENT",
				tz, stamp(start), tz, stamp(end), tc.rule))
			for _, from := range froms {
				want := bruteUpcoming(t, tc.rule, start, tc.dur, from, 6)
				require.Len(t, want, 6)
				got, incomplete := walkRIDs(t, data, from, 6)
				assert.False(t, incomplete, "from %s", from)
				assert.Equal(t, want, got, "from %s", from)
			}
		})
	}

	t.Run("the shifted start would fall into a DST gap", func(t *testing.T) {
		// The lattice is xx:30 Berlin time. From 04:50 CEST on the spring-
		// forward day the first candidate start is 02:30 local, which does not
		// exist: time.Date would move it to 03:30 CEST, off the lattice, so the
		// helper steps back past the gap (to 22:30 CET the evening before).
		start := time.Date(2000, 1, 1, 2, 30, 0, 0, berlin)
		r, err := rrule.StrToRRule("FREQ=HOURLY")
		require.NoError(t, err)
		r.DTStart(start)
		lower := time.Date(2026, 3, 29, 2, 50, 0, 0, time.UTC)
		ff := fastForwardDTStart(r, start, lower)
		assert.True(t, ff.Equal(time.Date(2026, 3, 28, 21, 30, 0, 0, time.UTC)), "ff = %s", ff)
		data := wrap("BEGIN:VEVENT\r\nUID:gap\r\nDTSTART;TZID=Europe/Berlin:20000101T023000\r\nDTEND;TZID=Europe/Berlin:20000101T024000\r\nRRULE:FREQ=HOURLY\r\nEND:VEVENT")
		from := lower.Add(10 * time.Minute)
		got, incomplete := walkRIDs(t, data, from, 4)
		assert.False(t, incomplete)
		assert.Equal(t, bruteUpcoming(t, "FREQ=HOURLY", start, 10*time.Minute, from, 4), got)
	})

	t.Run("secondly since 1970", func(t *testing.T) {
		data := wrap("BEGIN:VEVENT\r\nUID:s\r\nDTSTART:19700101T000000Z\r\nDTEND:19700101T000001Z\r\nRRULE:FREQ=SECONDLY\r\nEND:VEVENT")
		from := time.Date(2026, 1, 1, 0, 0, 0, 500_000_000, time.UTC)
		got, incomplete := walkRIDs(t, data, from, 3)
		assert.False(t, incomplete)
		assert.Equal(t, []string{"20260101T000000Z", "20260101T000001Z", "20260101T000002Z"}, got)
	})
}

func TestWalkUpcomingIterationCap(t *testing.T) {
	// A COUNT rule is counted from its real DTSTART (fastForwardDTStart leaves
	// it alone), so a dense one that started long ago still hits the cap.
	t.Run("a COUNT series past the cap is reported", func(t *testing.T) {
		data := wrap("BEGIN:VEVENT\r\nUID:dense\r\nDTSTART:20260101T000000Z\r\nDTEND:20260101T000001Z\r\nRRULE:FREQ=SECONDLY;COUNT=1000000\r\nEND:VEVENT")
		got, incomplete := walkRIDs(t, data, time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC), 8)
		assert.Empty(t, got)
		assert.True(t, incomplete)
	})

	// Beat i (0-based) is iteration i+1 and ends at T0+i+1s. From T0+99998s
	// the first wanted beat is 99998, so the second one is the 100,000th
	// iteration: the last the budget allows.
	data := wrap("BEGIN:VEVENT\r\nUID:edge\r\nDTSTART:20260101T000000Z\r\nDTEND:20260101T000001Z\r\nRRULE:FREQ=SECONDLY;COUNT=200000\r\nEND:VEVENT")
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(99998 * time.Second)
	t.Run("the count-th beat on the last iteration is complete", func(t *testing.T) {
		got, incomplete := walkRIDs(t, data, from, 2)
		assert.Len(t, got, 2)
		assert.False(t, incomplete)
	})
	t.Run("one beat more is past the cap", func(t *testing.T) {
		got, incomplete := walkRIDs(t, data, from, 3)
		assert.Len(t, got, 2)
		assert.True(t, incomplete)
	})
}

func TestWalkUpcomingStopsASeriesOnRequest(t *testing.T) {
	data := wrap("BEGIN:VEVENT\r\nUID:a\r\nDTSTART:20260101T090000Z\r\nDTEND:20260101T100000Z\r\nRRULE:FREQ=DAILY\r\nEND:VEVENT\r\n" +
		"BEGIN:VEVENT\r\nUID:a\r\nRECURRENCE-ID:20260105T090000Z\r\nDTSTART:20260301T090000Z\r\nDTEND:20260301T100000Z\r\nEND:VEVENT\r\n" +
		"BEGIN:VEVENT\r\nUID:a\r\nRECURRENCE-ID:20260106T090000Z\r\nDTSTART:20260302T090000Z\r\nDTEND:20260302T100000Z\r\nEND:VEVENT")
	var seen []string
	incomplete, err := WalkUpcoming(&CalendarObject{ICalData: data}, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), 50,
		func(e EventInstance) bool {
			seen = append(seen, e.RecurrenceID)
			// Refuse everything after 3 January: overrides keep coming (they
			// are not ordered), generated beats stop at the first refusal.
			return e.Start.Before(time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC))
		})
	require.NoError(t, err)
	assert.False(t, incomplete)
	assert.Equal(t, []string{"20260105T090000Z", "20260106T090000Z",
		"20260101T090000Z", "20260102T090000Z", "20260103T090000Z"}, seen)
}

func TestFastForwardDTStartLeavesUnsafeRulesAlone(t *testing.T) {
	dtstart := time.Date(2000, 1, 31, 9, 0, 0, 0, time.UTC)
	lower := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, rule := range []string{"FREQ=MONTHLY", "FREQ=YEARLY", "FREQ=HOURLY;COUNT=500000"} {
		r, err := rrule.StrToRRule(rule)
		require.NoError(t, err)
		r.DTStart(dtstart)
		assert.True(t, fastForwardDTStart(r, dtstart, lower).Equal(dtstart), rule)
	}
	r, err := rrule.StrToRRule("FREQ=HOURLY")
	require.NoError(t, err)
	r.DTStart(dtstart)
	assert.True(t, fastForwardDTStart(r, dtstart, dtstart.Add(-time.Hour)).Equal(dtstart), "lower before DTSTART")
	ff := fastForwardDTStart(r, dtstart, lower)
	assert.False(t, ff.After(lower))
	assert.True(t, lower.Sub(ff) <= 2*time.Hour, "lands right before lower: %s", ff)
	assert.Equal(t, 0, ff.Minute())
}
