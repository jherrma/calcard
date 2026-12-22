package repository_test

import (
	"context"
	"testing"

	"github.com/jherrma/caldav-server/internal/adapter/repository"
	"github.com/jherrma/caldav-server/internal/domain/calendar"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestGetEventCounts (#268, finding 8): one grouped query answers what
// GetEventCount answers per calendar: events only, live rows only.
func TestGetEventCounts(t *testing.T) {
	db := perfDB(t)
	ctx := context.Background()
	ids := seedPerfCalendars(t, db, 3, 4)
	repo := repository.NewCalendarRepository(db)
	require.NoError(t, db.Create(&calendar.CalendarObject{UUID: "task", CalendarID: ids[0], Path: "t.ics", UID: "t", ETag: "e", ComponentType: calendar.ComponentToDo, ICalData: "x"}).Error)
	require.NoError(t, db.Where("calendar_id = ? AND path = ?", ids[1], "ev-4.ics").Delete(&calendar.CalendarObject{}).Error)

	counts, err := repo.GetEventCounts(ctx, append(ids, 999))
	require.NoError(t, err)
	for _, id := range ids {
		one, err := repo.GetEventCount(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, one, counts[id], id)
	}
	assert.Equal(t, map[uint]int64{ids[0]: 4, ids[1]: 3, ids[2]: 4}, counts)

	empty, err := repo.GetEventCounts(ctx, nil)
	require.NoError(t, err)
	assert.Empty(t, empty)
}
