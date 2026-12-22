//go:build integration

package integration_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDAVHotPathsAtScale (#268) runs the paths the performance work changed
// over the real socket, with more objects than one import batch: a REST import
// of 250 events, an initial and a delta sync-collection (ETags equal to the
// GET ETags), an ETag-only Depth 1 PROPFIND, a VEVENT time-range
// calendar-query (exact window), a sharee's multiget, repeated Basic auth with
// one app password, and a 220-card contact import whose REST list (first page)
// marks only the card with a photo.
func TestDAVHotPathsAtScale(t *testing.T) {
	const password = "hotPathsSecret!123"
	ownerEmail, shareeEmail := "hotpaths-owner@example.test", "hotpaths-sharee@example.test"
	ownerToken, ownerUser := registerAndLoginFull(t, ownerEmail, password, "Hot Paths Owner")
	shareeToken, shareeUser := registerAndLoginFull(t, shareeEmail, password, "Hot Paths Sharee")
	_, ownerApp := createAppPassword(t, ownerToken, "hotpaths")
	_, shareeApp := createAppPassword(t, shareeToken, "hotpaths")

	_, calUUID := createCalendar(t, ownerToken, "HotPaths", "#225588")
	var cals struct {
		Calendars []struct {
			UUID string `json:"uuid"`
			Path string `json:"path"`
		} `json:"calendars"`
	}
	require.Equal(t, http.StatusOK, doJSONRaw(t, http.MethodGet, "/calendars", ownerToken, nil, &cals))
	calPath := ""
	for _, c := range cals.Calendars {
		if c.UUID == calUUID {
			calPath = c.Path
		}
	}
	require.NotEmpty(t, calPath)

	base := time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC)
	var ics strings.Builder
	ics.WriteString("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//hot//EN\r\n")
	for i := 0; i < 250; i++ {
		start := base.Add(time.Duration(i) * time.Hour)
		fmt.Fprintf(&ics, "BEGIN:VEVENT\r\nUID:hp-%d\r\nDTSTAMP:20270101T000000Z\r\nDTSTART:%s\r\nDTEND:%s\r\nSUMMARY:Hot %d\r\nEND:VEVENT\r\n",
			i, start.Format("20060102T150405Z"), start.Add(time.Hour).Format("20060102T150405Z"), i)
	}
	ics.WriteString("END:VCALENDAR\r\n")
	importCalendar(t, ownerToken, calUUID, []byte(ics.String()))

	collection := "/dav/" + ownerUser + "/calendars/" + calPath + "/"
	etagRe := regexp.MustCompile(`<href>[^<]*/(hp-\d+)\.ics</href><propstat><prop><getetag[^>]*>"([^"<]+)"`)

	var syncToken string
	t.Run("initial sync lists every event with its GET ETag", func(t *testing.T) {
		status, _, body := davCall(t, "REPORT", collection, ownerEmail, ownerApp, syncCollectionBody, depthHeader("1"))
		require.Equal(t, http.StatusMultiStatus, status, string(body))
		etags := map[string]string{}
		for _, m := range etagRe.FindAllStringSubmatch(string(body), -1) {
			etags[m[1]] = m[2]
		}
		require.Len(t, etags, 250)
		for _, uid := range []string{"hp-0", "hp-199", "hp-200", "hp-249"} {
			status, headers, _ := davCall(t, "GET", collection+uid+".ics", ownerEmail, ownerApp, "", nil)
			require.Equal(t, http.StatusOK, status)
			assert.Equal(t, `"`+etags[uid]+`"`, headers.Get("ETag"), uid)
		}
		m := regexp.MustCompile(`<sync-token>([^<]+)</sync-token>`).FindStringSubmatch(string(body))
		require.Len(t, m, 2)
		syncToken = m[1]
	})

	t.Run("delta sync after a PUT reports one change", func(t *testing.T) {
		put := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//hot//EN\r\nBEGIN:VEVENT\r\nUID:hp-7\r\nDTSTAMP:20270101T000000Z\r\nDTSTART:20270301T070000Z\r\nDTEND:20270301T080000Z\r\nSUMMARY:Changed\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
		status, headers, body := davCall(t, "PUT", collection+"hp-7.ics", ownerEmail, ownerApp, put, map[string]string{"Content-Type": "text/calendar"})
		require.Contains(t, []int{http.StatusCreated, http.StatusNoContent}, status, string(body))
		status, _, body = davCall(t, "REPORT", collection, ownerEmail, ownerApp,
			strings.Replace(syncCollectionBody, "<D:sync-token/>", "<D:sync-token>"+syncToken+"</D:sync-token>", 1), depthHeader("1"))
		require.Equal(t, http.StatusMultiStatus, status, string(body))
		assert.Equal(t, 1, strings.Count(string(body), "<href>"), string(body))
		assert.Contains(t, string(body), "hp-7.ics")
		assert.Contains(t, string(body), strings.Trim(headers.Get("ETag"), `"`))
	})

	t.Run("an ETag PROPFIND lists every event without its data", func(t *testing.T) {
		body := `<?xml version="1.0"?><D:propfind xmlns:D="DAV:"><D:prop><D:getetag/><D:getcontentlength/></D:prop></D:propfind>`
		status, _, raw := davCall(t, "PROPFIND", collection, ownerEmail, ownerApp, body, depthHeader("1"))
		require.Equal(t, http.StatusMultiStatus, status)
		assert.Equal(t, 250, strings.Count(string(raw), ".ics</href>"))
		assert.NotContains(t, string(raw), "BEGIN:VCALENDAR")
	})

	t.Run("a time-range calendar-query answers exactly its window", func(t *testing.T) {
		from, to := base.Add(100*time.Hour), base.Add(110*time.Hour)
		query := `<?xml version="1.0"?><C:calendar-query xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav"><D:prop><D:getetag/></D:prop>` +
			`<C:filter><C:comp-filter name="VCALENDAR"><C:comp-filter name="VEVENT"><C:time-range start="` + from.Format("20060102T150405Z") +
			`" end="` + to.Format("20060102T150405Z") + `"/></C:comp-filter></C:comp-filter></C:filter></C:calendar-query>`
		status, _, raw := davCall(t, "REPORT", collection, ownerEmail, ownerApp, query, depthHeader("1"))
		require.Equal(t, http.StatusMultiStatus, status, string(raw))
		got := regexp.MustCompile(`hp-(\d+)\.ics`).FindAllStringSubmatch(string(raw), -1)
		var ids []string
		for _, m := range got {
			ids = append(ids, m[1])
		}
		assert.ElementsMatch(t, []string{"100", "101", "102", "103", "104", "105", "106", "107", "108", "109"}, ids)
	})

	t.Run("a sharee's multiget serves every href", func(t *testing.T) {
		code := doJSONRaw(t, http.MethodPost, "/calendars/"+calUUID+"/shares", ownerToken,
			map[string]string{"user_identifier": shareeEmail, "permission": "read"}, nil)
		require.Equal(t, http.StatusCreated, code)
		shared := "/dav/" + shareeUser + "/calendars/" + calUUID + "/"
		var b strings.Builder
		b.WriteString(`<?xml version="1.0"?><C:calendar-multiget xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav"><D:prop><D:getetag/><C:calendar-data/></D:prop>`)
		for i := 0; i < 60; i++ {
			fmt.Fprintf(&b, "<D:href>%shp-%d.ics</D:href>", shared, i)
		}
		b.WriteString(`</C:calendar-multiget>`)
		status, _, raw := davCall(t, "REPORT", shared, shareeEmail, shareeApp, b.String(), depthHeader("1"))
		require.Equal(t, http.StatusMultiStatus, status, string(raw))
		assert.Equal(t, 60, strings.Count(string(raw), "BEGIN:VCALENDAR"))
	})

	t.Run("repeated Basic auth with one app password", func(t *testing.T) {
		for i := 0; i < 20; i++ {
			status, _, _ := davCall(t, "PROPFIND", collection, ownerEmail, ownerApp, propfindCalendarBody, depthHeader("0"))
			require.Equal(t, http.StatusMultiStatus, status)
		}
		status, _, _ := davCall(t, "PROPFIND", collection, ownerEmail, ownerApp+"x", propfindCalendarBody, depthHeader("0"))
		assert.Equal(t, http.StatusUnauthorized, status, "a cached success never answers another password")
	})

	t.Run("a contact import over one batch and the list's photo marks", func(t *testing.T) {
		_, abUUID := createAddressBook(t, ownerToken, "HotPathsBook")
		var vcf strings.Builder
		for i := 0; i < 220; i++ {
			photo := ""
			if i == 5 {
				photo = "PHOTO;ENCODING=b;TYPE=JPEG:aGVsbG8=\r\n"
			}
			fmt.Fprintf(&vcf, "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:hpc-%d\r\nFN:Hot Card %03d\r\nN:Card;Hot;;;\r\n%sEND:VCARD\r\n", i, i, photo)
		}
		importAddressBook(t, ownerToken, abUUID, []byte(vcf.String()))

		status, raw := restCall(t, http.MethodGet, "/addressbooks/"+abUUID+"/contacts?limit=500", ownerToken, nil)
		require.Equal(t, http.StatusOK, status, string(raw))
		var list struct {
			Contacts []struct {
				UID      string `json:"uid"`
				PhotoURL string `json:"photo_url"`
			}
			Total int
		}
		require.NoError(t, json.Unmarshal(raw, &list))
		assert.Equal(t, 220, list.Total)
		withPhoto := []string{}
		for _, c := range list.Contacts {
			if c.PhotoURL != "" {
				withPhoto = append(withPhoto, c.UID)
			}
		}
		assert.Equal(t, []string{"hpc-5"}, withPhoto)
	})
}
