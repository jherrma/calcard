package sharing_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jherrma/caldav-server/internal/adapter/repository"
	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/jherrma/caldav-server/internal/domain/calendar"
	domainsharing "github.com/jherrma/caldav-server/internal/domain/sharing"
	"github.com/jherrma/caldav-server/internal/domain/user"
	"github.com/jherrma/caldav-server/internal/infrastructure/database"
	addressbookuc "github.com/jherrma/caldav-server/internal/usecase/addressbook"
	"github.com/jherrma/caldav-server/internal/usecase/sharing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// These tests run the share use cases against the real repositories on an
// in-memory SQLite database (#277, findings 3 and 23): what they assert is the
// row that ends up stored, not which mock method was called.

type shareEnv struct {
	t        *testing.T
	ctx      context.Context
	db       *gorm.DB
	users    user.UserRepository
	cals     calendar.CalendarRepository
	books    addressbook.Repository
	calShare domainsharing.CalendarShareRepository
	abShare  domainsharing.AddressBookShareRepository
}

func newShareEnv(t *testing.T) *shareEnv {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(database.Models()...))
	return &shareEnv{
		t:        t,
		ctx:      context.Background(),
		db:       db,
		users:    repository.NewUserRepository(db),
		cals:     repository.NewCalendarRepository(db),
		books:    repository.NewAddressBookRepository(db),
		calShare: repository.NewCalendarShareRepository(db),
		abShare:  repository.NewAddressBookShareRepository(db),
	}
}

func (e *shareEnv) user(name string) *user.User {
	e.t.Helper()
	u := &user.User{
		UUID:         uuid.NewString(),
		Email:        name + "@example.com",
		Username:     name,
		DisplayName:  "User " + name,
		PasswordHash: "x",
		IsActive:     true,
	}
	require.NoError(e.t, e.users.Create(e.ctx, u))
	return u
}

func (e *shareEnv) calendar(owner *user.User) *calendar.Calendar {
	e.t.Helper()
	c := &calendar.Calendar{UUID: uuid.NewString(), UserID: owner.ID, Name: "Cal", Color: "#123456",
		Timezone: "UTC", SupportedComponents: "VEVENT"}
	c.Path = c.UUID + ".ics"
	require.NoError(e.t, e.cals.Create(e.ctx, c))
	return c
}

func (e *shareEnv) book(owner *user.User) *addressbook.AddressBook {
	e.t.Helper()
	b := &addressbook.AddressBook{UUID: uuid.NewString(), UserID: owner.ID, Name: "Book", SyncToken: "s", CTag: "c"}
	b.Path = b.UUID
	require.NoError(e.t, e.db.Create(b).Error)
	return b
}

func (e *shareEnv) calendarShares(calendarID uint) []domainsharing.CalendarShare {
	e.t.Helper()
	var rows []domainsharing.CalendarShare
	require.NoError(e.t, e.db.Unscoped().Where("calendar_id = ?", calendarID).Find(&rows).Error)
	return rows
}

func (e *shareEnv) bookShares(bookID uint) []domainsharing.AddressBookShare {
	e.t.Helper()
	var rows []domainsharing.AddressBookShare
	require.NoError(e.t, e.db.Unscoped().Where("address_book_id = ?", bookID).Find(&rows).Error)
	return rows
}

func TestCreateCalendarShareStoresTheShare(t *testing.T) {
	e := newShareEnv(t)
	owner, target := e.user("owner"), e.user("target")
	cal := e.calendar(owner)
	uc := sharing.NewCreateCalendarShareUseCase(e.calShare, e.cals, e.users)

	out, err := uc.Execute(e.ctx, owner.ID, sharing.CreateCalendarShareInput{
		CalendarID: cal.ID, UserIdentifier: target.Email, Permission: "read-write",
	})
	require.NoError(t, err)

	rows := e.calendarShares(cal.ID)
	require.Len(t, rows, 1, "exactly one share row is stored")
	assert.Equal(t, target.ID, rows[0].SharedWithID)
	assert.Equal(t, "read-write", rows[0].Permission)
	assert.Equal(t, rows[0].UUID, out.ID, "the answer names the stored share")
	assert.Equal(t, cal.UUID, out.CalendarID)
	assert.Equal(t, target.UUID, out.SharedWith.ID)
	assert.Equal(t, "target", out.SharedWith.Username)

	t.Run("by username too", func(t *testing.T) {
		other := e.user("other")
		_, err := uc.Execute(e.ctx, owner.ID, sharing.CreateCalendarShareInput{
			CalendarID: cal.ID, UserIdentifier: "other", Permission: "read",
		})
		require.NoError(t, err)
		require.Len(t, e.calendarShares(cal.ID), 2)
		var row domainsharing.CalendarShare
		require.NoError(t, e.db.Where("calendar_id = ? AND shared_with_id = ?", cal.ID, other.ID).First(&row).Error)
		assert.Equal(t, "read", row.Permission)
	})
}

