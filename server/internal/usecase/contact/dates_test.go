package contact

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/jherrma/caldav-server/internal/domain/addressbook"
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
		_, err := ToDomainDates(in, nil)
		require.Error(t, err, want)
		assert.True(t, errors.Is(err, ErrInvalidInput))
		assert.Contains(t, InvalidInputMessage(err), strings.TrimSpace(want))
	}

	rows, err := ToDomainDates([]contact.ContactDate{
		{Label: "birthday", Date: "1994-03-12"},
		{Label: "ANNIVERSARY", Date: "--06-01", Yearly: boolp(false)},
		{Label: "Wedding anniversary", Date: "2030-09-09", Yearly: boolp(false), Reminder: strp("day_before_0900")},
	}, nil)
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
	const anniversary = "item2.X-ABDATE;TYPE=pref:2015-08-01\r\nitem2.X-ABLABEL:_$!<Anniversary>!$_\r\n"
	for name, birthday := range map[string]string{
		"no birthday":                 "",
		"plain":                       "BDAY;X-APPLE-OMIT-YEAR=1604;X-CALCARD-REMINDER=none:1604-05-01\r\n",
		"grouped":                     "item1.BDAY;X-APPLE-OMIT-YEAR=1604;X-CALCARD-REMINDER=none:1604-05-01\r\n",
		"grouped, another year":       "item1.BDAY;X-APPLE-OMIT-YEAR=1980:1980-05-01\r\nitem1.X-ABLABEL:Born\r\n",
		"unreadable, then a date":     "BDAY:foo\r\nBDAY:1990-01-01\r\n",
		"the preferred one is second": "BDAY:1990-01-01\r\nBDAY;TYPE=pref:1991-01-01\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			stored := vcardWith(birthday + anniversary)
			c, err := ToContact(stored)
			require.NoError(t, err)
			c.Dates = nil // what UpdateUseCase does when the request carries no dates
			c.Notes = "edited"
			patched, err := PatchVCard(stored, c)
			require.NoError(t, err)
			assert.Contains(t, patched, "NOTE:edited")
			assert.Equal(t, dateLines(stored), dateLines(patched))
			assert.Equal(t, addressbook.ParseContactDatesFromVCard(stored), addressbook.ParseContactDatesFromVCard(patched))
		})
	}
}

// A changed birthday replaces every stored BDAY, grouped ones included, and an
// empty one removes them: no parameter of the old value may describe the new
// one (X-APPLE-OMIT-YEAR=1980 would hide the year of 1980-06-02), and no label
// stays behind without its date (#254).
func TestPatchWithAChangedBirthday(t *testing.T) {
	const other = "item2.X-ABDATE:2015-08-01\r\nitem2.X-ABLABEL:Party\r\n"
	for name, birthday := range map[string]string{
		"plain":            "BDAY;X-APPLE-OMIT-YEAR=1980:1980-05-01\r\n",
		"grouped":          "item1.BDAY;X-APPLE-OMIT-YEAR=1980:1980-05-01\r\nitem1.X-ABLABEL:Born\r\n",
		"grouped and more": "item1.BDAY:1980-05-01\r\nBDAY:foo\r\nBDAY:1990-01-01\r\n",
	} {
		for value, want := range map[string]string{"1980-06-02": "BDAY:1980-06-02\r\n", "": ""} {
			t.Run(name+" to "+value, func(t *testing.T) {
				stored := vcardWith(birthday + other)
				c, err := ToContact(stored)
				require.NoError(t, err)
				c.Dates, c.Birthday = nil, value
				patched, err := PatchVCard(stored, c)
				require.NoError(t, err)
				assert.Equal(t, dateLines(vcardWith(want+other)), dateLines(patched))
				reread, err := ToContact(patched)
				require.NoError(t, err)
				assert.Equal(t, value, reread.Birthday)
			})
		}
	}
}

func vcardWith(lines string) string {
	return "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:u\r\nFN:A\r\n" + lines + "END:VCARD\r\n"
}

