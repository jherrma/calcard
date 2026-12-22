package mcp

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// storeBirthday stores a contact whose vCard has the given BDAY line value.
func (e *testEnv) storeBirthday(book *addressbook.AddressBook, name, bday string) string {
	e.t.Helper()
	id := uuid.NewString()
	data := "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:" + id + "\r\nFN:" + name + "\r\nBDAY" + bday + "\r\nEND:VCARD\r\n"
	require.NoError(e.t, e.abRepo.CreateObject(e.ctx(), &addressbook.AddressObject{
		UUID: id, AddressBookID: book.ID, Path: id + ".vcf", UID: id, ETag: "e", VCardVersion: "3.0",
		VCardData: data, FormattedName: name,
	}))
	return id
}

type birthdayResult struct {
	Birthdays []struct {
		ContactID      string `json:"contact_id"`
		Name           string `json:"name"`
		AddressBookID  string `json:"address_book_id"`
		Birthday       string `json:"birthday"`
		NextOccurrence string `json:"next_occurrence"`
		Age            *int   `json:"age"`
		DaysUntil      int    `json:"days_until"`
	} `json:"birthdays"`
	Count   int    `json:"count"`
	HasMore bool   `json:"has_more"`
	Today   string `json:"today"`
	Until   string `json:"until"`
}

func (e *testEnv) birthdays(userID uint, args map[string]interface{}) birthdayResult {
	e.t.Helper()
	res := e.callRaw(userID, "list_upcoming_birthdays", args)
	require.False(e.t, res.IsError, res.Content[0].Text)
	var out birthdayResult
	require.NoError(e.t, json.Unmarshal([]byte(res.Content[0].Text), &out))
	return out
}

func TestListUpcomingBirthdays(t *testing.T) {
	e := newTestEnv(t) // today is 2026-03-04
	alice, bob, carol := e.newUser("alice@example.com"), e.newUser("bob@example.com"), e.newUser("carol@example.com")
	own := e.newAddressBook(alice.ID, "Mine")
	shared := e.newAddressBook(bob.ID, "Bob's")
	e.shareAddressBook(shared, alice.ID, "read")
	foreign := e.newAddressBook(carol.ID, "Carol's")

	e.storeBirthday(own, "John Doe", ":1994-03-12")
	e.storeBirthday(own, "No Year", ":--0310")
	e.storeBirthday(own, "Leap", ":2000-02-29") // next: 2027-02-28
	e.storeBirthday(own, "Autumn", ":1980-10-01")
	jane := e.storeBirthday(shared, "Jane Roe", ":1990-03-05")
	e.storeBirthday(foreign, "Hidden", ":1990-03-06")
	// An anniversary is not a birthday.
	id := uuid.NewString()
	require.NoError(t, e.abRepo.CreateObject(e.ctx(), &addressbook.AddressObject{UUID: id, AddressBookID: own.ID,
		Path: id + ".vcf", UID: id, ETag: "e", VCardVersion: "3.0", FormattedName: "Ann",
		VCardData: "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:" + id + "\r\nFN:Ann\r\nANNIVERSARY:2000-03-07\r\nEND:VCARD\r\n"}))

	// Default: 183 days, every readable book, sorted by days until.
	out := e.birthdays(alice.ID, map[string]interface{}{})
	assert.Equal(t, "2026-03-04", out.Today)
	assert.Equal(t, "2026-09-03", out.Until)
	var got []string
	for _, b := range out.Birthdays {
		age := "null"
		if b.Age != nil {
			age = fmt.Sprint(*b.Age)
		}
		got = append(got, fmt.Sprintf("%s %s %s %s %d", b.Name, b.Birthday, b.NextOccurrence, age, b.DaysUntil))
	}
	assert.Equal(t, []string{
		"Jane Roe 1990-03-05 2026-03-05 36 1",
		"No Year --03-10 2026-03-10 null 6",
		"John Doe 1994-03-12 2026-03-12 32 8",
	}, got)
	assert.Equal(t, jane, out.Birthdays[0].ContactID)
	assert.Equal(t, shared.UUID, out.Birthdays[0].AddressBookID)

	// days overrides the horizon (Feb 29 → Feb 28 in 2027, 361 days out).
	out = e.birthdays(alice.ID, map[string]interface{}{"days": 366})
	assert.Equal(t, 5, out.Count)
	assert.Equal(t, "Leap", out.Birthdays[4].Name)
	assert.Equal(t, "2027-02-28", out.Birthdays[4].NextOccurrence)
	assert.Equal(t, 27, *out.Birthdays[4].Age)
	out = e.birthdays(alice.ID, map[string]interface{}{"days": 1})
	assert.Equal(t, 1, out.Count)

	// limit, and the default of 50.
	out = e.birthdays(alice.ID, map[string]interface{}{"days": 366, "limit": 2})
	assert.Equal(t, 2, out.Count)
	assert.True(t, out.HasMore)
	for i := 0; i < 55; i++ {
		e.storeBirthday(own, fmt.Sprintf("Many %02d", i), ":2001-03-20")
	}
	out = e.birthdays(alice.ID, map[string]interface{}{})
	assert.Equal(t, 50, out.Count)
	assert.True(t, out.HasMore)

	// One readable book: own or shared.
	out = e.birthdays(alice.ID, map[string]interface{}{"address_book_id": shared.UUID})
	require.Equal(t, 1, out.Count)
	assert.Equal(t, "Jane Roe", out.Birthdays[0].Name)

	// Unknown, foreign or unreadable book: an error, never an empty list.
	for _, bad := range []string{foreign.UUID, uuid.NewString(), "not-a-uuid"} {
		res := e.callRaw(alice.ID, "list_upcoming_birthdays", map[string]interface{}{"address_book_id": bad})
		require.True(t, res.IsError, bad)
		assert.Equal(t, "No address book with id "+bad+" is readable by you.", res.Content[0].Text)
	}

	// Invalid days and limit.
	for _, args := range []map[string]interface{}{
		{"days": 0}, {"days": -3}, {"days": 367}, {"days": 1.5}, {"days": "30"},
		{"limit": 0}, {"limit": -1}, {"limit": 501}, {"limit": 2.5},
	} {
		res := e.callRaw(alice.ID, "list_upcoming_birthdays", args)
		assert.True(t, res.IsError, "%v must be refused: %s", args, res.Content[0].Text)
	}
}

