//go:build integration

package integration_test

import (
	"encoding/json"
	"math/rand/v2"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// credUsername returns a fresh DAV credential username: the label plus eight
// random letters. New credential usernames may only hold lowercase letters
// a-z (user.ValidateDAVCredentialUsername), so no timestamp or counter.
func credUsername(label string) string {
	var b strings.Builder
	b.WriteString(label)
	for range 8 {
		b.WriteByte(byte('a' + rand.IntN(26)))
	}
	return b.String()
}

// lastUsedOf polls a credentials list endpoint until the named entry reports a
// last_used_at. The write happens in a background goroutine after a successful
// DAV request, so the first list call may still race it; returns the timestamp
// (empty once the deadline passes without one).
func lastUsedOf(t *testing.T, token, listPath, username string) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		var list struct {
			Credentials []struct {
				Username   string  `json:"username"`
				LastUsedAt *string `json:"last_used_at"`
			} `json:"credentials"`
		}
		if code := doJSONRaw(t, http.MethodGet, listPath, token, nil, &list); code != http.StatusOK {
			t.Fatalf("list %s: status %d", listPath, code)
		}
		for _, c := range list.Credentials {
			if c.Username == username && c.LastUsedAt != nil {
				return *c.LastUsedAt
			}
		}
		if !time.Now().Before(deadline) {
			return ""
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestDedicatedCalDAVCredential covers the standalone DAV credential flow
// — separate from user email + app password — which is the way to hand out
// scoped, read-only access to a third party without giving them your real
// account. A bug in this flow typically means *write* credentials silently
// get read-only semantics, or worse, read-only credentials accept writes.
func TestDedicatedCalDAVCredential(t *testing.T) {
	email := "caldav-cred@example.test"
	password := "credSecret!123"
	token, username := registerAndLoginFull(t, email, password, "CalDAV Cred User")

	// The user always has a default Personal calendar we can PROPFIND.
	idx := listCalendarsIndex(t, token)
	personal, ok := idx["Personal"]
	require.True(t, ok)
	calPath := personal.UUID + ".ics"

	// --- Create a read-only CalDAV credential ---------------------------
	rawPass := "ReadOnlyPass_v3rY!S1x"
	credUser := credUsername("readonly")
	var created struct {
		ID         string `json:"id"` // UUID of the credential row
		Username   string `json:"username"`
		Permission string `json:"permission"`
	}
	code := doJSONRaw(t, http.MethodPost, "/caldav-credentials/", token, map[string]any{
		"name":       "Read-only sync",
		"username":   credUser,
		"password":   rawPass,
		"permission": "read",
	}, &created)
	require.Equalf(t, http.StatusCreated, code, "create caldav credential: code %d", code)
	require.NotEmpty(t, created.ID)
	assert.Equal(t, credUser, created.Username)
	assert.Equal(t, "read", created.Permission)

	// --- List surfaces the credential -----------------------------------
	var list struct {
		Credentials []struct {
			ID         string `json:"id"`
			Username   string `json:"username"`
			Permission string `json:"permission"`
		} `json:"credentials"`
	}
	code = doJSONRaw(t, http.MethodGet, "/caldav-credentials/", token, nil, &list)
	require.Equal(t, http.StatusOK, code)
	var matching bool
	for _, c := range list.Credentials {
		if c.Username == credUser {
			matching = true
			assert.Equal(t, "read", c.Permission)
			break
		}
	}
	assert.True(t, matching, "list must surface the credential we just created")

	// --- Authenticate a DAV request with it (read) ----------------------
	propfind := propfindCalendarBody
	status, _, body := davCall(t, "PROPFIND",
		"/dav/"+username+"/calendars/"+calPath+"/",
		credUser, rawPass, propfind, depthHeader("0"))
	require.Equalf(t, http.StatusMultiStatus, status,
		"read-only credential must authorize PROPFIND: %s", string(body))

	// --- A successful DAV request must stamp last_used_at (the settings
	// page shows "Never used" until then) --------------------------------
	assert.NotEmpty(t, lastUsedOf(t, token, "/caldav-credentials/", credUser),
		"last_used_at must be set after a successful DAV request")

	// --- Writes must be rejected (read-only scope) ----------------------
	eventPath := "/dav/" + username + "/calendars/" + calPath + "/readonly-write.ics"
	ical := buildMinimalVEvent("readonly-write", "Should never land",
		time.Date(2032, 3, 1, 9, 0, 0, 0, time.UTC))
	status, _, body = davCall(t, "PUT", eventPath, credUser, rawPass, ical,
		map[string]string{"Content-Type": "text/calendar; charset=utf-8"})
	assert.Equalf(t, http.StatusForbidden, status,
		"read-only CalDAV credential must NOT accept PUT (got %d, body: %s)", status, string(body))

	// --- Protocol binding (M13): a CalDAV credential must not be usable on
	// addressbook paths ---------------------------------------------------
	status, _, _ = davCall(t, "PROPFIND", "/dav/"+username+"/addressbooks/",
		credUser, rawPass, propfindPrincipalBody, depthHeader("1"))
	assert.Equalf(t, http.StatusForbidden, status,
		"CalDAV credential must be forbidden on addressbook paths (got %d)", status)

	// --- Revoke ---------------------------------------------------------
	status, raw := restCall(t, http.MethodDelete, "/caldav-credentials/"+created.ID, token, nil)
	require.Equalf(t, http.StatusNoContent, status, "revoke: %s", errorMessage(raw))

	// --- After revoke, auth must fail -----------------------------------
	status, _, _ = davCall(t, "PROPFIND",
		"/dav/"+username+"/calendars/"+calPath+"/",
		credUser, rawPass, propfind, depthHeader("0"))
	assert.Equal(t, http.StatusUnauthorized, status,
		"revoked DAV credential must no longer authenticate")
}

// TestDedicatedCardDAVCredential is the analogue for CardDAV. A read-write
// credential exercises the happy path and proves writes are allowed on an
// addressbook the credential's owner has access to.
func TestDedicatedCardDAVCredential(t *testing.T) {
	email := "carddav-cred@example.test"
	password := "credSecret!123"
	token, username := registerAndLoginFull(t, email, password, "CardDAV Cred User")

	// Grab the default Contacts addressbook URL-slug.
	var wrap struct {
		AddressBooks []struct {
			Name string `json:"Name"`
			Path string `json:"Path"`
		} `json:"addressbooks"`
	}
	code := doJSONRaw(t, http.MethodGet, "/addressbooks/", token, nil, &wrap)
	require.Equal(t, http.StatusOK, code)
	var abPath string
	for _, ab := range wrap.AddressBooks {
		if ab.Name == "Contacts" {
			abPath = ab.Path
			break
		}
	}
	require.NotEmpty(t, abPath)

	rawPass := "ReadWritePass_v3rY!S1x"
	credUser := credUsername("rw")
	var created struct {
		ID         string `json:"id"` // UUID of the credential row
		Username   string `json:"username"`
		Permission string `json:"permission"`
	}
	code = doJSONRaw(t, http.MethodPost, "/carddav-credentials/", token, map[string]any{
		"name":       "Read-write sync",
		"username":   credUser,
		"password":   rawPass,
		"permission": "read-write",
	}, &created)
	require.Equalf(t, http.StatusCreated, code, "create carddav credential: code %d", code)
	assert.Equal(t, "read-write", created.Permission)

	// --- PROPFIND the addressbook collection ----------------------------
	collection := "/dav/" + username + "/addressbooks/" + abPath + "/"
	status, _, body := davCall(t, "PROPFIND", collection, credUser, rawPass,
		propfindAddressBookBody, depthHeader("0"))
	require.Equalf(t, http.StatusMultiStatus, status,
		"read-write credential must authorize PROPFIND: %s", string(body))

	// A successful DAV request must stamp last_used_at (the settings page
	// shows "Never used" until then).
	assert.NotEmpty(t, lastUsedOf(t, token, "/carddav-credentials/", credUser),
		"last_used_at must be set after a successful DAV request")

	// --- PUT a contact via the dedicated CardDAV credential -------------
	contactUID := "carddav-cred-" + time.Now().Format("20060102T150405")
	contactPath := collection + contactUID + ".vcf"
	vcard := buildMinimalVCard(contactUID, "CarddavCred Test", "CardDav", "Cred")
	status, _, body = davCall(t, "PUT", contactPath, credUser, rawPass, vcard,
		map[string]string{"Content-Type": "text/vcard; charset=utf-8"})
	require.Contains(t, []int{http.StatusCreated, http.StatusNoContent}, status,
		"read-write carddav credential must accept PUT: %s", string(body))

	// Cross-check via REST that the contact landed in the right addressbook.
	// We can't use the credUser token for REST (it's a DAV credential, not
	// a JWT), so we re-use the user's bearer token.
	status, raw := restCall(t, http.MethodGet, "/contacts/search?q=CarddavCred", token, nil)
	require.Equal(t, http.StatusOK, status, errorMessage(raw))
	assert.Contains(t, string(raw), contactUID,
		"contact PUT via CardDAV credential should be visible to the owner")

	// --- Protocol binding (M13), symmetric to the CalDAV test: a CardDAV
	// credential must not be usable on calendar paths --------------------
	status, _, _ = davCall(t, "PROPFIND", "/dav/"+username+"/calendars/",
		credUser, rawPass, propfindCalendarHomeBody, depthHeader("1"))
	assert.Equalf(t, http.StatusForbidden, status,
		"CardDAV credential must be forbidden on calendar paths (got %d)", status)

	// Naming edge case: a calendar object path that merely contains the word
	// "addressbooks" must still classify as a calendar path by its segment, so
	// the CardDAV credential is refused (segment-based, not substring).
	status, _, _ = davCall(t, "GET", "/dav/"+username+"/calendars/some-cal/addressbooks.ics",
		credUser, rawPass, "", nil)
	assert.Equalf(t, http.StatusForbidden, status,
		"CardDAV credential must be refused on a calendar object path containing 'addressbooks' (got %d)", status)

	// --- A read-only CardDAV credential must refuse writes --------------
	roPass := "ReadOnlyCardPass_v3rY!S1x"
	roUser := credUsername("rocard")
	var roCreated struct {
		ID string `json:"id"`
	}
	code = doJSONRaw(t, http.MethodPost, "/carddav-credentials/", token, map[string]any{
		"name": "Read-only card sync", "username": roUser, "password": roPass, "permission": "read",
	}, &roCreated)
	require.Equalf(t, http.StatusCreated, code, "create read-only carddav credential: code %d", code)

	// Read is allowed...
	status, _, body = davCall(t, "PROPFIND", collection, roUser, roPass,
		propfindAddressBookBody, depthHeader("0"))
	require.Equalf(t, http.StatusMultiStatus, status,
		"read-only carddav credential must authorize PROPFIND: %s", string(body))
	// ...but PUT and DELETE are refused.
	roVcard := buildMinimalVCard("ro-should-not-land", "RO NoWrite", "RO", "NoWrite")
	status, _, body = davCall(t, "PUT", collection+"ro-should-not-land.vcf", roUser, roPass, roVcard,
		map[string]string{"Content-Type": "text/vcard; charset=utf-8"})
	assert.Equalf(t, http.StatusForbidden, status,
		"read-only carddav credential must NOT accept PUT (got %d, body: %s)", status, string(body))
	status, _, _ = davCall(t, "DELETE", contactPath, roUser, roPass, "", nil)
	assert.Equalf(t, http.StatusForbidden, status,
		"read-only carddav credential must NOT accept DELETE (got %d)", status)

	// --- Revoke, then auth fails ----------------------------------------
	status, raw = restCall(t, http.MethodDelete, "/carddav-credentials/"+created.ID, token, nil)
	require.Equalf(t, http.StatusNoContent, status, "revoke: %s", errorMessage(raw))

	status, _, _ = davCall(t, "PROPFIND", collection, credUser, rawPass,
		propfindAddressBookBody, depthHeader("0"))
	assert.Equal(t, http.StatusUnauthorized, status)
}

// TestDAVCredentialUsernameReusableAfterRevoke (F24): the username's unique
// index also covers revoked rows, while the create-time duplicate check skips
// them, so re-creating a revoked credential's username used to pass the check
// and fail at INSERT ("UNIQUE constraint failed", answered 400). Revoke now
// releases the name; a live duplicate is still a 409 with the old message.
func TestDAVCredentialUsernameReusableAfterRevoke(t *testing.T) {
	token, _ := registerAndLoginFull(t, "cred-reuse@example.test", "credSecret!123", "Cred Reuse User")
	other, _ := registerAndLoginFull(t, "cred-reuse-2@example.test", "credSecret!123", "Cred Reuse Other")

	for _, kind := range []string{"caldav", "carddav"} {
		t.Run(kind, func(t *testing.T) {
			endpoint := "/" + kind + "-credentials/"
			credUser := credUsername("reuse" + kind)
			create := func(tok, pass string) (int, string, []byte) {
				var out struct {
					ID string `json:"id"`
				}
				status, raw := restCall(t, http.MethodPost, endpoint, tok, map[string]any{
					"name": "reuse", "username": credUser, "password": pass, "permission": "read",
				})
				_ = json.Unmarshal(raw, &out)
				return status, out.ID, raw
			}

			status, firstID, raw := create(token, "FirstPass_123")
			require.Equalf(t, http.StatusCreated, status, "create: %s", errorMessage(raw))

			status, _, raw = create(other, "OtherPass_123")
			assert.Equalf(t, http.StatusConflict, status, "a live username is taken: %s", errorMessage(raw))
			assert.Equal(t, "username '"+credUser+"' is already in use", errorMessage(raw))

			status, raw = restCall(t, http.MethodDelete, endpoint+firstID, token, nil)
			require.Equalf(t, http.StatusNoContent, status, "revoke: %s", errorMessage(raw))

			// The other account takes the released name.
			status, secondID, raw := create(other, "SecondPass_123")
			require.Equalf(t, http.StatusCreated, status, "reusing a revoked credential's username: %s", errorMessage(raw))
			assert.NotEqual(t, firstID, secondID)

			status, _, _ = davCall(t, "PROPFIND", "/dav/", credUser, "SecondPass_123", propfindPrincipalBody, depthHeader("0"))
			assert.Equal(t, http.StatusMultiStatus, status, "the new credential authenticates")
			status, _, _ = davCall(t, "PROPFIND", "/dav/", credUser, "FirstPass_123", propfindPrincipalBody, depthHeader("0"))
			assert.Equal(t, http.StatusUnauthorized, status, "the revoked credential's password stays dead")

			status, raw = restCall(t, http.MethodDelete, endpoint+secondID, other, nil)
			require.Equalf(t, http.StatusNoContent, status, "cleanup revoke: %s", errorMessage(raw))
		})
	}
}

// TestDAVCredentialRevokeUnknownIsNotFound: revoking a credential that does
// not exist, belongs to another account or is already revoked is the same
// 404 for both kinds. The CardDAV repository answers (nil, nil) for an unknown
// id and the use case dereferenced it: a nil-pointer panic, answered as a 500
// whose body was the Go runtime error (found by #277).
func TestDAVCredentialRevokeUnknownIsNotFound(t *testing.T) {
	token, _ := registerAndLoginFull(t, "cred-revoke-404@example.test", "credSecret!123", "Cred Revoke User")
	other, _ := registerAndLoginFull(t, "cred-revoke-404b@example.test", "credSecret!123", "Cred Revoke Other")

	for _, kind := range []string{"caldav", "carddav"} {
		t.Run(kind, func(t *testing.T) {
			endpoint := "/" + kind + "-credentials/"
			var created struct {
				ID string `json:"id"`
			}
			require.Equal(t, http.StatusCreated, doJSONRaw(t, http.MethodPost, endpoint, token, map[string]any{
				"name": "revoke", "username": credUsername("revnf" + kind), "password": "RevokePass_123", "permission": "read",
			}, &created))

			for name, call := range map[string]func() (int, []byte){
				"unknown id": func() (int, []byte) {
					return restCall(t, http.MethodDelete, endpoint+"00000000-0000-0000-0000-000000000000", token, nil)
				},
				"another account's credential": func() (int, []byte) {
					return restCall(t, http.MethodDelete, endpoint+created.ID, other, nil)
				},
			} {
				status, raw := call()
				assert.Equalf(t, http.StatusNotFound, status, "%s: %s", name, string(raw))
				assert.Equal(t, "Credential not found", errorMessage(raw), name)
			}

			status, raw := restCall(t, http.MethodDelete, endpoint+created.ID, token, nil)
			require.Equalf(t, http.StatusNoContent, status, "revoke: %s", string(raw))
			status, raw = restCall(t, http.MethodDelete, endpoint+created.ID, token, nil)
			assert.Equalf(t, http.StatusNotFound, status, "revoking twice: %s", string(raw))
			assert.Equal(t, "Credential not found", errorMessage(raw))
		})
	}
}
