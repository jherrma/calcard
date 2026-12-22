package http

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	authadapter "github.com/jherrma/caldav-server/internal/adapter/auth"
	"github.com/jherrma/caldav-server/internal/adapter/repository"
	"github.com/jherrma/caldav-server/internal/config"
	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/jherrma/caldav-server/internal/domain/calendar"
	"github.com/jherrma/caldav-server/internal/domain/user"
	"github.com/jherrma/caldav-server/internal/infrastructure/database"
	calendarusecase "github.com/jherrma/caldav-server/internal/usecase/calendar"
	"github.com/jherrma/caldav-server/internal/usecase/sharing"
	"github.com/jherrma/caldav-server/internal/usecase/subscription"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Handler tests for routes that only the integration suite covered before
// (#277, finding 23): the address-book share handler, the calendar public-link
// handler, the public iCalendar feed and the subscription error mapping. They
// run the real use cases on SQLite; the routes are mounted here, so they prove
// the handlers, not production routing (routes.go, integration suite).

type handlerEnv struct {
	t     *testing.T
	app   *fiber.App
	db    database.Database
	cfg   *config.Config
	users user.UserRepository
	jwt   *authadapter.JWTManager
}

func newHandlerEnv(t *testing.T) *handlerEnv {
	t.Helper()
	app, db, cfg := setupTestApp(t)
	return &handlerEnv{t: t, app: app, db: db, cfg: cfg,
		users: repository.NewUserRepository(db.DB()), jwt: authadapter.NewJWTManager(&cfg.JWT)}
}

func (e *handlerEnv) user(name string) (*user.User, string) {
	e.t.Helper()
	u := &user.User{UUID: name + "-uuid", Email: name + "@example.com", Username: name, PasswordHash: "h",
		IsActive: true, EmailVerified: true, DisplayName: "User " + name}
	require.NoError(e.t, e.users.Create(context.Background(), u))
	token, _, err := e.jwt.GenerateAccessToken(u.UUID, u.Email)
	require.NoError(e.t, err)
	return u, token
}

func (e *handlerEnv) call(method, path, token, body string) (int, string, http.Header) {
	e.t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, r)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := e.app.Test(req)
	require.NoError(e.t, err)
	raw, err := io.ReadAll(resp.Body)
	require.NoError(e.t, err)
	return resp.StatusCode, string(raw), resp.Header
}