// TestListUpcomingBirthdays_DefaultHorizonIsFixedDays: the default look-ahead
// is 183 days, not six calendar months. From Aug 31, AddDate(0, 6, 0) would be
// "Feb 31", which normalises to Mar 3 and lets a Mar 3 birthday in; 183 days
// end on Mar 2.
func TestListUpcomingBirthdays_DefaultHorizonIsFixedDays(t *testing.T) {
	e := newTestEnv(t)
	alice := e.newUser("alice@example.com")
	own := e.newAddressBook(alice.ID, "Mine")
	e.storeBirthday(own, "Edge", ":1990-03-02")
	e.storeBirthday(own, "Past", ":1990-03-03")

	call := func(now time.Time, args map[string]interface{}) birthdayResult {
		t.Helper()
		encoded, err := json.Marshal(args)
		require.NoError(t, err)
		cc := &callContext{ctx: e.ctx(), userID: alice.ID, now: now}
		res, rpcErr := e.server.tools["list_upcoming_birthdays"](cc, encoded)
		require.Nil(t, rpcErr)
		require.False(t, res.IsError, res.Content[0].Text)
		var out birthdayResult
		require.NoError(t, json.Unmarshal([]byte(res.Content[0].Text), &out))
		return out
	}

	aug31 := time.Date(2026, 8, 31, 12, 0, 0, 0, time.UTC)
	out := call(aug31, map[string]interface{}{})
	assert.Equal(t, "2026-08-31", out.Today)
	assert.Equal(t, "2027-03-02", out.Until, "183 days, not AddDate(0, 6, 0) = 2027-03-03")
	require.Equal(t, 1, out.Count)
	assert.Equal(t, "Edge", out.Birthdays[0].Name)
	assert.Equal(t, 183, out.Birthdays[0].DaysUntil)

	// days still overrides the default, up to 366.
	out = call(aug31, map[string]interface{}{"days": 184})
	assert.Equal(t, "2027-03-03", out.Until)
	assert.Equal(t, 2, out.Count)
}

