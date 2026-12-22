package contact

import (
	"errors"
	"strings"
	"testing"

	"github.com/jherrma/caldav-server/internal/domain/contact"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func strp(s string) *string { return &s }
func boolp(b bool) *bool    { return &b }

func TestToDomainDatesValidation(t *testing.T) {
	bad := map[string][]contact.ContactDate{
		"label is required":           {{Label: " ", Date: "2000-01-01"}},
		"date must be":                {{Label: "X", Date: "2023-02-29"}},
		"date must be ":               {{Label: "X", Date: "2023-01-01T10:00:00Z"}},
		"reminder must be one of":     {{Label: "X", Date: "2000-01-01", Reminder: strp("weekly")}},
		"only one birthday":           {{Label: "Birthday", Date: "2000-01-01"}, {Label: "birthday", Date: "2001-01-01"}},
		"is_birthday needs the label": {{Label: "Geburtstag", Date: "2000-01-01", IsBirthday: boolp(true)}},
		"must not contain control":    {{Label: "a\tb", Date: "2000-01-01"}},
		"at most 100 characters":      {{Label: strings.Repeat("x", 101), Date: "2000-01-01"}},
		"dates[1]: date must be YYY":  {{Label: "A", Date: "--01-01"}, {Label: "B", Date: "foo"}},
	}
	for want, in := range bad {
		_, err := ToDomainDates(in)
		require.Error(t, err, want)
		assert.True(t, errors.Is(err, ErrInvalidInput))
		assert.Contains(t, InvalidInputMessage(err), strings.TrimSpace(want))
	}

	rows, err := ToDomainDates([]contact.ContactDate{
		{Label: "birthday", Date: "1994-03-12"},
		{Label: "ANNIVERSARY", Date: "--06-01", Yearly: boolp(false)},
		{Label: "Wedding anniversary", Date: "2030-09-09", Yearly: boolp(false), Reminder: strp("day_before_0900")},
	})
	require.NoError(t, err)
	assert.Equal(t, "Birthday", rows[0].Label)
	assert.True(t, rows[0].IsBirthday)
	assert.False(t, rows[1].IsBirthday)
	assert.Equal(t, "Anniversary", rows[1].Label)
	assert.True(t, rows[1].Yearly, "a date without a year is always yearly")
	assert.False(t, rows[2].Yearly)
	assert.Equal(t, "day_before_0900", rows[2].Reminder)
}

func TestContactDatesRESTRoundTrip(t *testing.T) {
	in := &contact.Contact{
		UID: "u1", FormattedName: "John Doe",
		Dates: []contact.ContactDate{
			{Label: "Birthday", Date: "1994-03-12"},
			{Label: "Anniversary", Date: "2010-06-01"},
			{Label: "Wedding anniversary", Date: "--09-09", Reminder: strp("same_day_0600")},
		},
	}
	data, err := ToVCard(in)
	require.NoError(t, err)
	out, err := ToContact(data)
	require.NoError(t, err)
	require.Len(t, out.Dates, 3)
	assert.Equal(t, "1994-03-12", out.Birthday)
	assert.Equal(t, contact.ContactDate{Label: "Birthday", Date: "1994-03-12", IsBirthday: boolp(true), Yearly: boolp(true)}, out.Dates[0])
	byLabel := map[string]contact.ContactDate{}
	for _, d := range out.Dates {
		byLabel[d.Label] = d
	}
	assert.Equal(t, "2010-06-01", byLabel["Anniversary"].Date)
	assert.Equal(t, "--09-09", byLabel["Wedding anniversary"].Date)
	assert.Equal(t, "same_day_0600", *byLabel["Wedding anniversary"].Reminder)

	// Sending back what was read writes the same dates.
	again, err := PatchVCard(data, out)
	require.NoError(t, err)
	reread, err := ToContact(again)
	require.NoError(t, err)
	assert.Equal(t, out.Dates, reread.Dates)
}

func TestPatchWithoutDatesKeepsForeignDateLines(t *testing.T) {
	stored := "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:u\r\nFN:A\r\n" +
		"BDAY;X-APPLE-OMIT-YEAR=1604;X-CALCARD-REMINDER=none:1604-05-01\r\n" +
		"item1.X-ABDATE;type=pref:2015-08-01\r\nitem1.X-ABLabel:_$!<Anniversary>!$_\r\nEND:VCARD\r\n"
	c, err := ToContact(stored)
	require.NoError(t, err)
	c.Dates = nil // what UpdateUseCase does when the request carries no dates
	c.Notes = "edited"
	patched, err := PatchVCard(stored, c)
	require.NoError(t, err)
	assert.Contains(t, patched, "BDAY;X-APPLE-OMIT-YEAR=1604;X-CALCARD-REMINDER=none:1604-05-01")
	assert.Contains(t, patched, "item1.X-ABDATE;TYPE=pref:2015-08-01")
	assert.Contains(t, patched, "item1.X-ABLABEL:_$!<Anniversary>!$_")
}
