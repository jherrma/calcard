package http

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"testing"

	"github.com/jherrma/caldav-server/internal/adapter/repository"
	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/jherrma/caldav-server/internal/domain/calendar"
	domainsharing "github.com/jherrma/caldav-server/internal/domain/sharing"
	"github.com/jherrma/caldav-server/internal/usecase/sharing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var errShareLookup = errors.New("injected share lookup failure")

// The share repositories below are the real ones, except that looking up a
// share fails.
type failingCalendarShareLookup struct {
	domainsharing.CalendarShareRepository
}

func (failingCalendarShareLookup) GetByCalendarAndUser(context.Context, uint, uint) (*domainsharing.CalendarShare, error) {
	return nil, errShareLookup
}

type failingAddressBookShareLookup struct {
	domainsharing.AddressBookShareRepository
}

func (failingAddressBookShareLookup) GetByAddressBookAndUser(context.Context, uint, uint) (*domainsharing.AddressBookShare, error) {
	return nil, errShareLookup
}

func (failingAddressBookShareLookup) GetByUUID(context.Context, string) (*domainsharing.AddressBookShare, error) {
	return nil, errShareLookup
}

// TestCreateShareExistingLookupFailure guards #281: when the lookup for an
// existing share fails, creating a share is a logged 500 with the generic body
// and stores nothing. The error used to be ignored and the share created.
func TestCreateShareExistingLookupFailure(t *testing.T) {
	e := newHandlerEnv(t)
	owner, token := e.user("lookupowner")
	e.user("lookuptarget")
	ctx := context.Background()

	calRepo := repository.NewCalendarRepository(e.db.DB())
	cal := &calendar.Calendar{UUID: "lookup-cal", UserID: owner.ID, Name: "Cal", Path: "lookup-cal.ics", Timezone: "UTC", Color: "#112233"}
	require.NoError(t, calRepo.Create(ctx, cal))
	calShares := repository.NewCalendarShareRepository(e.db.DB())
	calHandler := NewCalendarShareHandler(
		sharing.NewCreateCalendarShareUseCase(failingCalendarShareLookup{calShares}, calRepo, e.users),
		nil, nil, nil, calRepo)

	bookRepo := repository.NewAddressBookRepository(e.db.DB())
	book := &addressbook.AddressBook{UUID: "lookup-book", UserID: owner.ID, Name: "Book", Path: "lookup-book", SyncToken: "s", CTag: "c"}
	require.NoError(t, bookRepo.Create(ctx, book))
	bookShares := repository.NewAddressBookShareRepository(e.db.DB())
	bookHandler := NewAddressBookShareHandler(
		sharing.NewCreateAddressBookShareUseCase(failingAddressBookShareLookup{bookShares}, bookRepo, e.users),
		nil, nil, nil, bookRepo)

	g := e.app.Group("/api/v1", Authenticate(e.jwt, e.users))
	g.Post("/calendars/:id/shares", calHandler.Create)
	g.Post("/addressbooks/:id/shares", bookHandler.Create)

	for _, tc := range []struct {
		name, path string
		stored     func() (int, error)
	}{
		{"calendar", "/api/v1/calendars/lookup-cal/shares", func() (int, error) {
			rows, err := calShares.ListByCalendarID(ctx, cal.ID)
			return len(rows), err
		}},
		{"address book", "/api/v1/addressbooks/lookup-book/shares", func() (int, error) {
			rows, err := bookShares.ListByAddressBookID(ctx, book.ID)
			return len(rows), err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logBuf bytes.Buffer
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, nil)))
			defer slog.SetDefault(prev)

			status, raw, _ := e.call(http.MethodPost, tc.path, token, `{"user_identifier":"lookuptarget@example.com","permission":"read"}`)
			assert.Equal(t, http.StatusInternalServerError, status, raw)
			assert.JSONEq(t, `{"error":"internal_error"}`, raw)
			assert.Contains(t, logBuf.String(), errShareLookup.Error(), "the cause is logged")

			n, err := tc.stored()
			require.NoError(t, err)
			assert.Zero(t, n, "no share is stored")
		})
	}
}

// TestAddressBookShareLookupFailure guards #279: an unknown share is a 404 on
// PATCH and DELETE, but a share that could not be looked up is a logged 500.
func TestAddressBookShareLookupFailure(t *testing.T) {
	e := newHandlerEnv(t)
	owner, token := e.user("lookupowner")
	bookRepo := repository.NewAddressBookRepository(e.db.DB())
	book := &addressbook.AddressBook{UUID: "lookup-book", UserID: owner.ID, Name: "Book", Path: "lookup-book", SyncToken: "s", CTag: "c"}
	require.NoError(t, bookRepo.Create(context.Background(), book))
	shares := failingAddressBookShareLookup{repository.NewAddressBookShareRepository(e.db.DB())}
	h := NewAddressBookShareHandler(nil, nil,
		sharing.NewUpdateAddressBookShareUseCase(shares, bookRepo),
		sharing.NewRevokeAddressBookShareUseCase(shares, bookRepo), bookRepo)
	g := e.app.Group("/api/v1", Authenticate(e.jwt, e.users))
	g.Patch("/addressbooks/:id/shares/:share_id", h.Update)
	g.Delete("/addressbooks/:id/shares/:share_id", h.Revoke)

	for _, tc := range []struct{ name, method, body string }{
		{"update", http.MethodPatch, `{"permission":"read"}`},
		{"update with a malformed body", http.MethodPatch, `{"permission":`},
		{"revoke", http.MethodDelete, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logBuf bytes.Buffer
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, nil)))
			defer slog.SetDefault(prev)

			status, raw, _ := e.call(tc.method, "/api/v1/addressbooks/lookup-book/shares/some-share", token, tc.body)
			assert.Equal(t, http.StatusInternalServerError, status, raw)
			assert.JSONEq(t, `{"error":"internal_error"}`, raw)
			assert.Contains(t, logBuf.String(), errShareLookup.Error(), "the cause is logged")
		})
	}
}
