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
	"github.com/jherrma/caldav-server/internal/domain/user"
	"github.com/jherrma/caldav-server/internal/usecase/sharing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

var errInjectedStorage = errors.New("injected storage failure")

// failStatement makes one kind of statement ("query", "create", "update",
// "delete") on table fail until the test ends, after letting the first skip of
// them through. The returned func reports whether it did.
func failStatement(t *testing.T, db *gorm.DB, kind, table string, skip int) func() bool {
	t.Helper()
	const name = "test:storage_failure"
	failed := false
	hook := func(tx *gorm.DB) {
		if tx.Statement.Table != table {
			return
		}
		if skip > 0 {
			skip--
			return
		}
		failed = true
		_ = tx.AddError(errInjectedStorage)
	}
	cb := db.Callback()
	var err error
	switch kind {
	case "query":
		err = cb.Query().Before("gorm:query").Register(name, hook)
		t.Cleanup(func() { require.NoError(t, cb.Query().Remove(name)) })
	case "create":
		err = cb.Create().Before("gorm:create").Register(name, hook)
		t.Cleanup(func() { require.NoError(t, cb.Create().Remove(name)) })
	case "update":
		err = cb.Update().Before("gorm:update").Register(name, hook)
		t.Cleanup(func() { require.NoError(t, cb.Update().Remove(name)) })
	case "delete":
		err = cb.Delete().Before("gorm:delete").Register(name, hook)
		t.Cleanup(func() { require.NoError(t, cb.Delete().Remove(name)) })
	default:
		t.Fatalf("unknown statement kind %q", kind)
	}
	require.NoError(t, err)
	return func() bool { return failed }
}

