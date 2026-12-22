package repository_test

import (
	"context"
	"testing"

	"github.com/jherrma/caldav-server/internal/adapter/repository"
	"github.com/jherrma/caldav-server/internal/domain/calendar"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestReplaceGeneratedObjectsHardDeletes (#254): an event that left the
// generated calendar leaves no soft-deleted row behind (one per contact and
// year would pile up), and its removal is recorded for sync clients.
func TestReplaceGeneratedObjectsHardDeletes(t *testing.T) {
	db := newFeedDB(t)
	repo := repository.NewCalendarRepository(db)
	ctx := context.Background()
	cal := seedCalendar(t, repo, false)

	_, err := repo.ReplaceGeneratedObjects(ctx, cal.ID, "", []*calendar.CalendarObject{
		feedObject("birthday-a-2026", "A"), feedObject("birthday-b-2026", "B"),
	})
	require.NoError(t, err)
	before, err := repo.GetByID(ctx, cal.ID)
	require.NoError(t, err)

	stats, err := repo.ReplaceGeneratedObjects(ctx, cal.ID, "birthday-a-", nil)
	require.NoError(t, err)
	assert.Equal(t, 1, stats.Deleted)

	var rows []calendar.CalendarObject
	require.NoError(t, db.Unscoped().Where("calendar_id = ?", cal.ID).Find(&rows).Error)
	require.Len(t, rows, 1, "no tombstone of the removed event")
	assert.Equal(t, "birthday-b-2026", rows[0].UID)

	changes, err := repo.GetChangesSinceToken(ctx, cal.ID, before.SyncToken)
	require.NoError(t, err)
	require.Len(t, changes, 1)
	assert.Equal(t, "deleted", changes[0].ChangeType)
	assert.Equal(t, "birthday-a-2026", changes[0].ResourceUID)
}
