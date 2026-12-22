package webdav

import (
	"context"
	"net/http"
	"testing"

	"github.com/jherrma/caldav-server/internal/adapter/repository"
	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/jherrma/caldav-server/internal/domain/calendar"
	"github.com/jherrma/caldav-server/internal/domain/sharing"
	"github.com/jherrma/caldav-server/internal/domain/user"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCachedPermissionGuardsConditionalDelete (#268, finding 4): the If-Match
// check of a DELETE resolves the collection first, so the DELETE itself is
// authorised by the permission in the request's cache. It must be the share's
// own: a read-only sharee gets 403 and the object stays, a read-write one may
// delete it. Both the UUID path and the owner's legacy path are cached.
func TestCachedPermissionGuardsConditionalDelete(t *testing.T) {
	f := newQueryCountFixture(t)
	ctx := context.Background()
	owner := &user.User{UUID: "qc-owner", Email: "owner@example.com", Username: "qcowner", PasswordHash: "x", IsActive: true}
	require.NoError(t, repository.NewUserRepository(f.db).Create(ctx, owner))
	cal, _ := f.seedCalendar(t, owner, "shared-cal", 1)
	f.shareCalendar(t, cal)
	book, _ := f.seedAddressBook(t, owner, "shared-book", 1)
	f.shareAddressBook(t, book)

	for _, tc := range []struct {
		name, url, etag string
		object, share   interface{}
	}{
		{"calendar", "/dav/qcuser/calendars/" + cal.UUID + "/ev-0.ics", "etag-shared-cal-0", &calendar.CalendarObject{}, &sharing.CalendarShare{}},
		{"calendar, legacy path", "/dav/qcuser/calendars/shared-cal/ev-0.ics", "etag-shared-cal-0", &calendar.CalendarObject{}, &sharing.CalendarShare{}},
		{"address book", "/dav/qcuser/addressbooks/" + book.UUID + "/c-0.vcf", "ce-0", &addressbook.AddressObject{}, &sharing.AddressBookShare{}},
		{"address book, legacy path", "/dav/qcuser/addressbooks/shared-book/c-0.vcf", "ce-0", &addressbook.AddressObject{}, &sharing.AddressBookShare{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setPermission := func(p string) {
				require.NoError(t, f.db.Model(tc.share).Where("1 = 1").Update("permission", p).Error)
			}
			del := func(etag string) int {
				req, err := http.NewRequest("DELETE", tc.url, nil)
				require.NoError(t, err)
				req.Header.Set("Authorization", f.auth)
				req.Header.Set("If-Match", `"`+etag+`"`)
				resp, err := f.app.Test(req, davTestTimeout)
				require.NoError(t, err)
				return resp.StatusCode
			}
			live := func() int64 {
				var n int64
				require.NoError(t, f.db.Model(tc.object).Count(&n).Error)
				return n
			}

			setPermission("read")
			assert.Equal(t, http.StatusForbidden, del(tc.etag))
			assert.Equal(t, int64(1), live(), "the object is still there")

			setPermission("read-write")
			assert.Equal(t, http.StatusPreconditionFailed, del("stale"), "the If-Match check ran")
			assert.Equal(t, int64(1), live())
			assert.Equal(t, http.StatusNoContent, del(tc.etag))
			assert.Equal(t, int64(0), live())

			// The next case deletes the same object by another path.
			require.NoError(t, f.db.Unscoped().Model(tc.object).Where("1 = 1").Update("deleted_at", nil).Error)
		})
	}
}
