package event

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jherrma/caldav-server/internal/domain/calendar"
)

// fakeUpcomingRepo serves the upcoming queries from memory. singles must be in
// start order, as UpcomingSingles returns them; pages counts its calls.
type fakeUpcomingRepo struct {
	readable []calendar.ReadableCalendar
	series   []*calendar.CalendarObject
	singles  []*calendar.CalendarObject
	pages    int
}

func (f *fakeUpcomingRepo) ListReadableCalendarIDs(context.Context, uint) ([]calendar.ReadableCalendar, error) {
	return f.readable, nil
}

func (f *fakeUpcomingRepo) UpcomingSeries(context.Context, []uint, time.Time) ([]*calendar.CalendarObject, error) {
	return f.series, nil
}

func (f *fakeUpcomingRepo) UpcomingSingles(_ context.Context, _ []uint, _ time.Time, offset, limit int) ([]*calendar.CalendarObject, error) {
	f.pages++
	if offset >= len(f.singles) {
		return nil, nil
	}
	return f.singles[offset:min(offset+limit, len(f.singles))], nil
}

var upcomingFrom = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)

// upcomingSingle is a stored single event starting `hours` after upcomingFrom.
// A bad one keeps its indexed start but no longer decodes.
func upcomingSingle(t *testing.T, uuid string, hours int, bad bool) *calendar.CalendarObject {
	t.Helper()
	start := upcomingFrom.Add(time.Duration(hours) * time.Hour)
	o := &calendar.CalendarObject{UUID: uuid, CalendarID: 1, ICalData: fmt.Sprintf(
		"BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nUID:%s\r\nSUMMARY:%s\r\nDTSTART:%s\r\nDTEND:%s\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n",
		uuid, uuid, start.Format(calendar.RecurrenceIDLayout), start.Add(30*time.Minute).Format(calendar.RecurrenceIDLayout))}
	require.NoError(t, o.PopulateDenormFieldsFromICal())
	if bad {
		o.ICalData = "BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\n"
	}
	return o
}

func summaries(items []UpcomingEvent) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.Instance.Summary)
	}
	return out
}

func newFakeUpcomingRepo(singles ...*calendar.CalendarObject) *fakeUpcomingRepo {
	return &fakeUpcomingRepo{readable: []calendar.ReadableCalendar{{ID: 1, UUID: "cal-1", Name: "Work", Color: "#123456"}}, singles: singles}
}

func TestUpcomingExactlyLimitIsNotTruncated(t *testing.T) {
	repo := newFakeUpcomingRepo(upcomingSingle(t, "a", 1, false), upcomingSingle(t, "b", 2, false))
	got, truncated, err := NewUpcomingUseCase(repo).Execute(context.Background(), 1, upcomingFrom, 2)
	require.NoError(t, err)
	assert.Equal(t, []string{"a", "b"}, summaries(got))
	assert.False(t, truncated)
	assert.Equal(t, "Work", got[0].CalendarName)

	repo = newFakeUpcomingRepo(upcomingSingle(t, "a", 1, false), upcomingSingle(t, "b", 2, false), upcomingSingle(t, "c", 3, false))
	got, truncated, err = NewUpcomingUseCase(repo).Execute(context.Background(), 1, upcomingFrom, 2)
	require.NoError(t, err)
	assert.Equal(t, []string{"a", "b"}, summaries(got))
	assert.True(t, truncated, "one more exists")
}

// Rows that yield nothing must not use up the page: the next page of singles
// is read until the page is full.
func TestUpcomingSinglesThatYieldNothingDoNotUnderFill(t *testing.T) {
	repo := newFakeUpcomingRepo(
		upcomingSingle(t, "bad-1", 1, true), upcomingSingle(t, "bad-2", 2, true), upcomingSingle(t, "bad-3", 3, true),
		upcomingSingle(t, "a", 4, false), upcomingSingle(t, "b", 5, false), upcomingSingle(t, "c", 6, false))
	got, truncated, err := NewUpcomingUseCase(repo).Execute(context.Background(), 1, upcomingFrom, 2)
	require.NoError(t, err, "an undecodable object is skipped, not a 500")
	assert.Equal(t, []string{"a", "b"}, summaries(got))
	assert.True(t, truncated)
}

func TestUpcomingStopsPagingOnceThePageIsSettled(t *testing.T) {
	var singles []*calendar.CalendarObject
	for i := 1; i <= 30; i++ {
		singles = append(singles, upcomingSingle(t, fmt.Sprintf("s%02d", i), i, false))
	}
	repo := newFakeUpcomingRepo(singles...)
	got, truncated, err := NewUpcomingUseCase(repo).Execute(context.Background(), 1, upcomingFrom, 2)
	require.NoError(t, err)
	assert.Equal(t, []string{"s01", "s02"}, summaries(got))
	assert.True(t, truncated)
	// Page 1 (s01-s03) fills the page, but its last row starts exactly at the
	// third result, so one more page is read; then s06 starts after it.
	assert.Equal(t, 2, repo.pages)
}

// A series whose occurrences fall between and after the singles at the page
// cut ranks with them; a series in a calendar the user cannot read and an
// undecodable series are ignored.
func TestUpcomingMixesSeriesAndSinglesAroundTheCut(t *testing.T) {
	series := &calendar.CalendarObject{UUID: "series", CalendarID: 1, ICalData: "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nUID:series\r\nSUMMARY:daily\r\n" +
		"DTSTART:20261231T023000Z\r\nDTEND:20261231T033000Z\r\nRRULE:FREQ=DAILY\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"}
	foreign := &calendar.CalendarObject{UUID: "foreign", CalendarID: 9, ICalData: series.ICalData}
	broken := &calendar.CalendarObject{UUID: "broken", CalendarID: 1, ICalData: "BEGIN:VCALENDAR\r\n"}
	repo := newFakeUpcomingRepo(upcomingSingle(t, "a", 1, false), upcomingSingle(t, "b", 2, false),
		upcomingSingle(t, "c", 3, false), upcomingSingle(t, "d", 26, false))
	repo.series = []*calendar.CalendarObject{foreign, broken, series}
	got, truncated, err := NewUpcomingUseCase(repo).Execute(context.Background(), 1, upcomingFrom, 5)
	require.NoError(t, err)
	assert.Equal(t, []string{"a", "b", "daily", "c", "d"}, summaries(got))
	assert.True(t, truncated)
	require.NotEmpty(t, got)
	assert.Equal(t, "20270101T023000Z", got[2].Instance.RecurrenceID)

	got, truncated, err = NewUpcomingUseCase(repo).Execute(context.Background(), 1, upcomingFrom, 7)
	require.NoError(t, err)
	assert.Equal(t, []string{"a", "b", "daily", "c", "d", "daily", "daily"}, summaries(got))
	assert.True(t, truncated, "the series goes on")
}

func TestUpcomingWithoutReadableCalendars(t *testing.T) {
	repo := &fakeUpcomingRepo{}
	got, truncated, err := NewUpcomingUseCase(repo).Execute(context.Background(), 1, upcomingFrom, 7)
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.False(t, truncated)
	assert.Zero(t, repo.pages, "no object query without a calendar")
}
