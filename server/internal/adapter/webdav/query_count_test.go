package webdav

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/jherrma/caldav-server/internal/adapter/repository"
	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/jherrma/caldav-server/internal/domain/calendar"
	"github.com/jherrma/caldav-server/internal/domain/sharing"
	"github.com/jherrma/caldav-server/internal/domain/user"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

// Query-count tests for #268: the number of SQL statements a DAV request runs
// must not grow with the number of objects it reports.

var queryCounterSeq atomic.Int64

// countQueries counts every SELECT (query and row callbacks) db runs from now
// on; the returned func reads the count.
func countQueries(t *testing.T, db *gorm.DB) func() int64 {
	t.Helper()
	var n atomic.Int64
	name := fmt.Sprintf("perf268:count:%d", queryCounterSeq.Add(1))
	inc := func(*gorm.DB) { n.Add(1) }
	require.NoError(t, db.Callback().Query().After("gorm:query").Register(name, inc))
	require.NoError(t, db.Callback().Row().After("gorm:row").Register(name, inc))
	return n.Load
}

type queryCountFixture struct {
	app    *fiber.App
	db     *gorm.DB
	user   *user.User
	auth   string
	counts func() int64
}

func newQueryCountFixture(t *testing.T) *queryCountFixture {
	t.Helper()
	app, db, _ := setupTestApp(t)
	t.Cleanup(func() { _ = db.Close() })
	hash, _ := bcrypt.GenerateFromPassword([]byte("password"), bcrypt.MinCost)
	u := &user.User{UUID: "qc-user", Email: "qc@example.com", Username: "qcuser", PasswordHash: string(hash), IsActive: true}
	require.NoError(t, repository.NewUserRepository(db.DB()).Create(context.Background(), u))
	return &queryCountFixture{
		app: app, db: db.DB(), user: u,
		auth:   "Basic " + base64.StdEncoding.EncodeToString([]byte("qc@example.com:password")),
		counts: countQueries(t, db.DB()),
	}
}

// do sends one DAV request and answers its status, its body and the number of
// queries it ran.
func (f *queryCountFixture) do(t *testing.T, method, path, depth, body string) (int, string, int64) {
	t.Helper()
	req, _ := http.NewRequest(method, path, bytes.NewReader([]byte(body)))
	req.Header.Set("Authorization", f.auth)
	req.Header.Set("Content-Type", "application/xml")
	if depth != "" {
		req.Header.Set("Depth", depth)
	}
	before := f.counts()
	resp, err := f.app.Test(req, davTestTimeout)
	require.NoError(t, err)
	queries := f.counts() - before
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), queries
}

func qcEvent(uid string) string {
	return "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//qc//EN\r\nBEGIN:VEVENT\r\nUID:" + uid +
		"\r\nDTSTAMP:20260101T000000Z\r\nDTSTART:20260105T100000Z\r\nDTEND:20260105T110000Z\r\nSUMMARY:qc\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
}

// seedCalendar creates a calendar at path owned by owner, with n events written
// through the repository (so the change log has a row per event).
func (f *queryCountFixture) seedCalendar(t *testing.T, owner *user.User, path string, n int) (*calendar.Calendar, string) {
	t.Helper()
	ctx := context.Background()
	repo := repository.NewCalendarRepository(f.db)
	cal := &calendar.Calendar{UUID: "uuid-" + path, UserID: owner.ID, Path: path, Name: path, Color: "#3788d8", Timezone: "UTC", SupportedComponents: calendar.ComponentSetBoth}
	require.NoError(t, repo.Create(ctx, cal))
	first := cal.SyncToken
	for i := 0; i < n; i++ {
		o := &calendar.CalendarObject{UUID: fmt.Sprintf("%s-%d", path, i), CalendarID: cal.ID, Path: fmt.Sprintf("ev-%d.ics", i), UID: fmt.Sprintf("%s-%d", path, i), ETag: fmt.Sprintf("etag-%s-%d", path, i), ICalData: qcEvent(fmt.Sprintf("%s-%d", path, i))}
		require.NoError(t, o.PopulateDenormFieldsFromICal())
		require.NoError(t, repo.CreateCalendarObject(ctx, o))
	}
	return cal, first
}