func TestAddressBookShareHandler(t *testing.T) {
	e := newHandlerEnv(t)
	owner, ownerToken := e.user("abowner")
	target, _ := e.user("abtarget")
	_, strangerToken := e.user("abstranger")

	abRepo := repository.NewAddressBookRepository(e.db.DB())
	shareRepo := repository.NewAddressBookShareRepository(e.db.DB())
	book := &addressbook.AddressBook{UUID: "book-uuid", UserID: owner.ID, Name: "Book", Path: "book", SyncToken: "s", CTag: "c"}
	require.NoError(t, abRepo.Create(context.Background(), book))
	other := &addressbook.AddressBook{UUID: "other-book-uuid", UserID: owner.ID, Name: "Other", Path: "other", SyncToken: "s", CTag: "c"}
	require.NoError(t, abRepo.Create(context.Background(), other))

	h := NewAddressBookShareHandler(
		sharing.NewCreateAddressBookShareUseCase(shareRepo, abRepo, e.users),
		sharing.NewListAddressBookSharesUseCase(shareRepo, abRepo),
		sharing.NewUpdateAddressBookShareUseCase(shareRepo, abRepo),
		sharing.NewRevokeAddressBookShareUseCase(shareRepo, abRepo),
		abRepo,
	)
	g := e.app.Group("/api/v1/addressbooks", Authenticate(e.jwt, e.users))
	g.Post("/:id/shares", h.Create)
	g.Get("/:id/shares", h.List)
	g.Patch("/:id/shares/:share_id", h.Update)
	g.Delete("/:id/shares/:share_id", h.Revoke)

	base := "/api/v1/addressbooks/" + book.UUID + "/shares"

	t.Run("a foreign or unknown book is the same 404 on every route", func(t *testing.T) {
		for _, tc := range []struct{ method, suffix, body string }{
			{"POST", "", `{"user_identifier":"abtarget@example.com","permission":"read"}`},
			{"GET", "", ""},
			{"PATCH", "/x", `{"permission":"read"}`},
			{"DELETE", "/x", ""},
		} {
			foreignStatus, foreignBody, _ := e.call(tc.method, base+tc.suffix, strangerToken, tc.body)
			unknownStatus, unknownBody, _ := e.call(tc.method, "/api/v1/addressbooks/no-such-book/shares"+tc.suffix, ownerToken, tc.body)
			assert.Equal(t, http.StatusNotFound, foreignStatus, tc.method)
			assert.Equal(t, http.StatusNotFound, unknownStatus, tc.method)
			assert.JSONEq(t, `{"error":"not_found"}`, foreignBody, tc.method)
			assert.Equal(t, unknownBody, foreignBody, tc.method)
		}
	})

	t.Run("create refusals are 400s with the use case's message", func(t *testing.T) {
		for body, want := range map[string]string{
			`{"user_identifier":"abowner@example.com","permission":"read"}`: "cannot share address book with yourself",
			`{"user_identifier":"abtarget@example.com","permission":"all"}`: "invalid permission",
			`{"user_identifier":"nobody@example.com","permission":"read"}`:  "user 'nobody@example.com' not found",
			`{"user_identifier":`: "invalid_request",
		} {
			status, raw, _ := e.call("POST", base, ownerToken, body)
			assert.Equal(t, http.StatusBadRequest, status, body)
			assert.Equal(t, want, rawError(t, raw), body)
		}
	})

	var shareID string
	t.Run("create, list, update, revoke", func(t *testing.T) {
		status, raw, _ := e.call("POST", base, ownerToken, `{"user_identifier":"abtarget","permission":"read"}`)
		require.Equal(t, http.StatusCreated, status, raw)
		var created sharing.CreateAddressBookShareOutput
		require.NoError(t, json.Unmarshal([]byte(raw), &created))
		assert.Equal(t, book.UUID, created.AddressBookID, "the answer names the book by UUID")
		assert.Equal(t, target.UUID, created.SharedWith.ID)
		assert.Equal(t, "read", created.Permission)
		shareID = created.ID

		status, raw, _ = e.call("POST", base, ownerToken, `{"user_identifier":"abtarget","permission":"read"}`)
		assert.Equal(t, http.StatusBadRequest, status)
		assert.Equal(t, "address book is already shared with this user", rawError(t, raw))

		status, raw, _ = e.call("GET", base, ownerToken, "")
		require.Equal(t, http.StatusOK, status)
		var list sharing.ListAddressBookSharesOutput
		require.NoError(t, json.Unmarshal([]byte(raw), &list))
		require.Len(t, list.Shares, 1)
		assert.Equal(t, shareID, list.Shares[0].ID)

		status, raw, _ = e.call("PATCH", base+"/"+shareID, ownerToken, `{"permission":"read-write"}`)
		require.Equal(t, http.StatusOK, status, raw)
		assert.Contains(t, raw, `"permission":"read-write"`)

		// A share of another of the owner's books and an unknown one are the
		// same 404, whatever the body says (#279).
		for _, path := range []string{"/api/v1/addressbooks/" + other.UUID + "/shares/" + shareID, base + "/no-such-share"} {
			for _, tc := range []struct{ method, body string }{
				{"PATCH", `{"permission":"read"}`},
				{"PATCH", `{"permission":"all"}`},
				{"PATCH", `{"permission":`},
				{"DELETE", ""},
			} {
				status, raw, _ = e.call(tc.method, path, ownerToken, tc.body)
				assert.Equal(t, http.StatusNotFound, status, "%s %s %s", tc.method, path, tc.body)
				assert.JSONEq(t, `{"error":"share not found"}`, raw, "%s %s %s", tc.method, path, tc.body)
			}
		}

		// On a share that exists, a bad request stays a 400.
		for body, want := range map[string]string{
			`{"permission":"all"}`: "invalid permission",
			`{"permission":`:       "invalid_request",
		} {
			status, raw, _ = e.call("PATCH", base+"/"+shareID, ownerToken, body)
			assert.Equal(t, http.StatusBadRequest, status, body)
			assert.Equal(t, want, rawError(t, raw), body)
		}

		status, _, _ = e.call("DELETE", base+"/"+shareID, ownerToken, "")
		assert.Equal(t, http.StatusNoContent, status)
		status, raw, _ = e.call("GET", base, ownerToken, "")
		require.Equal(t, http.StatusOK, status)
		assert.JSONEq(t, `{"shares":[]}`, raw)
	})
}