func TestCreateCalendarShareRefusals(t *testing.T) {
	e := newShareEnv(t)
	owner, target, stranger := e.user("owner"), e.user("target"), e.user("stranger")
	cal := e.calendar(owner)
	uc := sharing.NewCreateCalendarShareUseCase(e.calShare, e.cals, e.users)

	t.Run("sharing with yourself", func(t *testing.T) {
		_, err := uc.Execute(e.ctx, owner.ID, sharing.CreateCalendarShareInput{
			CalendarID: cal.ID, UserIdentifier: owner.Email, Permission: "read",
		})
		assert.ErrorIs(t, err, calendar.ErrInvalidInput)
		assert.EqualError(t, err, "cannot share calendar with yourself")
		assert.Empty(t, e.calendarShares(cal.ID))
	})

	t.Run("an unknown permission", func(t *testing.T) {
		_, err := uc.Execute(e.ctx, owner.ID, sharing.CreateCalendarShareInput{
			CalendarID: cal.ID, UserIdentifier: target.Email, Permission: "admin",
		})
		assert.ErrorIs(t, err, calendar.ErrInvalidInput)
		assert.EqualError(t, err, "invalid permission")
		assert.Empty(t, e.calendarShares(cal.ID))
	})

	t.Run("a calendar of another user", func(t *testing.T) {
		_, err := uc.Execute(e.ctx, stranger.ID, sharing.CreateCalendarShareInput{
			CalendarID: cal.ID, UserIdentifier: target.Email, Permission: "read",
		})
		assert.ErrorIs(t, err, calendar.ErrNotFound)
		assert.Empty(t, e.calendarShares(cal.ID))
	})

	t.Run("the same user twice", func(t *testing.T) {
		_, err := uc.Execute(e.ctx, owner.ID, sharing.CreateCalendarShareInput{
			CalendarID: cal.ID, UserIdentifier: target.Email, Permission: "read",
		})
		require.NoError(t, err)
		_, err = uc.Execute(e.ctx, owner.ID, sharing.CreateCalendarShareInput{
			CalendarID: cal.ID, UserIdentifier: target.Username, Permission: "read-write",
		})
		assert.ErrorIs(t, err, calendar.ErrInvalidInput)
		assert.EqualError(t, err, "calendar is already shared with this user")
		rows := e.calendarShares(cal.ID)
		require.Len(t, rows, 1)
		assert.Equal(t, "read", rows[0].Permission, "the first share is left as it was")
	})
}

func TestUpdateCalendarShare(t *testing.T) {
	e := newShareEnv(t)
	owner, target, stranger := e.user("owner"), e.user("target"), e.user("stranger")
	cal, otherCal := e.calendar(owner), e.calendar(owner)
	created, err := sharing.NewCreateCalendarShareUseCase(e.calShare, e.cals, e.users).Execute(e.ctx, owner.ID,
		sharing.CreateCalendarShareInput{CalendarID: cal.ID, UserIdentifier: target.Email, Permission: "read"})
	require.NoError(t, err)
	uc := sharing.NewUpdateCalendarShareUseCase(e.calShare, e.cals)

	t.Run("changes the stored permission", func(t *testing.T) {
		out, err := uc.Execute(e.ctx, owner.ID, cal.ID, created.ID, sharing.UpdateCalendarShareInput{Permission: "read-write"})
		require.NoError(t, err)
		assert.Equal(t, "read-write", out.Permission)
		assert.Equal(t, target.UUID, out.SharedWith.ID)
		assert.Equal(t, cal.UUID, out.CalendarID)
		rows := e.calendarShares(cal.ID)
		require.Len(t, rows, 1)
		assert.Equal(t, "read-write", rows[0].Permission)
	})

	t.Run("refusals leave the share alone", func(t *testing.T) {
		_, err := uc.Execute(e.ctx, owner.ID, cal.ID, created.ID, sharing.UpdateCalendarShareInput{Permission: "owner"})
		assert.ErrorIs(t, err, calendar.ErrInvalidInput)

		_, err = uc.Execute(e.ctx, stranger.ID, cal.ID, created.ID, sharing.UpdateCalendarShareInput{Permission: "read"})
		assert.ErrorIs(t, err, calendar.ErrNotFound, "a calendar of another user is not found")

		_, err = uc.Execute(e.ctx, owner.ID, otherCal.ID, created.ID, sharing.UpdateCalendarShareInput{Permission: "read"})
		assert.ErrorIs(t, err, sharing.ErrCalendarShareNotFound, "a share of another calendar is not found")

		_, err = uc.Execute(e.ctx, owner.ID, cal.ID, uuid.NewString(), sharing.UpdateCalendarShareInput{Permission: "read"})
		assert.ErrorIs(t, err, sharing.ErrCalendarShareNotFound)

		rows := e.calendarShares(cal.ID)
		require.Len(t, rows, 1)
		assert.Equal(t, "read-write", rows[0].Permission)
	})
}