func syncBody(token string) string {
	return `<?xml version="1.0" encoding="utf-8" ?><D:sync-collection xmlns:D="DAV:"><D:sync-token>` + token +
		`</D:sync-token><D:sync-level>1</D:sync-level><D:prop><D:getetag/></D:prop></D:sync-collection>`
}

// TestSyncCollectionQueryCount (#268, finding 3): an initial and a delta
// sync-collection REPORT run the same number of queries for 5 and for 40
// objects, and still report every ETag.
func TestSyncCollectionQueryCount(t *testing.T) {
	f := newQueryCountFixture(t)

	measure := func(t *testing.T, n int) (initial, delta, cardInitial, cardDelta int64) {
		path := fmt.Sprintf("sync-%d", n)
		_, first := f.seedCalendar(t, f.user, path, n)
		_, abFirst := f.seedAddressBook(t, f.user, "ab-"+path, n)

		calURL := "/dav/qcuser/calendars/" + path + "/"
		abURL := "/dav/qcuser/addressbooks/ab-" + path + "/"
		for _, tc := range []struct {
			url, token, etagPrefix string
			out                    *int64
		}{
			{calURL, "", "etag-" + path + "-", &initial},
			{calURL, first, "etag-" + path + "-", &delta},
			{abURL, "", "ce-", &cardInitial},
			{abURL, abFirst, "ce-", &cardDelta},
		} {
			status, body, q := f.do(t, "REPORT", tc.url, "", syncBody(tc.token))
			require.Equal(t, http.StatusMultiStatus, status, body)
			var ms SyncMultiStatus
			require.NoError(t, xml.Unmarshal([]byte(body), &ms))
			require.Len(t, ms.Responses, n)
			assert.Equal(t, n, strings.Count(body, "<getetag xmlns=\"DAV:\">&#34;"+tc.etagPrefix)+strings.Count(body, "<getetag xmlns=\"DAV:\">\""+tc.etagPrefix), body)
			*tc.out = q
		}
		return
	}

	i5, d5, ci5, cd5 := measure(t, 5)
	i40, d40, ci40, cd40 := measure(t, 40)
	t.Logf("queries (5 / 40 objects): calendar initial %d/%d, delta %d/%d; address book initial %d/%d, delta %d/%d", i5, i40, d5, d40, ci5, ci40, cd5, cd40)
	assert.Equal(t, i5, i40, "calendar initial sync")
	assert.Equal(t, d5, d40, "calendar delta sync")
	assert.Equal(t, ci5, ci40, "address book initial sync")
	assert.Equal(t, cd5, cd40, "address book delta sync")
}

func multigetBody(base string, n int) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-8" ?><C:calendar-multiget xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav"><D:prop><D:getetag/><C:calendar-data/></D:prop>`)
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "<D:href>%sev-%d.ics</D:href>", base, i)
	}
	b.WriteString(`</C:calendar-multiget>`)
	return b.String()
}

func addressMultigetBody(base string, n int) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-8" ?><C:addressbook-multiget xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:carddav"><D:prop><D:getetag/><C:address-data/></D:prop>`)
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "<D:href>%sc-%d.vcf</D:href>", base, i)
	}
	b.WriteString(`</C:addressbook-multiget>`)
	return b.String()
}

// seedAddressBook creates an address book at path owned by owner, with n
// contacts written through the repository, and returns it with its first token.
func (f *queryCountFixture) seedAddressBook(t *testing.T, owner *user.User, path string, n int) (*addressbook.AddressBook, string) {
	t.Helper()
	ctx := context.Background()
	repo := repository.NewAddressBookRepository(f.db)
	ab := &addressbook.AddressBook{UUID: "uuid-" + path, UserID: owner.ID, Path: path, Name: path}
	require.NoError(t, repo.Create(ctx, ab))
	first := ab.SyncToken
	for i := 0; i < n; i++ {
		card := fmt.Sprintf("BEGIN:VCARD\r\nVERSION:3.0\r\nUID:c-%d\r\nFN:C %d\r\nEND:VCARD\r\n", i, i)
		require.NoError(t, repo.CreateObject(ctx, &addressbook.AddressObject{UUID: fmt.Sprintf("%s-c-%d", path, i), AddressBookID: ab.ID, Path: fmt.Sprintf("c-%d.vcf", i), UID: fmt.Sprintf("c-%d", i), ETag: fmt.Sprintf("ce-%d", i), VCardData: card, VCardVersion: "3.0"}))
	}
	return ab, first
}