// yearly is ignored on the birthday (#254): it is stored and answered as yearly,
// and a changed yearly alone changes nothing.
func TestBirthdayIgnoresYearly(t *testing.T) {
	data, err := ToVCard(&contact.Contact{UID: "u", FormattedName: "A", Dates: []contact.ContactDate{
		{Label: "Birthday", Date: "1994-03-12", Yearly: boolp(false)},
	}})
	require.NoError(t, err)
	assert.NotContains(t, data, addressbook.ParamYearly)
	read, err := ToContact(data)
	require.NoError(t, err)
	require.Len(t, read.Dates, 1)
	assert.True(t, *read.Dates[0].Yearly)

	for label, lines := range map[string]string{
		"Birthday": "BDAY;X-APPLE-OMIT-YEAR=1604:1994-03-12\r\n",
		"birthday": "item1.X-ABDATE:1994-03-12\r\nitem1.X-ABLABEL:birthday\r\n",
	} {
		stored := "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:u\r\nFN:A\r\n" + lines + "END:VCARD\r\n"
		patched, err := PatchVCard(stored, &contact.Contact{UID: "u", FormattedName: "A", Dates: []contact.ContactDate{
			{Label: label, Date: "1994-03-12", Yearly: boolp(false)},
		}})
		require.NoError(t, err)
		assert.Equal(t, dateLines(stored), dateLines(patched))
	}
}

// withoutFlag drops is_birthday, as a client that does not know it sends.
func withoutFlag(dates []contact.ContactDate) []contact.ContactDate {
	out := append([]contact.ContactDate{}, dates...)
	for i := range out {
		out[i].IsBirthday = nil
	}
	return out
}

// dateLines are the date properties and labels of a vCard, sorted.
func dateLines(vcardData string) []string {
	var out []string
	for _, l := range strings.Split(vcardData, "\r\n") {
		u := strings.ToUpper(l)
		for _, p := range []string{"BDAY", "ANNIVERSARY", "X-ABDATE", "X-ABLABEL"} {
			if strings.HasPrefix(u, p) || strings.Contains(u, "."+p) {
				out = append(out, l)
				break
			}
		}
	}
	sort.Strings(out)
	return out
}

// Whatever dates a DAV client stored, the list the API returned can be sent
// back without a refusal, with or without is_birthday, and changes no date line
// (#254).
func TestStoredDatesCanAlwaysBeSentBack(t *testing.T) {
	many := ""
	for i := 1; i <= MaxContactDates+5; i++ {
		many += fmt.Sprintf("item%d.X-ABDATE:2001-01-01\r\nitem%d.X-ABLABEL:Day %d\r\n", i, i, i)
	}
	const custom = "item1.X-ABDATE:1991-02-02\r\nitem1.X-ABLABEL:birthday\r\n"
	for name, lines := range map[string]string{
		"BDAY and a date labelled birthday": "BDAY:1990-01-01\r\n" + custom,
		"BDAY and a date labelled Birthday": "BDAY:1990-01-01\r\n" + strings.Replace(custom, "birthday", "Birthday", 1),
		"two birthdays on the same day":     "BDAY:1991-02-02\r\n" + strings.Replace(custom, "birthday", "Birthday", 1),
		"only labelled birthdays":           custom + "item2.X-ABDATE:1992-02-02\r\nitem2.X-ABLABEL:BIRTHDAY\r\n",
		"built-in labels in other forms": "ANNIVERSARY:2010-01-01\r\nitem1.X-ABDATE:2011-01-01\r\nitem1.X-ABLABEL:anniversary\r\n" +
			"item2.X-ABDATE:2012-01-01\r\nitem3.X-ABDATE:2013-01-01\r\nitem3.X-ABLABEL:other\r\n",
		"a long label":                    "item1.X-ABDATE:2010-01-01\r\nitem1.X-ABLABEL:" + strings.Repeat("x", 300) + "\r\n",
		"a long label cut at a space":     "item1.X-ABDATE:2010-01-01\r\nitem1.X-ABLABEL:" + strings.Repeat("x", 254) + " " + strings.Repeat("y", 20) + "\r\n",
		"spaces inside a built-in label":  "item1.X-ABDATE:2010-01-01\r\nitem1.X-ABLABEL:_$!< Party >!$_\r\n",
		"only spaces in a built-in label": "item1.X-ABDATE:2010-01-01\r\nitem1.X-ABLABEL:_$!<  >!$_\r\n",
		"a line break in a label":         "item1.X-ABDATE:2010-01-01\r\nitem1.X-ABLABEL:a\\nb\r\n",
		"more dates than allowed":         many,
		"settings and date forms": "BDAY;X-APPLE-OMIT-YEAR=1604;X-CALCARD-REMINDER=none:1604-05-01\r\n" +
			"item1.X-ABDATE;X-CALCARD-YEARLY=FALSE:20270102T000000Z\r\nitem1.X-ABLABEL:Party\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			stored := "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:u\r\nFN:A\r\nN:A;;;;\r\n" + lines + "END:VCARD\r\n"
			read, err := ToContact(stored)
			require.NoError(t, err)
			require.NotEmpty(t, read.Dates)
			for _, dates := range [][]contact.ContactDate{read.Dates, withoutFlag(read.Dates)} {
				_, err := ToDomainDates(dates, addressbook.ParseContactDatesFromVCard(stored))
				require.NoError(t, err)
				again := *read
				again.Dates, again.Birthday = dates, ""
				patched, err := PatchVCard(stored, &again)
				require.NoError(t, err)
				assert.Equal(t, dateLines(stored), dateLines(patched))
				reread, err := ToContact(patched)
				require.NoError(t, err)
				assert.Equal(t, read.Dates, reread.Dates)
			}
		})
	}
}