func TestCalendarPublicHandlerAndFeed(t *testing.T) {
	e := newHandlerEnv(t)
	owner, ownerToken := e.user("pubowner")
	_, strangerToken := e.user("pubstranger")
	calRepo := repository.NewCalendarRepository(e.db.DB())
	cal := &calendar.Calendar{UUID: "pub-cal-uuid", UserID: owner.ID, Name: "Team: a/b", Color: "#123456",
		Timezone: "Europe/Berlin", SupportedComponents: "VEVENT", Path: "pub-cal-uuid.ics"}
	require.NoError(t, calRepo.Create(context.Background(), cal))
	obj := &calendar.CalendarObject{UUID: "pub-ev-uuid", CalendarID: cal.ID, Path: "ev.ics", UID: "ev@test",
		ETag: calendar.NewETag(), ICalData: "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//t//EN\r\nBEGIN:VEVENT\r\n" +
			"UID:ev@test\r\nDTSTAMP:20300101T000000Z\r\nDTSTART:20300101T100000Z\r\nDTEND:20300101T110000Z\r\n" +
			"SUMMARY:Public meeting\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"}
	require.NoError(t, obj.PopulateDenormFieldsFromICal())
	require.NoError(t, calRepo.CreateCalendarObject(context.Background(), obj))

	h := NewCalendarPublicHandler(
		calendarusecase.NewEnablePublicUseCase(calRepo),
		calendarusecase.NewGetPublicStatusUseCase(calRepo),
		calendarusecase.NewRegenerateTokenUseCase(calRepo),
		calRepo, e.cfg,
	)
	g := e.app.Group("/api/v1/calendars", Authenticate(e.jwt, e.users))
	g.Post("/:id/public", h.EnablePublic)
	g.Get("/:id/public", h.GetPublicStatus)
	g.Post("/:id/public/regenerate", h.RegenerateToken)
	e.app.Get("/public/calendar/:token", NewPublicCalendarHandler(calRepo).GetICalFeed)

	base := "/api/v1/calendars/" + cal.UUID + "/public"
	type publicState struct {
		Enabled   bool    `json:"enabled"`
		PublicURL *string `json:"public_url"`
		Token     *string `json:"token"`
	}
	decode := func(raw string) publicState {
		var s publicState
		require.NoError(t, json.Unmarshal([]byte(raw), &s), raw)
		return s
	}

	t.Run("only the owner reaches the public-link routes", func(t *testing.T) {
		for _, tc := range []struct{ method, path, body string }{
			{"POST", base, `{"enabled":true}`},
			{"GET", base, ""},
			{"POST", base + "/regenerate", ""},
		} {
			status, raw, _ := e.call(tc.method, tc.path, strangerToken, tc.body)
			assert.Equal(t, http.StatusNotFound, status, tc.path)
			assert.JSONEq(t, `{"error":"not_found"}`, raw)
		}
		status, raw, _ := e.call("GET", base, ownerToken, "")
		require.Equal(t, http.StatusOK, status)
		assert.False(t, decode(raw).Enabled, "a stranger's attempt enabled nothing")
	})

	var token string
	t.Run("enable, read the feed, regenerate", func(t *testing.T) {
		status, raw, _ := e.call("POST", base, ownerToken, `{"enabled":true}`)
		require.Equal(t, http.StatusOK, status, raw)
		s := decode(raw)
		require.True(t, s.Enabled)
		require.NotNil(t, s.Token)
		require.NotNil(t, s.PublicURL)
		token = *s.Token
		assert.True(t, strings.HasSuffix(*s.PublicURL, "/public/calendar/"+token+".ics"), *s.PublicURL)

		status, body, hdr := e.call("GET", "/public/calendar/"+token+".ics", "", "")
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "text/calendar; charset=utf-8", hdr.Get("Content-Type"))
		assert.Equal(t, `attachment; filename="Team- a-b.ics"`, hdr.Get("Content-Disposition"))
		// The feed's ETag is the calendar's current CTag (stored objects move it).
		stored, err := calRepo.GetByID(context.Background(), cal.ID)
		require.NoError(t, err)
		etag := hdr.Get("ETag")
		assert.Equal(t, `"`+stored.CTag+`"`, etag)
		assert.True(t, strings.HasPrefix(body, "BEGIN:VCALENDAR\r\n"))
		assert.Contains(t, body, "X-WR-CALNAME:Team: a/b\r\n")
		assert.Contains(t, body, "X-WR-TIMEZONE:Europe/Berlin\r\n")
		assert.Contains(t, body, "BEGIN:VEVENT\r\nUID:ev@test\r\n")
		assert.Contains(t, body, "SUMMARY:Public meeting\r\n")
		assert.Equal(t, 1, strings.Count(body, "BEGIN:VCALENDAR"), "one calendar wraps every event")

		status, _, _ = e.call("GET", "/public/calendar/"+token, "", "")
		assert.Equal(t, http.StatusOK, status, "the .ics suffix is optional")

		req := httptest.NewRequest("GET", "/public/calendar/"+token+".ics", nil)
		req.Header.Set("If-None-Match", etag)
		resp, err := e.app.Test(req)
		require.NoError(t, err)
		assert.Equal(t, http.StatusNotModified, resp.StatusCode)

		status, raw, _ = e.call("POST", base+"/regenerate", ownerToken, "")
		require.Equal(t, http.StatusOK, status, raw)
		fresh := decode(raw)
		require.NotNil(t, fresh.Token)
		assert.NotEqual(t, token, *fresh.Token)
		status, _, _ = e.call("GET", "/public/calendar/"+token+".ics", "", "")
		assert.Equal(t, http.StatusNotFound, status, "the old link stops working")
		status, _, _ = e.call("GET", "/public/calendar/"+*fresh.Token+".ics", "", "")
		assert.Equal(t, http.StatusOK, status)
		token = *fresh.Token
	})

	t.Run("disabled or unknown links are 404", func(t *testing.T) {
		status, raw, _ := e.call("POST", base, ownerToken, `{"enabled":false}`)
		require.Equal(t, http.StatusOK, status, raw)
		assert.False(t, decode(raw).Enabled)
		status, body, _ := e.call("GET", "/public/calendar/"+token+".ics", "", "")
		assert.Equal(t, http.StatusNotFound, status, "a disabled calendar is not served")
		assert.Equal(t, "Calendar not found", body)
		status, _, _ = e.call("GET", "/public/calendar/no-such-token.ics", "", "")
		assert.Equal(t, http.StatusNotFound, status)

		// A token still stored on a disabled calendar is not served either:
		// the repository filters on the flag and the handler checks it again.
		require.NoError(t, e.db.DB().Model(&calendar.Calendar{}).Where("id = ?", cal.ID).
			Updates(map[string]any{"public_token": "dormant-token", "public_enabled": false}).Error)
		status, _, _ = e.call("GET", "/public/calendar/dormant-token.ics", "", "")
		assert.Equal(t, http.StatusNotFound, status)
	})
}

