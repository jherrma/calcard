package mcp

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// contactDatesOf decodes the "dates" of a contact view: the REST shape.
func contactDatesOf(t *testing.T, contact interface{}) []map[string]interface{} {
	t.Helper()
	raw, err := json.Marshal(contact.(map[string]interface{})["dates"])
	require.NoError(t, err)
	var out []map[string]interface{}
	require.NoError(t, json.Unmarshal(raw, &out))
	return out
}

// TestContactToolsDates (#254): create_contact and update_contact take the
// contact's dates with the REST semantics, and every contact output carries
// them in the REST shape.
func TestContactToolsDates(t *testing.T) {
	e := newTestEnv(t)
	alice := e.newUser("alice@example.com")
	ab := e.newAddressBook(alice.ID, "Personal")

	created, isErr := e.call(alice.ID, "create_contact", map[string]interface{}{
		"address_book_id": ab.UUID,
		"first_name":      "Jane",
		"last_name":       "Smith",
		"dates": []map[string]interface{}{
			{"label": "birthday", "date": "1990-05-17"},
			{"label": "Wedding anniversary", "date": "2015-06-20", "reminder": "day_before_0900"},
			{"label": "Anniversary", "date": "--01-01"},
			{"label": "Graduation", "date": "2012-07-01", "yearly": false},
		},
	})
	require.False(t, isErr, "create_contact: %v", created)
	contact := created["contact"].(map[string]interface{})
	id := contact["id"].(string)
	assert.Equal(t, "1990-05-17", contact["birthday"], "a Birthday entry is the birthday")
	want := []map[string]interface{}{
		{"label": "Birthday", "date": "1990-05-17", "kind": "birthday", "yearly": true, "reminder": nil},
		{"label": "Wedding anniversary", "date": "2015-06-20", "kind": "other", "yearly": true, "reminder": "day_before_0900"},
		{"label": "Anniversary", "date": "--01-01", "kind": "anniversary", "yearly": true, "reminder": nil},
		{"label": "Graduation", "date": "2012-07-01", "kind": "other", "yearly": false, "reminder": nil},
	}
	assert.Equal(t, want, contactDatesOf(t, contact))

	// Every output that returns a contact carries the dates.
	listed, isErr := e.call(alice.ID, "get_contacts", map[string]interface{}{"address_book_id": ab.UUID})
	require.False(t, isErr)
	assert.Equal(t, want, contactDatesOf(t, listed["contacts"].([]interface{})[0]))
	found, isErr := e.call(alice.ID, "search_contacts", map[string]interface{}{"query": "Jane"})
	require.False(t, isErr)
	assert.Equal(t, want, contactDatesOf(t, found["matches"].([]interface{})[0].(map[string]interface{})["contact"]))
	assert.Equal(t, want, contactDatesOf(t, readResourceJSON(t, e, alice.ID, "contacts://"+id)))

	// Absent dates: an edit of another field leaves them untouched.
	updated, isErr := e.call(alice.ID, "update_contact", map[string]interface{}{"contact_id": id, "notes": "hi"})
	require.False(t, isErr, "%v", updated)
	assert.Equal(t, want, contactDatesOf(t, updated["contact"]))
	// null is absent too, as on REST.
	updated, isErr = e.call(alice.ID, "update_contact", map[string]interface{}{"contact_id": id, "dates": nil})
	require.False(t, isErr, "%v", updated)
	assert.Equal(t, want, contactDatesOf(t, updated["contact"]))

	// An array is the desired set: without a Birthday entry the birthday goes.
	updated, isErr = e.call(alice.ID, "update_contact", map[string]interface{}{
		"contact_id": id,
		"dates":      []map[string]interface{}{{"label": "Anniversary", "date": "2015-06-20", "reminder": "none"}},
	})
	require.False(t, isErr, "%v", updated)
	assert.Equal(t, []map[string]interface{}{
		{"label": "Anniversary", "date": "2015-06-20", "kind": "anniversary", "yearly": true, "reminder": "none"},
	}, contactDatesOf(t, updated["contact"]))
	assert.Nil(t, updated["contact"].(map[string]interface{})["birthday"])

	// A Birthday entry wins over birthday.
	updated, isErr = e.call(alice.ID, "update_contact", map[string]interface{}{
		"contact_id": id,
		"birthday":   "1980-01-01",
		"dates":      []map[string]interface{}{{"label": "Birthday", "date": "--03-04"}},
	})
	require.False(t, isErr, "%v", updated)
	assert.Equal(t, []map[string]interface{}{
		{"label": "Birthday", "date": "--03-04", "kind": "birthday", "yearly": true, "reminder": nil},
	}, contactDatesOf(t, updated["contact"]))
	assert.Equal(t, "--03-04", updated["contact"].(map[string]interface{})["birthday"], "no placeholder year (#315)")

	// [] removes every date.
	updated, isErr = e.call(alice.ID, "update_contact", map[string]interface{}{"contact_id": id, "dates": []interface{}{}})
	require.False(t, isErr, "%v", updated)
	_, has := updated["contact"].(map[string]interface{})["dates"]
	assert.False(t, has, "no dates: the key is left out, as on REST")
	assert.Nil(t, updated["contact"].(map[string]interface{})["birthday"])
}

