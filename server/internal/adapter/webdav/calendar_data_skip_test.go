package webdav

import (
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-webdav/caldav"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestPropfindServesCalendarData(t *testing.T) {
	for body, want := range map[string]bool{
		``:        true, // empty = allprop
		`not xml`: true,
		`<?xml version="1.0"?><D:propfind xmlns:D="DAV:"><D:allprop/></D:propfind>`:                                                                true,
		`<?xml version="1.0"?><D:propfind xmlns:D="DAV:"><D:prop><D:getetag/></D:prop></D:propfind>`:                                               false,
		`<?xml version="1.0"?><D:propfind xmlns:D="DAV:"><D:prop><D:getetag/><D:getcontenttype/><D:resourcetype/></D:prop></D:propfind>`:           false,
		`<?xml version="1.0"?><D:propfind xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav"><D:prop><C:calendar-data/></D:prop></D:propfind>`: true,
		// Malformed: go-webdav answers <prop> next to <allprop>/<propname> as
		// allprop/propname, whichever comes first, so the data must be read.
		`<?xml version="1.0"?><D:propfind xmlns:D="DAV:"><D:prop><D:getetag/></D:prop><D:allprop/></D:propfind>`:  true,
		`<?xml version="1.0"?><D:propfind xmlns:D="DAV:"><D:allprop/><D:prop><D:getetag/></D:prop></D:propfind>`:  true,
		`<?xml version="1.0"?><D:propfind xmlns:D="DAV:"><D:prop><D:getetag/></D:prop><D:propname/></D:propfind>`: true,
		`<?xml version="1.0"?><D:propfind xmlns:D="DAV:"><D:propname/></D:propfind>`:                              true,
	} {
		assert.Equal(t, want, propfindServesCalendarData([]byte(body)), body)
	}
}

func TestEventQueryWindow(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)
	vevent := caldav.CompFilter{Name: "VEVENT", Start: start, End: end}
	q := func(f caldav.CompFilter) *caldav.CalendarQuery { return &caldav.CalendarQuery{CompFilter: f} }

	w := eventQueryWindow(q(caldav.CompFilter{Name: "VCALENDAR", Comps: []caldav.CompFilter{vevent}}))
	require.NotNil(t, w)
	assert.Equal(t, start, w.start)
	assert.Equal(t, end, w.end)

	open := vevent
	open.End = time.Time{}
	w = eventQueryWindow(q(caldav.CompFilter{Name: "VCALENDAR", Comps: []caldav.CompFilter{open}}))
	require.NotNil(t, w)
	assert.True(t, w.end.IsZero())

	noStart := vevent
	noStart.Start = time.Time{}
	negated := vevent
	negated.IsNotDefined = true
	for name, query := range map[string]*caldav.CalendarQuery{
		"nil":               nil,
		"no time-range":     q(caldav.CompFilter{Name: "VCALENDAR", Comps: []caldav.CompFilter{{Name: "VEVENT"}}}),
		"no start":          q(caldav.CompFilter{Name: "VCALENDAR", Comps: []caldav.CompFilter{noStart}}),
		"is-not-defined":    q(caldav.CompFilter{Name: "VCALENDAR", Comps: []caldav.CompFilter{negated}}),
		"VTODO only":        q(caldav.CompFilter{Name: "VCALENDAR", Comps: []caldav.CompFilter{{Name: "VTODO", Start: start, End: end}}}),
		"negated VCALENDAR": q(caldav.CompFilter{Name: "VCALENDAR", IsNotDefined: true, Comps: []caldav.CompFilter{vevent}}),
		"not a VCALENDAR":   q(caldav.CompFilter{Name: "VEVENT", Start: start, End: end}),
	} {
		assert.Nil(t, eventQueryWindow(query), name)
	}
}

