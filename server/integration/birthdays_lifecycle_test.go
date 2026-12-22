//go:build integration

package integration_test

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The birthday calendar over every write path and every reader (#254).
// birthdays_test.go walks one contact through the feature; here the calendar
// is compared, whole, with what the contacts say after each kind of change.

// birthdayEvents lists the calendar's events as "YYYY-MM-DD title", sorted.
func birthdayEvents(t *testing.T, token, calUUID string) []string {
	t.Helper()
	var resp struct {
		Events []struct {
			Summary string    `json:"summary"`
			Start   time.Time `json:"start"`
			AllDay  bool      `json:"all_day"`
		} `json:"events"`
	}
	now := time.Now().UTC()
	path := fmt.Sprintf("/calendars/%s/events?start=%s&end=%s", calUUID,
		now.AddDate(-2, 0, 0).Format(time.RFC3339), now.AddDate(3, 0, 0).Format(time.RFC3339))
	require.Equal(t, http.StatusOK, doJSONRaw(t, http.MethodGet, path, token, nil, &resp))
	out := []string{}
	for _, e := range resp.Events {
		assert.True(t, e.AllDay, e.Summary)
		out = append(out, e.Start.UTC().Format("2006-01-02")+" "+e.Summary)
	}
	sort.Strings(out)
	return out
}

// person is a contact as the birthday calendar should show it; year 0 is an
// unknown birth year.
type person struct {
	name       string
	month, day int
	year       int
}

// wantEvents walks every day from one year back to two years ahead and writes
// down who has a birthday on it: Feb 29 on Feb 28 in a year without one, the
// age only when the birth year is known and not later.
func wantEvents(people ...person) []string {
	now := time.Now().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	from, to := today.AddDate(-1, 0, 0), today.AddDate(2, 0, 0)
	if today.Month() == time.February && today.Day() == 29 { // neither year has a Feb 29: Feb 28, not Mar 1 (#285)
		from, to = from.AddDate(0, 0, -1), to.AddDate(0, 0, -1)
	}
	out := []string{}
	for d := from; !d.After(to); d = d.AddDate(0, 0, 1) {
		lastOfFeb := d.Month() == time.February && d.AddDate(0, 0, 1).Month() == time.March
		for _, p := range people {
			if !(int(d.Month()) == p.month && d.Day() == p.day) && !(p.month == 2 && p.day == 29 && lastOfFeb) {
				continue
			}
			title := p.name
			if age := d.Year() - p.year; p.year != 0 && age == 1 {
				title += " (1 year)"
			} else if p.year != 0 && age >= 0 {
				title += fmt.Sprintf(" (%d years)", age)
			}
			out = append(out, d.Format("2006-01-02")+" "+title)
		}
	}
	sort.Strings(out)
	return out
}

func davPutCard(t *testing.T, cardURL, email, pass, uid, fn string, lines ...string) {
	t.Helper()
	status, _, body := davCall(t, http.MethodPut, cardURL, email, pass, ics(append(append([]string{
		"BEGIN:VCARD", "VERSION:3.0", "UID:" + uid, "FN:" + fn, "N:" + fn + ";;;;"}, lines...), "END:VCARD")...),
		map[string]string{"Content-Type": "text/vcard"})
	require.Containsf(t, []int{http.StatusCreated, http.StatusNoContent}, status, "PUT %s: %s", cardURL, body)
}

// TestBirthdayFormsFromCardDAV: every BDAY form a client writes, on the dates
// and with the titles of the issue. What is no date makes no event, and the
// contact is stored all the same.
func TestBirthdayFormsFromCardDAV(t *testing.T) {
	email := "bday-forms@example.test"
	token := registerAndLogin(t, email, "BirthdayPass!123", "Forms")
	abUUID, abPath := createAddressBookWithPath(t, token, "Forms")
	davUser, davPass := createAppPassword(t, token, "forms")
	cal := birthdayCalendarOf(t, token)
	thisYear := time.Now().UTC().Year()

	forms := []struct {
		bday string
		want *person // nil: no event
	}{
		{"BDAY:1994-03-12", &person{"Extended", 3, 12, 1994}},
		{"BDAY:19940312", &person{"Basic", 3, 12, 1994}},
		{"BDAY:1994-03-12T10:30:00Z", &person{"Date-time", 3, 12, 1994}},
		{"BDAY;VALUE=date:1900-05-01", &person{"Really 1900", 5, 1, 1900}},
		{"BDAY;X-APPLE-OMIT-YEAR=1604:1604-05-01", &person{"Apple no year", 5, 1, 0}},
		{"BDAY;X-APPLE-OMIT-YEAR=1980:1980-05-01", &person{"Other omitted year", 5, 1, 0}},
		{"BDAY:1604-05-01", &person{"Plain 1604", 5, 1, 0}},
		{"BDAY:0000-05-01", &person{"Year 0000", 5, 1, 0}},
		{"BDAY:--0501", &person{"Basic no year", 5, 1, 0}},
		{"BDAY:--05-01", &person{"Extended no year", 5, 1, 0}},
		{"BDAY:2000-02-29", &person{"Leapling", 2, 29, 2000}},
		{"BDAY:--0229", &person{"Leapling no year", 2, 29, 0}},
		{fmt.Sprintf("BDAY:%d-07-01", thisYear), &person{"Newborn", 7, 1, thisYear}},
		{"BDAY:foo", nil},
		{"BDAY:2023-13-40", nil},
		{"BDAY:2023-02-29", nil},
		{"BDAY:", nil},
		{"ANNIVERSARY:2010-06-12", nil},
		{"item1.X-ABDATE:1990-05-01\r\nitem1.X-ABLABEL:Birthday", nil}, // only BDAY is the birthday
	}
	var people []person
	for i, f := range forms {
		uid, name := fmt.Sprintf("form-%d", i), "No birthday "+uintStr(uint(i))
		if f.want != nil {
			name = f.want.name
			people = append(people, *f.want)
		}
		davPutCard(t, davURL(davUser, "addressbooks", abPath, uid+".vcf"), email, davPass, uid, name, f.bday)
	}
	assert.Equal(t, len(forms), contactCount(t, token, abUUID), "every contact is stored")
	assert.Equal(t, wantEvents(people...), birthdayEvents(t, token, cal.UUID))
}

// TestBirthdayCalendarFollowsEveryWrite: a contact written, renamed, edited,
// moved or deleted over any interface is at once right in the calendar of the
// owner and of every reader of its book, and a CalDAV client learns it from a
// sync-collection REPORT.
func TestBirthdayCalendarFollowsEveryWrite(t *testing.T) {
	const pw = "BirthdayPass!123"
	ownerEmail, readerEmail, writerEmail := "bday-write-owner@example.test", "bday-write-reader@example.test", "bday-write-writer@example.test"
	owner := registerAndLogin(t, ownerEmail, pw, "Write Owner")
	reader := registerAndLogin(t, readerEmail, pw, "Write Reader")
	writer := registerAndLogin(t, writerEmail, pw, "Write Writer")
	sharedUUID, sharedPath := createAddressBookWithPath(t, owner, "Shared")
	_, privateUUID := createAddressBook(t, owner, "Private")
	shareAddressBook(t, owner, sharedUUID, readerEmail, "read")
	shareAddressBook(t, owner, sharedUUID, writerEmail, "read-write")
	davUser, davPass := createAppPassword(t, owner, "write-dav")
	readerDAV, readerPass := createAppPassword(t, reader, "write-reader-dav")

	calendars := map[string]string{}
	for name, token := range map[string]string{"owner": owner, "reader": reader, "writer": writer} {
		calendars[name] = birthdayCalendarOf(t, token).UUID
	}
	// check compares the three calendars: everything for the owner, the shared
	// book for the two others.
	check := func(step string, shared []person, private ...person) {
		t.Helper()
		assert.Equal(t, wantEvents(append(append([]person{}, shared...), private...)...), birthdayEvents(t, owner, calendars["owner"]), "%s: owner", step)
		assert.Equal(t, wantEvents(shared...), birthdayEvents(t, reader, calendars["reader"]), "%s: reader", step)
		assert.Equal(t, wantEvents(shared...), birthdayEvents(t, writer, calendars["writer"]), "%s: read-write reader", step)
	}
	check("empty", nil)

	readerCollection := davURL(readerDAV, "calendars", birthdayCalendarOf(t, reader).Path) + "/"
	syncToken := initialSyncToken(t, readerCollection, readerEmail, readerPass)
	// synced is what the reader's DAV client is told since the last call:
	// object name -> removed.
	synced := func() map[string]bool {
		t.Helper()
		var changes map[string]bool
		changes, syncToken = syncChanges(t, readerCollection, readerEmail, readerPass, syncToken)
		return changes
	}

	// CardDAV.
	cardURL := davURL(davUser, "addressbooks", sharedPath, "carla.vcf")
	davPutCard(t, cardURL, ownerEmail, davPass, "carla", "Carla", "BDAY:1990-04-10")
	check("CardDAV create", []person{{"Carla", 4, 10, 1990}})
	created := synced()
	require.Len(t, created, len(wantEvents(person{"Carla", 4, 10, 1990})), "%v", created)
	for name, removed := range created {
		assert.True(t, strings.HasPrefix(name, "birthday-"), name)
		assert.False(t, removed, name)
	}
	davPutCard(t, cardURL, ownerEmail, davPass, "carla", "Carla Renamed", "BDAY:1990-04-10")
	check("CardDAV rename", []person{{"Carla Renamed", 4, 10, 1990}})
	assert.Equal(t, created, synced(), "a rename changes the same events")
	davPutCard(t, cardURL, ownerEmail, davPass, "carla", "Carla Renamed", "BDAY:--0820", "NOTE:x")
	check("CardDAV other date", []person{{"Carla Renamed", 8, 20, 0}})
	synced() // so the removal below is all there is to report
	davPutCard(t, cardURL, ownerEmail, davPass, "carla", "Carla Renamed", "NOTE:x")
	check("CardDAV birthday removed", nil)
	gone := synced()
	assert.NotEmpty(t, gone)
	for name, removed := range gone {
		assert.True(t, removed, "%s is reported as removed", name)
	}
	davPutCard(t, cardURL, ownerEmail, davPass, "carla", "Carla", "BDAY:1990-04-10")
	status, _, _ := davCall(t, http.MethodDelete, cardURL, ownerEmail, davPass, "", nil)
	require.Equal(t, http.StatusNoContent, status)
	check("CardDAV delete", nil)

	// Import, by the reader with write access, then again with replace.
	card := func(bday string) []byte {
		return []byte(ics("BEGIN:VCARD", "VERSION:3.0", "UID:ines", "FN:Ines", "BDAY:"+bday, "END:VCARD"))
	}
	require.Equal(t, 1, importContacts(t, writer, sharedUUID, "skip", card("1985-01-31")).Imported)
	check("import", []person{{"Ines", 1, 31, 1985}})
	importContacts(t, writer, sharedUUID, "replace", card("1986-01-30"))
	ines := person{"Ines", 1, 30, 1986}
	check("import, replacing", []person{ines})

	// MCP.
	mcp := mcpToken(t, owner, "bday-write")
	out := mustMCPTool(t, mcp, "create_contact", map[string]any{"address_book_id": sharedUUID, "first_name": "Mona",
		"dates": []map[string]any{{"label": "Birthday", "date": "2000-02-29"}}})
	monaID := out["contact"].(map[string]any)["id"].(string)
	check("MCP create", []person{ines, {"Mona", 2, 29, 2000}})
	mustMCPTool(t, mcp, "update_contact", map[string]any{"contact_id": monaID,
		"dates": []map[string]any{{"label": "Birthday", "date": "--03-01"}}})
	mona := person{"Mona", 3, 1, 0}
	check("MCP update", []person{ines, mona})

	// REST: a move out of the shared book leaves the readers' calendars, a
	// move back returns.
	move := func(from, to string) {
		t.Helper()
		status, body := restCall(t, http.MethodPost, "/addressbooks/"+from+"/contacts/"+monaID+"/move", owner,
			map[string]string{"target_addressbook_id": to})
		require.Equalf(t, http.StatusOK, status, "%s", body)
	}
	move(sharedUUID, privateUUID)
	check("move to a private book", []person{ines}, mona)
	move(privateUUID, sharedUUID)
	check("move back", []person{ines, mona})

	status, body := restCall(t, http.MethodPatch, "/addressbooks/"+sharedUUID+"/contacts/"+monaID, owner, map[string]any{"birthday": ""})
	require.Equalf(t, http.StatusOK, status, "%s", body)
	check("REST birthday cleared", []person{ines})
	status, body = restCall(t, http.MethodPatch, "/addressbooks/"+sharedUUID+"/contacts/"+monaID, owner, map[string]any{"birthday": "1999-12-31"})
	require.Equalf(t, http.StatusOK, status, "%s", body)
	check("REST birthday set", []person{ines, {"Mona", 12, 31, 1999}})
	mustMCPTool(t, mcp, "delete_contact", map[string]any{"contact_id": monaID})
	check("MCP delete", []person{ines})

	// The whole book.
	createContactJSON(t, owner, privateUUID, map[string]any{"formatted_name": "Pia", "birthday": "1970-10-10"})
	check("before the book goes", []person{ines}, person{"Pia", 10, 10, 1970})
	status, body = restCall(t, http.MethodDelete, "/addressbooks/"+sharedUUID, owner, map[string]string{"confirmation": "DELETE"})
	require.Equalf(t, http.StatusNoContent, status, "%s", body)
	check("book deleted", nil, person{"Pia", 10, 10, 1970})
}

// TestBirthdayCalendarRefusesEveryWrite: the interfaces a client could change
// the generated calendar through that TestBirthdayCalendar does not cover. The
// event is byte for byte the same afterwards, and nothing got in or out.
func TestBirthdayCalendarRefusesEveryWrite(t *testing.T) {
	email := "bday-refuse@example.test"
	token, username := registerAndLoginFull(t, email, "BirthdayPass!123", "Refuse")
	_, abUUID := createAddressBook(t, token, "Friends")
	contactID := createContactJSON(t, token, abUUID, map[string]any{"formatted_name": "John Doe", "birthday": "1994-03-12"})
	cal := birthdayCalendarOf(t, token)
	davUser, davPass := createAppPassword(t, token, "refuse-dav")
	collection := davURL(davUser, "calendars", cal.Path) + "/"
	uid := fmt.Sprintf("birthday-%s-%d", contactID, time.Now().UTC().Year())
	object := collection + uid + ".ics"
	stored, etag := davGet(t, object, email, davPass)
	eventID := nearEventID(t, token, cal.UUID, uid+"@calcard")
	events := birthdayEvents(t, token, cal.UUID)

	// CalDAV: overwriting the event, also with its ETag.
	status, _, _ := davCall(t, http.MethodPut, object, email, davPass, strings.Replace(stored, "John Doe", "Hacked", -1),
		map[string]string{"Content-Type": icsContentType, "If-Match": etag})
	assert.Equal(t, http.StatusForbidden, status, "DAV PUT over an event")

	// MCP: update and delete of an event, delete of the calendar.
	mcp := mcpToken(t, token, "refuse")
	for tool, args := range map[string]map[string]any{
		"update_event":    {"event_id": eventID, "title": "Hacked"},
		"delete_event":    {"event_id": eventID},
		"delete_calendar": {"calendar_id": cal.UUID, "confirmation": "DELETE"},
	} {
		out, isErr := mcpTool(t, mcp, tool, args)
		assert.True(t, isErr, "%s: %v", tool, out)
		assert.NotContains(t, out["message"], "Unknown argument", tool)
	}

	// REST: moving the event out, another one in.
	tomorrow := icsStamp(time.Now().AddDate(0, 0, 1))
	personal, personalUUID := eventCollection(t, token, username)
	davPut(t, personal+"mine.ics", email, davPass, vcalendar(vevent("mine", "DTSTART:"+tomorrow+"\r\n", "SUMMARY:Mine\r\n")))
	mineID := nearEventID(t, token, personalUUID, "mine")
	status, _ = restCall(t, http.MethodPost, "/calendars/"+cal.UUID+"/events/"+eventID+"/move", token, map[string]string{"target_calendar_id": personalUUID})
	assert.Equal(t, http.StatusForbidden, status, "move out")
	status, _ = restCall(t, http.MethodPost, "/calendars/"+personalUUID+"/events/"+mineID+"/move", token, map[string]string{"target_calendar_id": cal.UUID})
	assert.Equal(t, http.StatusForbidden, status, "move in")

	// Import and widening.
	status, body := rawCall(t, http.MethodPost, baseURL+"/api/v1/calendars/"+cal.UUID+"/import", token,
		[]byte(vcalendar(vevent("imported", "DTSTART:"+tomorrow+"\r\n", "SUMMARY:In\r\n"))), map[string]string{"Content-Type": icsContentType})
	assert.Equalf(t, http.StatusBadRequest, status, "import: %s", body)
	assert.Contains(t, errorMessage(body), "generated from your contacts")
	status, body = restCall(t, http.MethodPatch, "/calendars/"+cal.UUID, token, map[string]any{"kind": "both"})
	assert.Equalf(t, http.StatusConflict, status, "widening: %s", body)

	after, afterETag := davGet(t, object, email, davPass)
	assert.Equal(t, stored, after)
	assert.Equal(t, etag, afterETag)
	assert.Equal(t, events, birthdayEvents(t, token, cal.UUID))
	assert.Equal(t, mineID, nearEventID(t, token, personalUUID, "mine"), "still in its calendar")
}

// nearEventID finds an event's id by its UID within a year of today.
func nearEventID(t *testing.T, token, calUUID, uid string) string {
	t.Helper()
	var resp struct {
		Events []struct {
			ID  string `json:"id"`
			UID string `json:"uid"`
		} `json:"events"`
	}
	now := time.Now().UTC()
	require.Equal(t, http.StatusOK, doJSONRaw(t, http.MethodGet, fmt.Sprintf("/calendars/%s/events?start=%s&end=%s", calUUID,
		now.AddDate(-1, 0, 0).Format(time.RFC3339), now.AddDate(1, 0, 0).Format(time.RFC3339)), token, nil, &resp))
	for _, e := range resp.Events {
		if e.UID == uid {
			return e.ID
		}
	}
	require.Failf(t, "event not found", "%s in %+v", uid, resp.Events)
	return ""
}

// TestBirthdayToggleAndRevokeReachTheFeed: the reader's setting and a revoked
// share take a book out of the reader's public feed too, and the setting is
// each reader's own.
func TestBirthdayToggleAndRevokeReachTheFeed(t *testing.T) {
	const pw = "BirthdayPass!123"
	firstEmail, secondEmail := "bday-feed-first@example.test", "bday-feed-second@example.test"
	owner := registerAndLogin(t, "bday-feed-owner@example.test", pw, "Feed Owner")
	first := registerAndLogin(t, firstEmail, pw, "First Reader")
	second := registerAndLogin(t, secondEmail, pw, "Second Reader")
	outsider := registerAndLogin(t, "bday-feed-outsider@example.test", pw, "Outsider")
	_, shared := createAddressBook(t, owner, "Shared")
	createContactJSON(t, owner, shared, map[string]any{"formatted_name": "Shared, Sue; Jr.", "birthday": "1994-03-12"})
	_, own := createAddressBook(t, first, "Own")
	createContactJSON(t, first, own, map[string]any{"formatted_name": "Own Olaf", "birthday": "1990-06-01"})
	shareID := shareAddressBook(t, owner, shared, firstEmail, "read")
	shareAddressBook(t, owner, shared, secondEmail, "read")

	firstCal, secondCal := birthdayCalendarOf(t, first), birthdayCalendarOf(t, second)
	var public struct {
		Token *string `json:"token"`
	}
	require.Equal(t, http.StatusOK, doJSONRaw(t, http.MethodPost, "/calendars/"+firstCal.UUID+"/public", first,
		map[string]bool{"enabled": true}, &public))
	require.NotNil(t, public.Token)
	feed := func() string {
		t.Helper()
		status, _, body := rawGet(t, baseURL+"/public/calendar/"+*public.Token+".ics")
		require.Equal(t, http.StatusOK, status)
		return string(body)
	}
	show := func(shown bool) {
		t.Helper()
		status, body := restCall(t, http.MethodPut, "/addressbooks/"+shared+"/birthday-calendar", first,
			map[string]any{"show_in_birthday_calendar": shown})
		require.Equalf(t, http.StatusOK, status, "%s", body)
	}
	sue, olaf := person{"Shared, Sue; Jr.", 3, 12, 1994}, person{"Own Olaf", 6, 1, 1990}
	const sueLine = `SUMMARY:Shared\, Sue\; Jr. (`

	assert.Equal(t, wantEvents(sue, olaf), birthdayEvents(t, first, firstCal.UUID))
	assert.Contains(t, feed(), sueLine, "the name is escaped once")
	assert.Equal(t, 6, strings.Count(feed(), "BEGIN:VEVENT")-extraEvents(sue, olaf))

	show(false)
	assert.Equal(t, wantEvents(olaf), birthdayEvents(t, first, firstCal.UUID))
	assert.NotContains(t, feed(), "Sue")
	assert.Contains(t, feed(), "SUMMARY:Own Olaf (")
	assert.Equal(t, wantEvents(sue), birthdayEvents(t, second, secondCal.UUID), "the other reader keeps the book")

	// A contact written while the book is hidden stays out.
	createContactJSON(t, owner, shared, map[string]any{"formatted_name": "Shared Late", "birthday": "2001-09-09"})
	assert.Equal(t, wantEvents(olaf), birthdayEvents(t, first, firstCal.UUID))
	late := person{"Shared Late", 9, 9, 2001}
	assert.Equal(t, wantEvents(sue, late), birthdayEvents(t, second, secondCal.UUID))

	show(true)
	assert.Equal(t, wantEvents(sue, late, olaf), birthdayEvents(t, first, firstCal.UUID))
	assert.Contains(t, feed(), sueLine)

	status, _ := restCall(t, http.MethodDelete, "/addressbooks/"+shared+"/shares/"+shareID, owner, nil)
	require.Equal(t, http.StatusNoContent, status)
	assert.Equal(t, wantEvents(olaf), birthdayEvents(t, first, firstCal.UUID))
	assert.NotContains(t, feed(), "Shared", "a revoked book leaves the feed at once")
	assert.Equal(t, wantEvents(sue, late), birthdayEvents(t, second, secondCal.UUID))

	// Whoever the book was never shared with sees none of it anywhere.
	assert.Empty(t, birthdayEvents(t, outsider, birthdayCalendarOf(t, outsider).UUID))
	var widget struct {
		Count int `json:"count"`
	}
	require.Equal(t, http.StatusOK, doJSONRaw(t, http.MethodGet, "/contact-dates/upcoming?days=366", outsider, nil, &widget))
	assert.Zero(t, widget.Count)
	out := mustMCPTool(t, mcpToken(t, outsider, "outsider"), "list_upcoming_birthdays", map[string]any{"days": 366})
	assert.EqualValues(t, 0, out["count"])
}

// extraEvents is how many events the people have beyond three each: a birthday
// that is today falls on both ends of the window.
func extraEvents(people ...person) int { return len(wantEvents(people...)) - 3*len(people) }

// TestStoredContactDatesOverTheWire: a card with a BDAY and further dates a
// phone labelled "birthday" shows one birthday everywhere, keeps the labels as
// written, and its dates can be sent back as they were read without changing a
// date line of the card.
func TestStoredContactDatesOverTheWire(t *testing.T) {
	email := "bday-stored@example.test"
	token := registerAndLogin(t, email, "BirthdayPass!123", "Stored")
	abUUID, abPath := createAddressBookWithPath(t, token, "Phone")
	davUser, davPass := createAppPassword(t, token, "stored-dav")
	cardURL := davURL(davUser, "addressbooks", abPath, "twice.vcf")
	davPutCard(t, cardURL, email, davPass, "twice", "Twice",
		"BDAY;X-CALCARD-YEARLY=FALSE:1990-05-05",
		"item1.X-ABDATE:1991-06-06", "item1.X-ABLABEL:birthday",
		"item2.X-ABDATE;X-CALCARD-REMINDER=none:20100707", "item2.X-ABLABEL:_$!<Anniversary>!$_",
		"item3.X-ABDATE:1604-08-08", "item3.X-ABLABEL:Name day \u00e4")

	id := contactIDByName(t, token, abUUID, "Twice")
	contactURL := "/addressbooks/" + abUUID + "/contacts/" + id
	type date struct {
		Label    string  `json:"label"`
		Date     string  `json:"date"`
		Kind     string  `json:"kind"`
		Yearly   bool    `json:"yearly"`
		Reminder *string `json:"reminder"`
	}
	read := func() []date {
		t.Helper()
		var c struct {
			Dates []date `json:"dates"`
		}
		require.Equal(t, http.StatusOK, doJSONRaw(t, http.MethodGet, contactURL, token, nil, &c))
		return c.Dates
	}
	none := "none"
	dates := read()
	assert.Equal(t, []date{
		{Label: "Birthday", Date: "1990-05-05", Kind: "birthday", Yearly: true}, // always yearly
		{Label: "birthday", Date: "1991-06-06", Kind: "other", Yearly: true},
		{Label: "Anniversary", Date: "2010-07-07", Kind: "anniversary", Yearly: true, Reminder: &none},
		{Label: "Name day \u00e4", Date: "--08-08", Kind: "other", Yearly: true},
	}, dates)
	cal := birthdayCalendarOf(t, token)
	assert.Equal(t, wantEvents(person{"Twice", 5, 5, 1990}), birthdayEvents(t, token, cal.UUID), "one birthday")

	dateLines := func() []string {
		t.Helper()
		card, _ := davGet(t, cardURL, email, davPass)
		out := []string{}
		for _, l := range strings.Split(card, "\r\n") {
			if strings.HasPrefix(l, "BDAY") || strings.HasPrefix(l, "item") {
				out = append(out, l)
			}
		}
		sort.Strings(out)
		return out
	}
	stored := dateLines()
	require.Len(t, stored, 7, "%v", stored)

	status, body := restCall(t, http.MethodPatch, contactURL, token, map[string]any{"notes": "edited", "dates": dates})
	require.Equalf(t, http.StatusOK, status, "%s", body)
	assert.Equal(t, dates, read())
	assert.Equal(t, stored, dateLines(), "no date line changed")

	// The same over MCP, from a client that does not know kind: the
	// second date labelled "birthday" is still the stored one, not a refusal.
	unflagged := []map[string]any{}
	for _, d := range dates {
		unflagged = append(unflagged, map[string]any{"label": d.Label, "date": d.Date, "yearly": d.Yearly, "reminder": d.Reminder})
	}
	mustMCPTool(t, mcpToken(t, token, "stored"), "update_contact", map[string]any{"contact_id": id, "notes": "again", "dates": unflagged})
	assert.Equal(t, stored, dateLines())

	// An edit of one date leaves the others alone.
	dates[1].Date = "1991-06-09"
	status, body = restCall(t, http.MethodPatch, contactURL, token, map[string]any{"dates": dates})
	require.Equalf(t, http.StatusOK, status, "%s", body)
	assert.ElementsMatch(t, dates, read())
	assert.Equal(t, wantEvents(person{"Twice", 5, 5, 1990}), birthdayEvents(t, token, cal.UUID))
}

// TestChangedBirthdayKeepsItsReminder: a birthday's own reminder follows the
// birthday when the plain birthday field (what the web form sends) changes it,
// over REST and MCP, and the generated events of the new date carry it.
func TestChangedBirthdayKeepsItsReminder(t *testing.T) {
	email := "bday-reminder@example.test"
	token := registerAndLogin(t, email, "BirthdayPass!123", "Reminder")
	_, abUUID := createAddressBook(t, token, "Book")
	davUser, davPass := createAppPassword(t, token, "reminder-dav")
	id := createContactJSON(t, token, abUUID, map[string]any{"formatted_name": "Rita", "birthday": "1990-05-05"})
	contactURL := "/addressbooks/" + abUUID + "/contacts/" + id
	patch := func(body map[string]any) {
		t.Helper()
		status, answer := restCall(t, http.MethodPatch, contactURL, token, body)
		require.Equalf(t, http.StatusOK, status, "%s", answer)
	}
	cal := birthdayCalendarOf(t, token)
	year := time.Now().UTC().Year()
	// event is this year's event: its DTSTART line and its VALARM block (whose text
	// has the age, so the birth year stays the same below).
	event := func() (string, string) {
		t.Helper()
		status, _, body := davCall(t, http.MethodGet,
			davURL(davUser, "calendars", cal.Path, fmt.Sprintf("birthday-%s-%d.ics", id, year)), email, davPass, "", nil)
		require.Equalf(t, http.StatusOK, status, "%s", body)
		ics := string(body)
		_, rest, ok := strings.Cut(ics, "BEGIN:VALARM\r\n")
		require.Truef(t, ok, "no VALARM in %s", ics)
		alarm, _, _ := strings.Cut(rest, "END:VALARM")
		_, start, _ := strings.Cut(ics, "DTSTART")
		start, _, _ = strings.Cut(start, "\r\n")
		return start, alarm
	}
	_, byDefault := event()
	require.Contains(t, byDefault, "TRIGGER:PT9H")

	patch(map[string]any{"dates": []map[string]any{{"label": "Birthday", "date": "1990-05-05", "reminder": "day_before_0900"}}})
	start, alarm := event()
	require.Equal(t, fmt.Sprintf(";VALUE=DATE:%d0505", year), start)
	require.Contains(t, alarm, "TRIGGER:-PT15H")

	patch(map[string]any{"birthday": "1990-06-07"})
	start, moved := event()
	assert.Equal(t, fmt.Sprintf(";VALUE=DATE:%d0607", year), start)
	assert.Equal(t, alarm, moved)
	assert.Equal(t, wantEvents(person{"Rita", 6, 7, 1990}), birthdayEvents(t, token, cal.UUID))

	mustMCPTool(t, mcpToken(t, token, "reminder"), "update_contact", map[string]any{"contact_id": id, "birthday": "1990-08-09"})
	start, moved = event()
	assert.Equal(t, fmt.Sprintf(";VALUE=DATE:%d0809", year), start)
	assert.Equal(t, alarm, moved)

	// Cleared, the reminder goes with the birthday.
	patch(map[string]any{"birthday": ""})
	assert.Empty(t, birthdayEvents(t, token, cal.UUID))
	patch(map[string]any{"birthday": "1990-05-05"})
	_, alarm = event()
	assert.Equal(t, byDefault, alarm)
}

// contactIDByName finds a contact's UUID in a book by its formatted name.
func contactIDByName(t *testing.T, token, abUUID, name string) string {
	t.Helper()
	var resp struct {
		Contacts []struct {
			ID            string `json:"id"`
			FormattedName string `json:"formatted_name"`
		} `json:"Contacts"`
	}
	require.Equal(t, http.StatusOK, doJSONRaw(t, http.MethodGet, "/addressbooks/"+abUUID+"/contacts", token, nil, &resp))
	for _, c := range resp.Contacts {
		if c.FormattedName == name {
			return c.ID
		}
	}
	require.Failf(t, "contact not found", "%q in %+v", name, resp.Contacts)
	return ""
}