// TestContactToolsDatesValidation: invalid dates are refused with the REST
// message and nothing is written, on create and on update.
func TestContactToolsDatesValidation(t *testing.T) {
	e := newTestEnv(t)
	alice := e.newUser("alice@example.com")
	ab := e.newAddressBook(alice.ID, "Personal")
	created, isErr := e.call(alice.ID, "create_contact", map[string]interface{}{"address_book_id": ab.UUID, "first_name": "Jane"})
	require.False(t, isErr)
	id := created["contact"].(map[string]interface{})["id"].(string)

	tooMany := make([]map[string]interface{}, 51)
	for i := range tooMany {
		tooMany[i] = map[string]interface{}{"label": fmt.Sprintf("L%d", i), "date": "2000-01-01"}
	}
	cases := []struct {
		dates interface{}
		want  string
	}{
		{tooMany, "a contact can have at most 50 dates"},
		{[]map[string]interface{}{{"label": " ", "date": "2000-01-01"}}, "dates[0]: label is required"},
		{[]map[string]interface{}{{"label": strings.Repeat("x", 101), "date": "2000-01-01"}}, "dates[0]: label must be at most 100 characters"},
		{[]map[string]interface{}{{"label": "a\nb", "date": "2000-01-01"}}, "dates[0]: label must not contain control characters"},
		{[]map[string]interface{}{{"label": "Birthday", "date": "2000-01-01"}, {"label": "BIRTHDAY", "date": "2001-01-01"}}, "a contact can have only one birthday"},
		{[]map[string]interface{}{{"label": "X", "date": "2000-01-01", "kind": "party"}}, "dates[0]: kind must be one of birthday, anniversary, other"},
		{[]map[string]interface{}{{"label": "X", "date": "2000-01-01", "kind": "birthday"}}, "dates[0]: kind birthday needs the label Birthday"},
		{[]map[string]interface{}{{"label": "X", "date": "2023-02-29"}}, "dates[0]: date must be YYYY-MM-DD or --MM-DD"},
		{[]map[string]interface{}{{"label": "X", "date": "2000-01-01T10:00:00"}}, "dates[0]: date must be YYYY-MM-DD or --MM-DD"},
		{[]map[string]interface{}{{"label": "X", "date": "2000-01-01", "reminder": "hourly"}}, "dates[0]: reminder must be one of none, same_day_0900, same_day_0600, day_before_0900"},
	}
	before := e.dbSnapshot()
	for _, c := range cases {
		res := e.callRaw(alice.ID, "create_contact", map[string]interface{}{"address_book_id": ab.UUID, "first_name": "Bad", "dates": c.dates})
		require.True(t, res.IsError, "create must refuse %v", c.dates)
		assert.Equal(t, c.want, res.Content[0].Text)

		res = e.callRaw(alice.ID, "update_contact", map[string]interface{}{"contact_id": id, "dates": c.dates})
		require.True(t, res.IsError, "update must refuse %v", c.dates)
		assert.Equal(t, c.want, res.Content[0].Text)
	}
	assert.Equal(t, before, e.dbSnapshot(), "a refused request writes nothing")

	// A wrongly typed or unknown entry field is refused before anything runs.
	for _, bad := range []interface{}{"2000-01-01", []interface{}{map[string]interface{}{"label": "X", "date": "2000-01-01", "colour": "red"}}} {
		res := e.callRaw(alice.ID, "update_contact", map[string]interface{}{"contact_id": id, "dates": bad})
		assert.True(t, res.IsError, "%v", bad)
	}
	assert.Equal(t, before, e.dbSnapshot())
}