// TestListUpcomingBirthdays_IncludeOtherDates (#254): include_other_dates adds
// the other contact dates, answered as "dates" in the dashboard widget's
// shape; without it (or false) the answer stays birthdays only. Read access is
// the same: shared books included, foreign ones never.
func TestListUpcomingBirthdays_IncludeOtherDates(t *testing.T) {
	e := newTestEnv(t) // today is 2026-03-04
	alice, bob, carol := e.newUser("alice@example.com"), e.newUser("bob@example.com"), e.newUser("carol@example.com")
	own := e.newAddressBook(alice.ID, "Mine")
	shared := e.newAddressBook(bob.ID, "Bob's")
	e.shareAddressBook(shared, alice.ID, "read")
	foreign := e.newAddressBook(carol.ID, "Carol's")

	store := func(book *addressbook.AddressBook, name, lines string) string {
		id := uuid.NewString()
		require.NoError(t, e.abRepo.CreateObject(e.ctx(), &addressbook.AddressObject{UUID: id, AddressBookID: book.ID,
			Path: id + ".vcf", UID: id, ETag: "e", VCardVersion: "3.0", FormattedName: name,
			VCardData: "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:" + id + "\r\nFN:" + name + "\r\n" + lines + "END:VCARD\r\n"}))
		return id
	}
	ann := store(own, "Ann", "BDAY:1990-03-20\r\nANNIVERSARY:2000-03-07\r\n")
	store(shared, "Shared", "item1.X-ABDATE:--03-10\r\nitem1.X-ABLABEL:Name day\r\n")
	store(foreign, "Hidden", "ANNIVERSARY:2000-03-08\r\n")

	type dateItem struct {
		ContactID       string `json:"contact_id"`
		Name            string `json:"name"`
		AddressBookID   string `json:"address_book_id"`
		AddressBookName string `json:"address_book_name"`
		Label           string `json:"label"`
		Kind            string `json:"kind"`
		Date            string `json:"date"`
		NextOccurrence  string `json:"next_occurrence"`
		Years           *int   `json:"years"`
		DaysUntil       int    `json:"days_until"`
	}
	var out struct {
		Dates     []dateItem      `json:"dates"`
		Birthdays json.RawMessage `json:"birthdays"`
		Count     int             `json:"count"`
		HasMore   bool            `json:"has_more"`
		Today     string          `json:"today"`
		Until     string          `json:"until"`
	}
	res := e.callRaw(alice.ID, "list_upcoming_birthdays", map[string]interface{}{"include_other_dates": true})
	require.False(t, res.IsError, res.Content[0].Text)
	require.NoError(t, json.Unmarshal([]byte(res.Content[0].Text), &out))
	assert.Nil(t, out.Birthdays, "the other-dates answer is \"dates\"")
	assert.Equal(t, "2026-03-04", out.Today)
	assert.Equal(t, "2026-09-03", out.Until)
	require.Equal(t, 3, out.Count)
	six := 26
	assert.Equal(t, dateItem{ContactID: ann, Name: "Ann", AddressBookID: own.UUID, AddressBookName: "Mine",
		Label: "Anniversary", Kind: "anniversary", Date: "2000-03-07", NextOccurrence: "2026-03-07", Years: &six, DaysUntil: 3}, out.Dates[0])
	assert.Equal(t, "Name day", out.Dates[1].Label)
	assert.Equal(t, "other", out.Dates[1].Kind)
	assert.Equal(t, shared.UUID, out.Dates[1].AddressBookID)
	assert.Nil(t, out.Dates[1].Years, "no year: no years")
	assert.Equal(t, "Birthday", out.Dates[2].Label)
	assert.Equal(t, "birthday", out.Dates[2].Kind)
	assert.Equal(t, 36, *out.Dates[2].Years)

	// The other parameters still apply.
	res = e.callRaw(alice.ID, "list_upcoming_birthdays", map[string]interface{}{
		"include_other_dates": true, "address_book_id": own.UUID, "days": 5, "limit": 1})
	require.False(t, res.IsError, res.Content[0].Text)
	require.NoError(t, json.Unmarshal([]byte(res.Content[0].Text), &out))
	require.Equal(t, 1, out.Count)
	assert.Equal(t, "Anniversary", out.Dates[0].Label)
	assert.False(t, out.HasMore, "the birthday is past the five days")
	res = e.callRaw(alice.ID, "list_upcoming_birthdays", map[string]interface{}{"include_other_dates": true, "address_book_id": foreign.UUID})
	require.True(t, res.IsError)
	assert.Equal(t, "No address book with id "+foreign.UUID+" is readable by you.", res.Content[0].Text)

	// Default and false: birthdays only, the unchanged answer.
	for _, args := range []map[string]interface{}{{}, {"include_other_dates": false}} {
		b := e.birthdays(alice.ID, args)
		require.Equal(t, 1, b.Count, "%v", args)
		assert.Equal(t, "Ann", b.Birthdays[0].Name)
		assert.Equal(t, "1990-03-20", b.Birthdays[0].Birthday)
		raw := e.callRaw(alice.ID, "list_upcoming_birthdays", args).Content[0].Text
		assert.NotContains(t, raw, `"dates"`)
		assert.NotContains(t, raw, `"label"`)
	}
	res = e.callRaw(alice.ID, "list_upcoming_birthdays", map[string]interface{}{"include_other_dates": "yes"})
	assert.True(t, res.IsError)
}
