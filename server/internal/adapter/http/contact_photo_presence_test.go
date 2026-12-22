package http

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/jherrma/caldav-server/internal/adapter/repository"
	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/jherrma/caldav-server/internal/infrastructure/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// TestContactListingsReadNoPhotoBlobs (#268, finding 8): the contact list,
// the contact search and the contacts group of the global search answer a
// photo_url for a contact with a photo while reading only the ids of the photo
// table, never the photo itself.
func TestContactListingsReadNoPhotoBlobs(t *testing.T) {
	check := func(t *testing.T, app *fiber.App, db database.Database, ab *addressbook.AddressBook, token, url string) {
		t.Helper()
		t.Cleanup(func() { _ = db.Close() })
		require.NoError(t, repository.NewAddressBookRepository(db.DB()).CreateObject(context.Background(), &addressbook.AddressObject{
			UUID: "pictured", AddressBookID: ab.ID, UID: "pictured", Path: "pictured.vcf", ETag: "e", VCardVersion: "3.0", FormattedName: "Pictured",
			VCardData: "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:pictured\r\nFN:Pictured\r\nPHOTO;ENCODING=b;TYPE=JPEG:aGVsbG8=\r\nEND:VCARD\r\n",
		}))
		var photoReads []string
		require.NoError(t, db.DB().Callback().Query().After("gorm:query").Register("perf268:photos", func(tx *gorm.DB) {
			if sql := tx.Statement.SQL.String(); strings.Contains(sql, "contact_photos") {
				photoReads = append(photoReads, sql)
			}
		}))

		req, _ := http.NewRequest("GET", url, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := app.Test(req)
		require.NoError(t, err)
		body, _ := io.ReadAll(resp.Body)
		require.Equal(t, fiber.StatusOK, resp.StatusCode, string(body))
		assert.Contains(t, string(body), "/api/v1/addressbooks/"+ab.UUID+"/contacts/pictured/photo")
		require.Len(t, photoReads, 1)
		assert.True(t, strings.HasPrefix(photoReads[0], "SELECT `address_object_id` FROM `contact_photos`"), photoReads[0])
	}

	t.Run("contact list", func(t *testing.T) {
		app, db, _, ab, token := setupContactHandlerTest(t)
		check(t, app, db, ab, token, "/api/v1/addressbooks/"+ab.UUID+"/contacts")
	})
	t.Run("contact search", func(t *testing.T) {
		f := setupContactSearchTest(t)
		check(t, f.app, f.db, f.ownBook, f.token, "/api/v1/contacts/search?q=Pictured")
	})
	t.Run("global search", func(t *testing.T) {
		f := setupSearchHandlerTest(t)
		check(t, f.app, f.db, f.ownBook, f.token, "/api/v1/search?q=Pictured")
	})
}