// TestContactToolsDatesAccess: dates follow the contact routes' access rules.
// A reader sees them; only a writer changes them.
func TestContactToolsDatesAccess(t *testing.T) {
	e := newTestEnv(t)
	alice, bob, carol := e.newUser("alice@example.com"), e.newUser("bob@example.com"), e.newUser("carol@example.com")
	book := e.newAddressBook(bob.ID, "Bob's")
	e.shareAddressBook(book, alice.ID, "read")
	created, isErr := e.call(bob.ID, "create_contact", map[string]interface{}{
		"address_book_id": book.UUID, "first_name": "Jane",
		"dates": []map[string]interface{}{{"label": "Anniversary", "date": "2015-06-20"}},
	})
	require.False(t, isErr)
	id := created["contact"].(map[string]interface{})["id"].(string)

	// The reader sees the dates.
	listed, isErr := e.call(alice.ID, "get_contacts", map[string]interface{}{"address_book_id": book.UUID})
	require.False(t, isErr)
	assert.Len(t, contactDatesOf(t, listed["contacts"].([]interface{})[0]), 1)

	before := e.dbSnapshot()
	dates := []map[string]interface{}{{"label": "Birthday", "date": "1990-01-01"}}
	res := e.callRaw(alice.ID, "update_contact", map[string]interface{}{"contact_id": id, "dates": dates})
	require.True(t, res.IsError)
	assert.Equal(t, "You have read-only access to the address book holding that contact.", res.Content[0].Text)
	res = e.callRaw(alice.ID, "create_contact", map[string]interface{}{"address_book_id": book.UUID, "first_name": "X", "dates": dates})
	require.True(t, res.IsError)
	assert.Equal(t, "You have read-only access to that address book, so contacts cannot be created in it.", res.Content[0].Text)
	// An outsider is told the contact does not exist, even with invalid
	// dates: access is checked before the dates.
	res = e.callRaw(carol.ID, "update_contact", map[string]interface{}{"contact_id": id,
		"dates": []map[string]interface{}{{"label": "", "date": "x"}}})
	require.True(t, res.IsError)
	assert.Equal(t, "No contact with id "+id+" is readable by you.", res.Content[0].Text)
	assert.Equal(t, before, e.dbSnapshot())

	// A read-write share may change them.
	e.shareAddressBook(book, carol.ID, "read-write")
	updated, isErr := e.call(carol.ID, "update_contact", map[string]interface{}{"contact_id": id, "dates": dates})
	require.False(t, isErr, "%v", updated)
	assert.Equal(t, "1990-01-01", updated["contact"].(map[string]interface{})["birthday"])
}

// A contact a DAV client gave more than 50 dates may keep as many, so only
// create_contact advertises the limit (#254): a client that validates against
// the schema could not send the list back otherwise.
func TestContactToolsDatesLimitInSchema(t *testing.T) {
	e := newTestEnv(t)
	alice := e.newUser("alice@example.com")
	resp := e.rpc(alice.ID, MethodToolsList, nil)
	require.Nil(t, resp.Error)
	limits := map[string]interface{}{}
	for _, tool := range resp.Result.(toolsListResult).Tools {
		if tool.Name != "create_contact" && tool.Name != "update_contact" {
			continue
		}
		var schema struct {
			Properties map[string]map[string]interface{} `json:"properties"`
		}
		require.NoError(t, json.Unmarshal(tool.InputSchema, &schema))
		require.Contains(t, schema.Properties, "dates")
		limits[tool.Name] = schema.Properties["dates"]["maxItems"]
	}
	assert.Equal(t, map[string]interface{}{"create_contact": 50.0, "update_contact": nil}, limits)
}

// TestContactToolsStoredDatesGoBack: the dates of a contact a DAV client wrote
// with a BDAY and a date labelled "birthday" can be sent back as they were
// returned (#254).
func TestContactToolsStoredDatesGoBack(t *testing.T) {
	e := newTestEnv(t)
	alice := e.newUser("alice@example.com")
	id := e.storeBirthday(e.newAddressBook(alice.ID, "Personal"), "Jane",
		":1990-01-01\r\nitem1.X-ABDATE:1991-02-02\r\nitem1.X-ABLabel:birthday")
	want := []map[string]interface{}{
		{"label": "Birthday", "date": "1990-01-01", "kind": "birthday", "yearly": true, "reminder": nil},
		{"label": "birthday", "date": "1991-02-02", "kind": "other", "yearly": true, "reminder": nil},
	}
	read := contactDatesOf(t, readResourceJSON(t, e, alice.ID, "contacts://"+id))
	require.Equal(t, want, read)

	updated, isErr := e.call(alice.ID, "update_contact", map[string]interface{}{"contact_id": id, "dates": read})
	require.False(t, isErr, "%v", updated)
	assert.Equal(t, want, contactDatesOf(t, updated["contact"]))

	for _, d := range read {
		delete(d, "kind")
	}
	updated, isErr = e.call(alice.ID, "update_contact", map[string]interface{}{"contact_id": id, "dates": read})
	require.False(t, isErr, "without kind: %v", updated)
	assert.Equal(t, want, contactDatesOf(t, updated["contact"]))
}
