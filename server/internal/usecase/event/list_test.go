package event

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jherrma/caldav-server/internal/domain/calendar"
)

// listRepo serves ListEvents from memory, unfiltered, and counts the calls.
type listRepo struct {
	calendar.CalendarRepository
	objects []*calendar.CalendarObject
	calls   int
}

func (r *listRepo) ListEvents(context.Context, uint, time.Time, time.Time) ([]*calendar.CalendarObject, error) {
	r.calls++
	return r.objects, nil
}

// listObject is a stored event starting at start (UTC, basic form) and lasting
// an hour; extra holds further property lines, more further components.
func listObject(t *testing.T, uid, start, extra, more string) *calendar.CalendarObject {
	t.Helper()
	o := &calendar.CalendarObject{UUID: uid, CalendarID: 1, ICalData: "BEGIN:VCALENDAR\r\nVERSION:2.0\r\n" +
		"BEGIN:VEVENT\r\nUID:" + uid + "\r\nSUMMARY:" + uid + "\r\nDTSTART:" + start + "\r\nDURATION:PT1H\r\n" + extra + "END:VEVENT\r\n" +
		more + "END:VCALENDAR\r\n"}
	require.NoError(t, o.PopulateDenormFieldsFromICal())
	return o
}

func instanceKeys(instances []calendar.EventInstance) []string {
	out := make([]string, 0, len(instances))
	for _, i := range instances {
		out = append(out, i.Summary+"@"+i.Start.UTC().Format("2006-01-02T15"))
	}
	return out
}

// TestExecuteFirstOpenWindows (#293): an unset bound is unbounded, the result
// is ordered by start across objects, and an endless series is cut at limit.
func TestExecuteFirstOpenWindows(t *testing.T) {
	repo := &listRepo{objects: []*calendar.CalendarObject{
		listObject(t, "daily", "20300101T090000Z", "RRULE:FREQ=DAILY\r\n", ""),
		listObject(t, "single", "20300102T120000Z", "", ""),
	}}
	uc := NewListEventsUseCase(repo)
	day := func(d int) time.Time { return time.Date(2030, 1, d, 0, 0, 0, 0, time.UTC) }

	for _, tc := range []struct {
		name       string
		start, end time.Time
		limit      int
		want       []string
		truncated  bool
	}{
		{"no bounds", time.Time{}, time.Time{}, 3,
			[]string{"daily@2030-01-01T09", "daily@2030-01-02T09", "single@2030-01-02T12"}, true},
		{"start only", day(2), time.Time{}, 3,
			[]string{"daily@2030-01-02T09", "single@2030-01-02T12", "daily@2030-01-03T09"}, true},
		{"end only", time.Time{}, day(3), 3,
			[]string{"daily@2030-01-01T09", "daily@2030-01-02T09", "single@2030-01-02T12"}, false},
		{"both", day(2), day(4), 2,
			[]string{"daily@2030-01-02T09", "single@2030-01-02T12"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, truncated, err := uc.ExecuteFirst(context.Background(), ListEventsInput{CalendarID: 1, Start: tc.start, End: tc.end}, tc.limit)
			require.NoError(t, err)
			assert.Equal(t, tc.want, instanceKeys(got))
			assert.Equal(t, tc.truncated, truncated)
		})
	}
}

// TestExecuteFirstDenseSeriesFarFromItsStart: a series running for decades is
// read from the window's start, not cut off by the iteration cap on the way.
func TestExecuteFirstDenseSeriesFarFromItsStart(t *testing.T) {
	repo := &listRepo{objects: []*calendar.CalendarObject{
		listObject(t, "hourly", "20000101T000000Z", "RRULE:FREQ=HOURLY\r\n", ""),
	}}
	got, truncated, err := NewListEventsUseCase(repo).ExecuteFirst(context.Background(),
		ListEventsInput{CalendarID: 1, Start: time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)}, 2)
	require.NoError(t, err)
	assert.Equal(t, []string{"hourly@2030-01-01T00", "hourly@2030-01-01T01"}, instanceKeys(got))
	assert.True(t, truncated)
}

// TestExecuteFirstOverrideMovedBeforeTheSeries: once the page is full, later
// objects are skipped unparsed, except one whose override can start earlier.
func TestExecuteFirstOverrideMovedBeforeTheSeries(t *testing.T) {
	repo := &listRepo{objects: []*calendar.CalendarObject{
		listObject(t, "a", "20300102T090000Z", "", ""),
		listObject(t, "b", "20300103T090000Z", "", ""),
		listObject(t, "c", "20300104T090000Z", "", ""),
		listObject(t, "moved", "20300105T090000Z", "RRULE:FREQ=DAILY;COUNT=2\r\n",
			"BEGIN:VEVENT\r\nUID:moved\r\nSUMMARY:moved\r\nRECURRENCE-ID:20300106T090000Z\r\n"+
				"DTSTART:20300101T090000Z\r\nDTEND:20300101T100000Z\r\nEND:VEVENT\r\n"),
	}}
	for name, end := range map[string]time.Time{"open end": {}, "bounded end": time.Date(2031, 1, 1, 0, 0, 0, 0, time.UTC)} {
		got, truncated, err := NewListEventsUseCase(repo).ExecuteFirst(context.Background(), ListEventsInput{CalendarID: 1, End: end}, 2)
		require.NoError(t, err, name)
		assert.Equal(t, []string{"moved@2030-01-01T09", "a@2030-01-02T09"}, instanceKeys(got), name)
		assert.True(t, truncated, name)
	}
}

// TestExecuteWithoutEndStaysEmpty pins what REST GET /calendars/:id/events
// answers without `end`: nothing, expanded or not (#293 changed MCP only).
func TestExecuteWithoutEndStaysEmpty(t *testing.T) {
	repo := &listRepo{objects: []*calendar.CalendarObject{listObject(t, "single", "20300102T120000Z", "", "")}}
	for _, expand := range []bool{true, false} {
		got, err := NewListEventsUseCase(repo).Execute(context.Background(), ListEventsInput{CalendarID: 1, Expand: expand})
		require.NoError(t, err)
		assert.Empty(t, got)
	}
	assert.Zero(t, repo.calls)
}