func (f *queryCountFixture) shareCalendar(t *testing.T, cal *calendar.Calendar) {
	t.Helper()
	require.NoError(t, repository.NewCalendarShareRepository(f.db).Create(context.Background(),
		&sharing.CalendarShare{UUID: "share-" + cal.UUID, CalendarID: cal.ID, SharedWithID: f.user.ID, Permission: "read"}))
}

func (f *queryCountFixture) shareAddressBook(t *testing.T, ab *addressbook.AddressBook) {
	t.Helper()
	require.NoError(t, repository.NewAddressBookShareRepository(f.db).Create(context.Background(),
		&sharing.AddressBookShare{UUID: "share-" + ab.UUID, AddressBookID: ab.ID, SharedWithID: f.user.ID, Permission: "read"}))
}

// collectionTable matches a statement that reads a collection or share table,
// i.e. one that resolves a collection rather than loading its objects.
var collectionTable = regexp.MustCompile("(?:FROM|JOIN) [`\"]?(?:calendars|calendar_shares|address_books|addressbook_shares)\\b")

func collectionQueries(stmts []string) int {
	n := 0
	for _, s := range stmts {
		if collectionTable.MatchString(s) {
			n++
		}
	}
	return n
}

// TestMultigetResolvesCollectionOnce (#268, finding 4): a multiget resolves
// its collection once per request, owned or shared, calendar or address book,
// so 40 hrefs cost as many collection and share queries as 5.
func TestMultigetResolvesCollectionOnce(t *testing.T) {
	f := newQueryCountFixture(t)
	owner := &user.User{UUID: "qc-owner", Email: "owner@example.com", Username: "qcowner", PasswordHash: "x", IsActive: true}
	require.NoError(t, repository.NewUserRepository(f.db).Create(context.Background(), owner))
	sharedCal, _ := f.seedCalendar(t, owner, "shared-cal", 40)
	f.shareCalendar(t, sharedCal)
	f.seedCalendar(t, f.user, "own-cal", 40)
	sharedBook, _ := f.seedAddressBook(t, owner, "shared-book", 40)
	f.shareAddressBook(t, sharedBook)
	f.seedAddressBook(t, f.user, "own-book", 40)
	stmts := recordSQL(t, f.db)

	for _, tc := range []struct {
		name, base, marker string
		body               func(string, int) string
	}{
		{"shared calendar", "/dav/qcuser/calendars/" + sharedCal.UUID + "/", "BEGIN:VCALENDAR", multigetBody},
		{"own calendar", "/dav/qcuser/calendars/own-cal/", "BEGIN:VCALENDAR", multigetBody},
		{"shared address book", "/dav/qcuser/addressbooks/" + sharedBook.UUID + "/", "BEGIN:VCARD", addressMultigetBody},
		{"own address book", "/dav/qcuser/addressbooks/own-book/", "BEGIN:VCARD", addressMultigetBody},
	} {
		t.Run(tc.name, func(t *testing.T) {
			measure := func(n int) int {
				stmts()
				status, body, _ := f.do(t, "REPORT", tc.base, "", tc.body(tc.base, n))
				require.Equal(t, http.StatusMultiStatus, status, body)
				require.Equal(t, n, strings.Count(body, tc.marker), "every href is served")
				return collectionQueries(stmts())
			}
			five, forty := measure(5), measure(40)
			assert.Positive(t, five, "the collection is resolved from the database")
			assert.Equal(t, five, forty, "collection queries for 5 and for 40 hrefs")
		})
	}

	// The share is resolved per request: once revoked, the next request 404s.
	require.NoError(t, f.db.Exec("DELETE FROM calendar_shares").Error)
	// (A multiget answers each href in its own response.)
	_, body, _ := f.do(t, "REPORT", "/dav/qcuser/calendars/"+sharedCal.UUID+"/", "", multigetBody("/dav/qcuser/calendars/"+sharedCal.UUID+"/", 1))
	assert.Contains(t, body, "404")
	assert.NotContains(t, body, "BEGIN:VCALENDAR")
}
