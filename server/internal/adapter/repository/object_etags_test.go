package repository_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/jherrma/caldav-server/internal/adapter/repository"
	"github.com/jherrma/caldav-server/internal/domain/calendar"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// TestGetObjectETags (#268, finding 3): path -> ETag of the live objects of one
// collection, for a path list longer than one IN chunk or for every object,
// with the lower id winning a shared path and soft-deleted rows left out.
func TestGetObjectETags(t *testing.T) {
	db := perfDB(t)
	ctx := context.Background()
	ids := seedPerfCalendars(t, db, 2, 600)
	repo := repository.NewCalendarRepository(db)

	all, err := repo.GetObjectETags(ctx, ids[0], nil)
	require.NoError(t, err)
	assert.Len(t, all, 600)
	assert.Equal(t, "etag-0", all["ev-0.ics"])
	assert.NotContains(t, all, "ev-600.ics", "another calendar's objects stay out")

	// A second live row on ev-1.ics (higher id) and a soft-deleted ev-2.ics.
	require.NoError(t, db.Create(&calendar.CalendarObject{UUID: "dup", CalendarID: ids[0], Path: "ev-1.ics", UID: "dup", ETag: "dup-etag", ComponentType: "VEVENT", ICalData: "x"}).Error)
	require.NoError(t, db.Where("calendar_id = ? AND path = ?", ids[0], "ev-2.ics").Delete(&calendar.CalendarObject{}).Error)

	paths := []string{"missing.ics"}
	for i := 0; i < 600; i++ {
		paths = append(paths, fmt.Sprintf("ev-%d.ics", i))
	}
	some, err := repo.GetObjectETags(ctx, ids[0], paths)
	require.NoError(t, err)
	assert.Len(t, some, 599)
	assert.Equal(t, "etag-1", some["ev-1.ics"], "the lower id wins, as GetCalendarObjectByPath")
	assert.NotContains(t, some, "ev-2.ics")
	assert.NotContains(t, some, "missing.ics")
	assert.Equal(t, "etag-599", some["ev-599.ics"], "a path past the first IN chunk")

	none, err := repo.GetObjectETags(ctx, ids[0], []string{})
	require.NoError(t, err)
	assert.Empty(t, none)

	abID := seedPerfAddressBook(t, db, 3)
	abRepo := repository.NewAddressBookRepository(db)
	cards, err := abRepo.GetObjectETags(ctx, abID, nil)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"card-0.vcf": "e-0", "card-1.vcf": "e-1", "card-2.vcf": "e-2"}, cards)
	cards, err = abRepo.GetObjectETags(ctx, abID, []string{"card-1.vcf"})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"card-1.vcf": "e-1"}, cards)
}

// TestGetObjectETagsIsChunked: a long path list is split into IN lists of at
// most 500 paths, so a large delta stays below the databases' limits on bound
// variables.
func TestGetObjectETagsIsChunked(t *testing.T) {
	db := perfDB(t)
	ctx := context.Background()
	ids := seedPerfCalendars(t, db, 1, 1)
	abID := seedPerfAddressBook(t, db, 1)
	paths := make([]string, 1001)
	for i := range paths {
		paths[i] = fmt.Sprintf("p-%d", i)
	}
	var vars []int
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("perf268:etag-vars", func(tx *gorm.DB) {
		vars = append(vars, len(tx.Statement.Vars))
	}))

	_, err := repository.NewCalendarRepository(db).GetObjectETags(ctx, ids[0], paths)
	require.NoError(t, err)
	assert.Equal(t, []int{501, 501, 2}, vars, "the calendar id plus at most 500 paths per query")
	vars = nil
	_, err = repository.NewAddressBookRepository(db).GetObjectETags(ctx, abID, paths)
	require.NoError(t, err)
	assert.Equal(t, []int{501, 501, 2}, vars)
}
