package repository_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jherrma/caldav-server/internal/adapter/repository"
)

// TestListEventsOpenBounds (#293): a zero start or end leaves that side
// unbounded. A zero end used to be compared as year 1 and matched nothing.
func TestListEventsOpenBounds(t *testing.T) {
	db := newFeedDB(t)
	repo := repository.NewCalendarRepository(db)
	upcomingObject(t, db, 1, "ended", vevent("ended", "20200101T090000Z", "20200101T100000Z", "RRULE:FREQ=DAILY;COUNT=3\r\n"))
	upcomingObject(t, db, 1, "running", vevent("running", "20200102T090000Z", "20200102T100000Z", "RRULE:FREQ=WEEKLY\r\n"))
	upcomingObject(t, db, 1, "past", vevent("past", "20250101T090000Z", "20250101T100000Z", ""))
	upcomingObject(t, db, 1, "future", vevent("future", "20300101T090000Z", "20300101T100000Z", ""))
	upcomingObject(t, db, 2, "other", vevent("other", "20300101T090000Z", "20300101T100000Z", ""))

	pivot := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name       string
		start, end time.Time
		want       []string
	}{
		{"no bounds", time.Time{}, time.Time{}, []string{"ended", "running", "past", "future"}},
		{"start only", pivot, time.Time{}, []string{"running", "future"}},
		{"end only", time.Time{}, pivot, []string{"ended", "running", "past"}},
		{"both", pivot, pivot.AddDate(0, 1, 0), []string{"running"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := repo.ListEvents(context.Background(), 1, tc.start, tc.end)
			require.NoError(t, err)
			assert.Equal(t, tc.want, objectUUIDs(got))
		})
	}
}
