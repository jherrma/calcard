package repository_test

import (
	"context"
	"testing"

	"github.com/jherrma/caldav-server/internal/adapter/repository"
	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/jherrma/caldav-server/internal/domain/calendar"
	"github.com/jherrma/caldav-server/internal/domain/sharing"
	"github.com/jherrma/caldav-server/internal/domain/user"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestFindShareForUser (#268, finding 4): the one-join share lookup the DAV
// backends resolve a shared collection with matches by UUID or legacy path,
// only the caller's own live shares of live collections, lowest share first,
// with the owner loaded.
func TestFindShareForUser(t *testing.T) {
	db := perfDB(t) // user 1 is the owner
	ctx := context.Background()
	sharee := &user.User{UUID: "sharee", Email: "sharee@example.com", Username: "sharee", PasswordHash: "x", IsActive: true}
	other := &user.User{UUID: "other", Email: "other@example.com", Username: "other", PasswordHash: "x", IsActive: true}
	require.NoError(t, db.Create(sharee).Error)
	require.NoError(t, db.Create(other).Error)

	calRepo := repository.NewCalendarRepository(db)
	mkCal := func(uuid, path string) *calendar.Calendar {
		c := &calendar.Calendar{UUID: uuid, UserID: 1, Path: path, Name: uuid, Color: "#000000", Timezone: "UTC"}
		require.NoError(t, calRepo.Create(ctx, c))
		return c
	}
	a, b, gone := mkCal("cal-a", "same-path"), mkCal("cal-b", "same-path"), mkCal("cal-gone", "gone-path")
	shares := repository.NewCalendarShareRepository(db)
	for i, s := range []sharing.CalendarShare{
		{UUID: "s1", CalendarID: a.ID, SharedWithID: sharee.ID, Permission: "read"},
		{UUID: "s2", CalendarID: b.ID, SharedWithID: sharee.ID, Permission: "read-write"},
		{UUID: "s3", CalendarID: gone.ID, SharedWithID: sharee.ID, Permission: "read"},
		{UUID: "s4", CalendarID: b.ID, SharedWithID: other.ID, Permission: "read"},
	} {
		s := s
		require.NoError(t, shares.Create(ctx, &s), i)
	}
	require.NoError(t, db.Delete(&calendar.Calendar{}, gone.ID).Error) // soft-deleted calendar

	got, err := shares.FindCalendarShareForUser(ctx, sharee.ID, "cal-b")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "s2", got.UUID)
	assert.Equal(t, b.ID, got.Calendar.ID)
	assert.Equal(t, "perfowner", got.Calendar.Owner.Username, "the owner is loaded for the description")

	got, err = shares.FindCalendarShareForUser(ctx, sharee.ID, "same-path")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "s1", got.UUID, "a legacy path held by two shares answers the lowest share")

	for _, seg := range []string{"gone-path", "cal-gone", "nothing"} {
		got, err = shares.FindCalendarShareForUser(ctx, sharee.ID, seg)
		require.NoError(t, err)
		assert.Nil(t, got, seg)
	}
	got, err = shares.FindCalendarShareForUser(ctx, other.ID, "cal-a")
	require.NoError(t, err)
	assert.Nil(t, got, "another user's share is not the caller's")

	abRepo := repository.NewAddressBookRepository(db)
	book := &addressbook.AddressBook{UUID: "book-uuid", UserID: 1, Path: "book-path", Name: "b"}
	require.NoError(t, abRepo.Create(ctx, book))
	abShares := repository.NewAddressBookShareRepository(db)
	require.NoError(t, abShares.Create(ctx, &sharing.AddressBookShare{UUID: "abs", AddressBookID: book.ID, SharedWithID: sharee.ID, Permission: "read-write"}))
	for _, seg := range []string{"book-uuid", "book-path"} {
		abShare, err := abShares.FindAddressBookShareForUser(ctx, sharee.ID, seg)
		require.NoError(t, err)
		require.NotNil(t, abShare, seg)
		assert.Equal(t, book.ID, abShare.AddressBook.ID)
		assert.Equal(t, "perfowner", abShare.AddressBook.User.Username)
		assert.Equal(t, "read-write", abShare.Permission)
	}
	abShare, err := abShares.FindAddressBookShareForUser(ctx, other.ID, "book-uuid")
	require.NoError(t, err)
	assert.Nil(t, abShare)
}