// recordSQL records every statement db runs from now on.
func recordSQL(t *testing.T, db *gorm.DB) func() []string {
	t.Helper()
	var stmts []string
	name := "perf268:sql:" + t.Name()
	rec := func(tx *gorm.DB) { stmts = append(stmts, tx.Statement.SQL.String()) }
	require.NoError(t, db.Callback().Query().After("gorm:query").Register(name, rec))
	require.NoError(t, db.Callback().Row().After("gorm:row").Register(name, rec))
	return func() []string { out := stmts; stmts = nil; return out }
}

var objectSelect = regexp.MustCompile("^SELECT (.+?) FROM [`\"]?(?:calendar_objects|address_objects)\\b")

// objectReads returns, for each statement that reads a calendar or address
// object, the columns it selects ("*" for all of them).
func objectReads(stmts []string) [][]string {
	var out [][]string
	for _, s := range stmts {
		if m := objectSelect.FindStringSubmatch(s); m != nil {
			out = append(out, strings.Split(strings.NewReplacer("`", "", `"`, "", " ", "").Replace(m[1]), ","))
		}
	}
	return out
}

// TestPropfindWithoutCalendarDataReadsNoBodies (#268, finding 5): a Depth 1
// PROPFIND for ETags lists every object with its ETag and length without
// reading an iCalendar body; one asking for calendar-data, or allprop, still
// serves the data.
func TestPropfindWithoutCalendarDataReadsNoBodies(t *testing.T) {
	f := newQueryCountFixture(t)
	f.seedCalendar(t, f.user, "pf-cal", 12)
	stmts := recordSQL(t, f.db)
	url := "/dav/qcuser/calendars/pf-cal/"

	status, body, _ := f.do(t, "PROPFIND", url, "1",
		`<?xml version="1.0"?><D:propfind xmlns:D="DAV:"><D:prop><D:getetag/><D:getcontentlength/><D:getlastmodified/></D:prop></D:propfind>`)
	require.Equal(t, http.StatusMultiStatus, status, body)
	assert.Equal(t, 12, len(regexp.MustCompile(`etag-pf-cal-\d+`).FindAllString(body, -1)))
	assert.Len(t, regexp.MustCompile(`getcontentlength[^>]*>19[12]<`).FindAllString(body, -1), 12)
	assert.NotContains(t, body, "BEGIN:VCALENDAR")
	assert.Equal(t, [][]string{{"id", "path", "e_tag", "content_length", "updated_at", "recurrence_end_time"}}, objectReads(stmts()),
		"the listing is one read of the metadata columns, no body among them")

	status, body, _ = f.do(t, "PROPFIND", url, "1",
		`<?xml version="1.0"?><D:propfind xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav"><D:prop><D:getetag/><C:calendar-data/></D:prop></D:propfind>`)
	require.Equal(t, http.StatusMultiStatus, status, body)
	assert.Equal(t, 12, strings.Count(body, "BEGIN:VCALENDAR"))
	assert.Equal(t, [][]string{{"*"}}, objectReads(stmts()), "calendar-data needs the bodies")

	status, body, _ = f.do(t, "PROPFIND", url, "1", "")
	require.Equal(t, http.StatusMultiStatus, status, body)
	assert.Equal(t, 12, strings.Count(body, "BEGIN:VCALENDAR"), "allprop encodes calendar-data")

	// A malformed body with both <prop> and <allprop>, in either order, is
	// allprop to go-webdav: the data is read and served, never a panic on a
	// nil Data.
	for _, pf := range []string{
		`<?xml version="1.0"?><D:propfind xmlns:D="DAV:"><D:prop><D:getetag/></D:prop><D:allprop/></D:propfind>`,
		`<?xml version="1.0"?><D:propfind xmlns:D="DAV:"><D:allprop/><D:prop><D:getetag/></D:prop></D:propfind>`,
	} {
		status, body, _ = f.do(t, "PROPFIND", url, "1", pf)
		require.Equal(t, http.StatusMultiStatus, status, body)
		assert.Equal(t, 12, strings.Count(body, "BEGIN:VCALENDAR"), pf)
	}
}