func TestSubscriptionErrorMapping(t *testing.T) {
	app := fiber.New()
	var current error
	app.Get("/", func(c fiber.Ctx) error { return subscriptionError(c, current) })

	for _, tc := range []struct {
		err     error
		status  int
		message string
	}{
		{subscription.ErrNotFound, 404, "Subscription not found"},
		{fmt.Errorf("load: %w", subscription.ErrNotFound), 404, "Subscription not found"},
		{subscription.ErrLimitReached, 409, "subscription limit reached"},
		{subscription.ErrInvalidInput, 400, "invalid input"},
		{subscription.ErrInvalidURL, 400, "invalid feed URL"},
		{subscription.ErrNotCalendar, 400, "the URL did not return iCalendar data"},
		{subscription.ErrTooLarge, 400, "feed is too large"},
		{subscription.ErrEmptyFeed, 400, "the feed contains no events"},
		{fmt.Errorf("fetch: %w", &subscription.FeedError{Message: "The feed answered HTTP 404"}), 400, "The feed answered HTTP 404"},
		// Anything else is ours: a generic 500 that does not describe it.
		{errors.New("database is locked: secret detail"), 500, "Failed to process calendar subscription"},
	} {
		current = tc.err
		resp, err := app.Test(httptest.NewRequest("GET", "/", nil))
		require.NoError(t, err)
		raw, _ := io.ReadAll(resp.Body)
		assert.Equal(t, tc.status, resp.StatusCode, tc.err.Error())
		assert.JSONEq(t, fmt.Sprintf(`{"status":"error","message":%q}`, tc.message), string(raw), tc.err.Error())
	}
}

// rawError reads the {"error": ...} message of the raw-JSON share routes.
func rawError(t *testing.T, raw string) string {
	t.Helper()
	var body struct {
		Error string `json:"error"`
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &body), raw)
	return body.Error
}