// TestStorageFailuresAreGeneric500s guards #279, #281 and #310: when a
// statement fails, the sharing, address-book, credential and calendar-list
// routes answer a logged 500 that does not describe it. They used to report
// "not found", echo the database's text or carry on as if nothing was found.
func TestStorageFailuresAreGeneric500s(t *testing.T) {
	e := newHandlerEnv(t)
	gdb := e.db.DB()
	ctx := context.Background()
	owner, token := e.user("storageowner")
	target, _ := e.user("storagetarget")
	sharee, _ := e.user("storagesharee")

	calRepo := repository.NewCalendarRepository(gdb)
	require.NoError(t, calRepo.Create(ctx, &calendar.Calendar{UUID: "cal", UserID: owner.ID, Name: "Cal", Path: "cal.ics", Timezone: "UTC", Color: "#112233"}))
	calShares := repository.NewCalendarShareRepository(gdb)
	bookRepo := repository.NewAddressBookRepository(gdb)
	book := &addressbook.AddressBook{UUID: "book", UserID: owner.ID, Name: "Book", Path: "book", SyncToken: "s", CTag: "c"}
	require.NoError(t, bookRepo.Create(ctx, book))
	bookShares := repository.NewAddressBookShareRepository(gdb)
	require.NoError(t, bookShares.Create(ctx, &domainsharing.AddressBookShare{UUID: "share", AddressBookID: book.ID, SharedWithID: sharee.ID, Permission: "read"}))
	require.NoError(t, repository.NewCalDAVCredentialRepository(gdb).Create(ctx,
		&user.CalDAVCredential{UUID: "cred", UserID: owner.ID, Name: "n", Username: "calcred", PasswordHash: "x", Permission: "read"}))
	require.NoError(t, repository.NewCardDAVCredentialRepository(gdb).Create(ctx,
		&user.CardDAVCredential{UUID: "cred", UserID: owner.ID, Name: "n", Username: "cardcred", PasswordHash: "x", Permission: "read"}))

	// The routes setupTestApp does not register; its groups for these prefixes
	// already authenticate.
	calHandler := NewCalendarShareHandler(sharing.NewCreateCalendarShareUseCase(calShares, calRepo, e.users), nil, nil, nil, calRepo)
	bookHandler := NewAddressBookShareHandler(
		sharing.NewCreateAddressBookShareUseCase(bookShares, bookRepo, e.users),
		sharing.NewListAddressBookSharesUseCase(bookShares, bookRepo),
		sharing.NewUpdateAddressBookShareUseCase(bookShares, bookRepo),
		sharing.NewRevokeAddressBookShareUseCase(bookShares, bookRepo), bookRepo)
	g := e.app.Group("/api/v1")
	g.Post("/calendars/:id/shares", calHandler.Create)
	g.Post("/addressbooks/:id/shares", bookHandler.Create)
	g.Get("/addressbooks/:id/shares", bookHandler.List)
	g.Patch("/addressbooks/:id/shares/:share_id", bookHandler.Update)
	g.Delete("/addressbooks/:id/shares/:share_id", bookHandler.Revoke)

	const (
		subGeneric = `{"error":"internal_error"}`
		shares     = "/addressbooks/book/shares"
		patch      = `{"permission":"read-write"}`
		cred       = `{"name":"Phone","username":"phonesync","password":"longenough1"}`
		credCreate = `{"error":"internal_error","message":"Failed to create credential"}`
		credRevoke = `{"error":"internal_error","message":"Failed to revoke credential"}`
	)
	byEmail := `{"user_identifier":"` + target.Email + `","permission":"read"}`
	byName := `{"user_identifier":"` + target.Username + `","permission":"read"}`

	for _, tc := range []struct {
		name, method, path, body string
		kind, table              string
		skip                     int
		want                     string
	}{
		// Authenticate loads the caller first: skip that users query.
		{"book share create: book", "POST", shares, byEmail, "query", "address_books", 0, subGeneric},
		{"book share create: book in the use case", "POST", shares, byEmail, "query", "address_books", 1, subGeneric},
		{"book share create: user by e-mail", "POST", shares, byEmail, "query", "users", 1, subGeneric},
		{"book share create: user by username", "POST", shares, byName, "query", "users", 2, subGeneric},
		{"book share create: existing share", "POST", shares, byEmail, "query", "addressbook_shares", 0, subGeneric},
		{"book share create: insert", "POST", shares, byEmail, "create", "addressbook_shares", 0, subGeneric},
		{"book share list", "GET", shares, "", "query", "addressbook_shares", 0, subGeneric},
		{"book share update: share", "PATCH", shares + "/share", patch, "query", "addressbook_shares", 0, subGeneric},
		{"book share update: share, malformed body", "PATCH", shares + "/share", `{"permission":`, "query", "addressbook_shares", 0, subGeneric},
		{"book share update: write", "PATCH", shares + "/share", patch, "update", "addressbook_shares", 0, subGeneric},
		{"book share revoke: share", "DELETE", shares + "/share", "", "query", "addressbook_shares", 0, subGeneric},
		{"book share revoke: delete", "DELETE", shares + "/share", "", "delete", "addressbook_shares", 0, subGeneric},

		{"calendar share create: existing share", "POST", "/calendars/cal/shares", byEmail, "query", "calendar_shares", 0, subGeneric},
		{"calendar list: shared calendars", "GET", "/calendars", "", "query", "calendar_shares", 0, `{"status":"error","message":"Failed to list calendars"}`},

		{"book get: lookup", "GET", "/addressbooks/book", "", "query", "address_books", 0, subGeneric},
		{"book get: use case", "GET", "/addressbooks/book", "", "query", "address_books", 1, subGeneric},
		{"book list", "GET", "/addressbooks", "", "query", "address_books", 0, subGeneric},
		{"book create", "POST", "/addressbooks", `{"name":"New"}`, "create", "address_books", 0, subGeneric},

		{"caldav credential create: username", "POST", "/caldav-credentials", cred, "query", "caldav_credentials", 0, credCreate},
		{"caldav credential create: insert", "POST", "/caldav-credentials", cred, "create", "caldav_credentials", 0, credCreate},
		{"caldav credential revoke: lookup", "DELETE", "/caldav-credentials/cred", "", "query", "caldav_credentials", 0, credRevoke},
		{"carddav credential create: username", "POST", "/carddav-credentials", cred, "query", "card_dav_credentials", 0, credCreate},
		{"carddav credential create: insert", "POST", "/carddav-credentials", cred, "create", "card_dav_credentials", 0, credCreate},
		{"carddav credential revoke: lookup", "DELETE", "/carddav-credentials/cred", "", "query", "card_dav_credentials", 0, credRevoke},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logBuf bytes.Buffer
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, nil)))
			defer slog.SetDefault(prev)
			failed := failStatement(t, gdb, tc.kind, tc.table, tc.skip)

			status, raw, _ := e.call(tc.method, "/api/v1"+tc.path, token, tc.body)
			require.True(t, failed(), "the request reached the failing statement")
			assert.Equal(t, http.StatusInternalServerError, status, raw)
			assert.JSONEq(t, tc.want, raw)
			assert.Contains(t, logBuf.String(), errInjectedStorage.Error(), "the cause is logged")
		})
	}

	// No failed request stored, changed or removed anything.
	for table, want := range map[string]int64{
		"addressbook_shares": 1, "calendar_shares": 0, "caldav_credentials": 1, "card_dav_credentials": 1,
	} {
		var n int64
		require.NoError(t, gdb.Table(table).Count(&n).Error)
		assert.Equal(t, want, n, table)
	}
	share, err := bookShares.GetByUUID(ctx, "share")
	require.NoError(t, err)
	require.NotNil(t, share)
	assert.Equal(t, "read", share.Permission)
}