func TestRevokeCalendarShare(t *testing.T) {
	e := newShareEnv(t)
	owner, target, stranger := e.user("owner"), e.user("target"), e.user("stranger")
	cal, otherCal := e.calendar(owner), e.calendar(owner)
	created, err := sharing.NewCreateCalendarShareUseCase(e.calShare, e.cals, e.users).Execute(e.ctx, owner.ID,
		sharing.CreateCalendarShareInput{CalendarID: cal.ID, UserIdentifier: target.Email, Permission: "read"})
	require.NoError(t, err)
	uc := sharing.NewRevokeCalendarShareUseCase(e.calShare, e.cals)

	assert.ErrorIs(t, uc.Execute(e.ctx, stranger.ID, cal.ID, created.ID), calendar.ErrNotFound)
	assert.ErrorIs(t, uc.Execute(e.ctx, owner.ID, otherCal.ID, created.ID), sharing.ErrCalendarShareNotFound)
	assert.ErrorIs(t, uc.Execute(e.ctx, owner.ID, cal.ID, uuid.NewString()), sharing.ErrCalendarShareNotFound)
	require.Len(t, e.calendarShares(cal.ID), 1, "refused revokes delete nothing")

	require.NoError(t, uc.Execute(e.ctx, owner.ID, cal.ID, created.ID))
	assert.Empty(t, e.calendarShares(cal.ID), "the share row is gone (hard delete)")
	assert.ErrorIs(t, uc.Execute(e.ctx, owner.ID, cal.ID, created.ID), sharing.ErrCalendarShareNotFound)
}

func TestListCalendarShares(t *testing.T) {
	e := newShareEnv(t)
	owner, a, b, stranger := e.user("owner"), e.user("a"), e.user("b"), e.user("stranger")
	cal := e.calendar(owner)
	create := sharing.NewCreateCalendarShareUseCase(e.calShare, e.cals, e.users)
	_, err := create.Execute(e.ctx, owner.ID, sharing.CreateCalendarShareInput{CalendarID: cal.ID, UserIdentifier: a.Email, Permission: "read"})
	require.NoError(t, err)
	_, err = create.Execute(e.ctx, owner.ID, sharing.CreateCalendarShareInput{CalendarID: cal.ID, UserIdentifier: b.Email, Permission: "read-write"})
	require.NoError(t, err)
	uc := sharing.NewListCalendarSharesUseCase(e.calShare, e.cals)

	out, err := uc.Execute(e.ctx, owner.ID, cal.ID)
	require.NoError(t, err)
	got := map[string]string{}
	for _, s := range out {
		got[s.SharedWith.Username] = s.Permission
		assert.Equal(t, cal.UUID, s.CalendarID)
	}
	assert.Equal(t, map[string]string{"a": "read", "b": "read-write"}, got)

	_, err = uc.Execute(e.ctx, stranger.ID, cal.ID)
	assert.ErrorIs(t, err, calendar.ErrNotFound)
}

