package http

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/jherrma/caldav-server/internal/domain/contact"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestContactHandler_ListDefaultLimit pins the documented page size of
// GET /addressbooks/:id/contacts without a limit (50) and its cap
// (#277, finding 6): 55 contacts are stored, one page holds 50.
func TestContactHandler_ListDefaultLimit(t *testing.T) {
	app, db, _, ab, token := setupContactHandlerTest(t)
	defer db.Close()

	for i := 0; i < 55; i++ {
		body, _ := json.Marshal(contact.Contact{GivenName: fmt.Sprintf("Person%02d", i), FamilyName: "Limit"})
		req, _ := http.NewRequest("POST", "/api/v1/addressbooks/"+ab.UUID+"/contacts", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req)
		require.NoError(t, err)
		require.Equal(t, fiber.StatusCreated, resp.StatusCode)
	}

	list := func(query string) (int, int, int) {
		t.Helper()
		req, _ := http.NewRequest("GET", "/api/v1/addressbooks/"+ab.UUID+"/contacts"+query, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := app.Test(req)
		require.NoError(t, err)
		require.Equal(t, fiber.StatusOK, resp.StatusCode)
		var page struct {
			Contacts []json.RawMessage
			Total    int
			Limit    int
		}
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&page))
		return len(page.Contacts), page.Total, page.Limit
	}

	n, total, limit := list("")
	assert.Equal(t, 50, n, "the default page holds 50 contacts")
	assert.Equal(t, 55, total)
	assert.Equal(t, 50, limit)

	n, _, limit = list("?limit=10")
	assert.Equal(t, 10, n)
	assert.Equal(t, 10, limit)

	_, _, limit = list(fmt.Sprintf("?limit=%d", maxPageLimit+1))
	assert.Equal(t, maxPageLimit, limit, "an explicit limit is capped")
}