// Editing one stored date leaves the others alone, the labels included, and is
// not refused for what is already stored (#254).
func TestStoredDatesCanBeEdited(t *testing.T) {
	long := strings.Repeat("x", 150)
	stored := "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:u\r\nFN:A\r\nBDAY:1990-01-01\r\n" +
		"item1.X-ABDATE:1991-02-02\r\nitem1.X-ABLABEL:birthday\r\n" +
		"item2.X-ABDATE:1992-02-02\r\nitem2.X-ABLABEL:" + long + "\r\nEND:VCARD\r\n"
	edit := func(change func([]contact.ContactDate)) ([]string, error) {
		read, err := ToContact(stored)
		require.NoError(t, err)
		change(read.Dates)
		if _, err := ToDomainDates(read.Dates, addressbook.ParseContactDatesFromVCard(stored)); err != nil {
			return nil, err
		}
		read.Birthday = ""
		patched, err := PatchVCard(stored, read)
		require.NoError(t, err)
		reread, err := ToContact(patched)
		require.NoError(t, err)
		out := []string{}
		for _, d := range reread.Dates {
			out = append(out, fmt.Sprintf("%s %s %t", d.Label, d.Date, *d.IsBirthday))
		}
		return out, nil
	}

	got, err := edit(func(d []contact.ContactDate) { d[0].Date = "1980-01-01"; d[0].IsBirthday, d[1].IsBirthday = nil, nil })
	require.NoError(t, err, "the edited entry is the birthday, the unchanged one is not")
	assert.Equal(t, []string{"Birthday 1980-01-01 true", "birthday 1991-02-02 false", long + " 1992-02-02 false"}, got)

	got, err = edit(func(d []contact.ContactDate) { d[1].Date, d[2].Date = "1981-01-01", "1982-01-01" })
	require.NoError(t, err)
	assert.Equal(t, []string{"Birthday 1990-01-01 true", "birthday 1981-01-01 false", long + " 1982-01-01 false"}, got)

	_, err = edit(func(d []contact.ContactDate) { d[1].Date, d[1].IsBirthday = "1981-01-01", nil })
	require.ErrorIs(t, err, ErrInvalidInput, "a changed date labelled birthday next to the birthday needs is_birthday: false")
}