func TestAddressBookShareLifecycle(t *testing.T) {
	e := newShareEnv(t)
	owner, target, stranger := e.user("owner"), e.user("target"), e.user("stranger")
	book, otherBook := e.book(owner), e.book(owner)
	create := sharing.NewCreateAddressBookShareUseCase(e.abShare, e.books, e.users)
	update := sharing.NewUpdateAddressBookShareUseCase(e.abShare, e.books)
	revoke := sharing.NewRevokeAddressBookShareUseCase(e.abShare, e.books)
	list := sharing.NewListAddressBookSharesUseCase(e.abShare, e.books)

	in := func(who, perm string) sharing.CreateAddressBookShareInput {
		return sharing.CreateAddressBookShareInput{AddressBookID: book.ID, UserIdentifier: who, Permission: perm}
	}

	// Refusals of create store nothing.
	_, err := create.Execute(e.ctx, owner.ID, in(owner.Email, "read"))
	assert.EqualError(t, err, "cannot share address book with yourself")
	_, err = create.Execute(e.ctx, owner.ID, in(target.Email, "admin"))
	assert.EqualError(t, err, "invalid permission")
	_, err = create.Execute(e.ctx, stranger.ID, in(target.Email, "read"))
	assert.ErrorIs(t, err, addressbookuc.ErrNotFound, "a foreign book is an unknown one")
	_, err = create.Execute(e.ctx, owner.ID, in("nobody", "read"))
	assert.EqualError(t, err, "user 'nobody' not found")
	require.Empty(t, e.bookShares(book.ID))

	created, err := create.Execute(e.ctx, owner.ID, in(target.Username, "read"))
	require.NoError(t, err)
	rows := e.bookShares(book.ID)
	require.Len(t, rows, 1)
	assert.Equal(t, target.ID, rows[0].SharedWithID)
	assert.Equal(t, "read", rows[0].Permission)
	assert.Equal(t, rows[0].UUID, created.ID)
	assert.Equal(t, book.UUID, created.AddressBookID)

	_, err = create.Execute(e.ctx, owner.ID, in(target.Email, "read-write"))
	assert.EqualError(t, err, "address book is already shared with this user")
	require.Len(t, e.bookShares(book.ID), 1)

	// Update.
	_, err = update.Execute(e.ctx, owner.ID, book.ID, created.ID, sharing.UpdateAddressBookShareInput{Permission: "all"})
	assert.EqualError(t, err, "invalid permission")
	_, err = update.Execute(e.ctx, stranger.ID, book.ID, created.ID, sharing.UpdateAddressBookShareInput{Permission: "read-write"})
	assert.ErrorIs(t, err, addressbookuc.ErrNotFound, "a foreign book is an unknown one")
	_, err = update.Execute(e.ctx, owner.ID, otherBook.ID, created.ID, sharing.UpdateAddressBookShareInput{Permission: "read-write"})
	assert.EqualError(t, err, "share not found")
	assert.Equal(t, "read", e.bookShares(book.ID)[0].Permission)

	out, err := update.Execute(e.ctx, owner.ID, book.ID, created.ID, sharing.UpdateAddressBookShareInput{Permission: "read-write"})
	require.NoError(t, err)
	assert.Equal(t, "read-write", out.Permission)
	assert.Equal(t, target.UUID, out.SharedWith.ID)
	assert.Equal(t, "read-write", e.bookShares(book.ID)[0].Permission)

	// List.
	listed, err := list.Execute(e.ctx, owner.ID, book.ID)
	require.NoError(t, err)
	require.Len(t, listed.Shares, 1)
	assert.Equal(t, created.ID, listed.Shares[0].ID)
	assert.Equal(t, "target", listed.Shares[0].SharedWith.Username)
	assert.Equal(t, "read-write", listed.Shares[0].Permission)
	_, err = list.Execute(e.ctx, stranger.ID, book.ID)
	assert.ErrorIs(t, err, addressbookuc.ErrNotFound, "a foreign book is an unknown one")

	// Revoke.
	assert.ErrorIs(t, revoke.Execute(e.ctx, stranger.ID, book.ID, created.ID), addressbookuc.ErrNotFound)
	assert.EqualError(t, revoke.Execute(e.ctx, owner.ID, otherBook.ID, created.ID), "share not found")
	require.Len(t, e.bookShares(book.ID), 1)
	require.NoError(t, revoke.Execute(e.ctx, owner.ID, book.ID, created.ID))
	assert.Empty(t, e.bookShares(book.ID), "the share row is gone (hard delete)")
}
