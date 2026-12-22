package addressbook

import (
	"bytes"
	"strings"
	"testing"

	"github.com/emersion/go-vcard"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func intp(i int) *int { return &i }

func TestParseDateValue(t *testing.T) {
	cases := []struct {
		value, omit string
		m, d        int
		year        *int
		ok          bool
	}{
		{"1994-03-12", "", 3, 12, intp(1994), true},
		{"19940312", "", 3, 12, intp(1994), true},
		{"--03-12", "", 3, 12, nil, true},
		{"--0312", "", 3, 12, nil, true},
		{"1994-03-12T10:30:00Z", "", 3, 12, intp(1994), true},
		{"19940312T103000", "", 3, 12, intp(1994), true},
		{"1604-05-01", "", 5, 1, nil, true},
		{"1604-05-01", "1604", 5, 1, nil, true},
		{"1980-05-01", "1980", 5, 1, nil, true},
		{"0000-05-01", "", 5, 1, nil, true},
		{"1900-05-01", "", 5, 1, intp(1900), true},
		{"2000-02-29", "", 2, 29, intp(2000), true},
		{"--02-29", "", 2, 29, nil, true},
		{"2023-02-29", "", 0, 0, nil, false},
		{"2023-13-40", "", 0, 0, nil, false},
		{"2023-00-10", "", 0, 0, nil, false},
		{"foo", "", 0, 0, nil, false},
		{"", "", 0, 0, nil, false},
		{"1994-3-12", "", 0, 0, nil, false},
		{"--13-01", "", 0, 0, nil, false},
	}
	for _, c := range cases {
		m, d, y, ok := ParseDateValue(c.value, c.omit)
		assert.Equal(t, c.ok, ok, c.value)
		if !c.ok {
			continue
		}
		assert.Equal(t, c.m, m, c.value)
		assert.Equal(t, c.d, d, c.value)
		assert.Equal(t, c.year, y, c.value)
	}
}

func TestOccurrenceInFeb29(t *testing.T) {
	assert.Equal(t, "2026-02-28", OccurrenceIn(2, 29, 2026).Format("2006-01-02"))
	assert.Equal(t, "2028-02-29", OccurrenceIn(2, 29, 2028).Format("2006-01-02"))
	assert.Equal(t, "2100-02-28", OccurrenceIn(2, 29, 2100).Format("2006-01-02"))
	assert.Equal(t, "2026-03-12", OccurrenceIn(3, 12, 2026).Format("2006-01-02"))
}

func TestAgeIn(t *testing.T) {
	assert.Nil(t, AgeIn(nil, 2026))
	assert.Equal(t, 32, *AgeIn(intp(1994), 2026))
	assert.Equal(t, 126, *AgeIn(intp(1900), 2026))
	assert.Equal(t, 0, *AgeIn(intp(2026), 2026))
	assert.Nil(t, AgeIn(intp(2027), 2026))
}

func decodeCard(t *testing.T, s string) vcard.Card {
	t.Helper()
	card, err := vcard.NewDecoder(strings.NewReader(s)).Decode()
	require.NoError(t, err)
	return card
}

func TestParseContactDates(t *testing.T) {
	card := decodeCard(t, "BEGIN:VCARD\r\nVERSION:3.0\r\nFN:John Doe\r\n"+
		"BDAY;X-APPLE-OMIT-YEAR=1604:1604-05-01\r\n"+
		"ANNIVERSARY:2010-06-12\r\n"+
		"item1.X-ABDATE:2015-08-01\r\nitem1.X-ABLabel:_$!<Anniversary>!$_\r\n"+
		"item2.X-ABDATE;X-CALCARD-YEARLY=FALSE;X-CALCARD-REMINDER=day_before_0900:2027-01-02\r\nitem2.X-ABLabel:Wedding anniversary\r\n"+
		"item3.X-ABDATE:--1224\r\n"+
		"item4.X-ABDATE:not a date\r\nitem4.X-ABLabel:Broken\r\n"+
		"END:VCARD\r\n")
	dates := ParseContactDates(card)
	require.Len(t, dates, 5)
	assert.Equal(t, ContactDate{Kind: KindBirthday, Label: LabelBirthday, Month: 5, Day: 1, Yearly: true}, dates[0])
	assert.Equal(t, LabelAnniversary, dates[1].Label)
	assert.Equal(t, 2010, *dates[1].Year)
	assert.Equal(t, LabelAnniversary, dates[2].Label)
	assert.Equal(t, "Wedding anniversary", dates[3].Label)
	assert.False(t, dates[3].Yearly)
	assert.Equal(t, string(ReminderDayBefore0900), dates[3].Reminder)
	assert.Equal(t, LabelOther, dates[4].Label)
	assert.Nil(t, dates[4].Year)
}

// An X-ABLabel longer than the label column is cut to MaxLabelRunes
// characters (not bytes), so the insert cannot fail on PostgreSQL (#254).
func TestParseContactDatesTruncatesLongLabel(t *testing.T) {
	long := strings.Repeat("ä", MaxLabelRunes+40)
	card := decodeCard(t, "BEGIN:VCARD\r\nVERSION:3.0\r\nFN:John Doe\r\n"+
		"item1.X-ABDATE:2015-08-01\r\nitem1.X-ABLabel:"+long+"\r\n"+
		"item2.X-ABDATE:2016-08-01\r\nitem2.X-ABLabel:"+strings.Repeat("b", MaxLabelRunes)+"\r\n"+
		"END:VCARD\r\n")
	dates := ParseContactDates(card)
	require.Len(t, dates, 2)
	assert.Equal(t, strings.Repeat("ä", MaxLabelRunes), dates[0].Label)
	assert.Equal(t, strings.Repeat("b", MaxLabelRunes), dates[1].Label, "a label of exactly the limit is kept")
}

// The kind comes from the property (#254): only a BDAY is a birthday, an
// ANNIVERSARY or an X-ABDATE labelled Anniversary an anniversary, any other
// X-ABDATE is "other", whatever its label says.
func TestParseContactDatesKind(t *testing.T) {
	labelled := func(label string) string { return "item1.X-ABDATE:1991-02-02\r\nitem1.X-ABLabel:" + label + "\r\n" }
	for lines, want := range map[string][]string{
		"BDAY:1990-01-01\r\n":                                {"birthday Birthday"},
		"BDAY:1990-01-01\r\n" + labelled("birthday"):         {"birthday Birthday", "other birthday"},
		"BDAY:foo\r\n" + labelled("Birthday"):                {"other Birthday"},
		"BDAY:foo\r\nBDAY:1990-01-01\r\nBDAY:1991-01-01\r\n": {"birthday Birthday"},
		labelled("Birthday"):                                 {"other Birthday"},
		labelled("_$!<Birthday>!$_"):                         {"other Birthday"},
		"ANNIVERSARY:1990-01-01\r\n":                         {"anniversary Anniversary"},
		labelled("_$!<Anniversary>!$_"):                      {"anniversary Anniversary"},
		labelled("Anniversary"):                              {"anniversary Anniversary"},
		labelled("anniversary"):                              {"anniversary anniversary"},
		labelled("Wedding anniversary"):                      {"other Wedding anniversary"},
		labelled("_$!<Other>!$_"):                            {"other Other"},
		"X-ABDATE:1991-02-02\r\n":                            {"other Other"},
	} {
		got := []string{}
		for _, d := range ParseContactDates(decodeCard(t, "BEGIN:VCARD\r\nVERSION:3.0\r\nFN:X\r\n"+lines+"END:VCARD\r\n")) {
			got = append(got, string(d.Kind)+" "+d.Label)
		}
		assert.Equal(t, want, got, lines)
	}
}

// A label is shown and written back as the user wrote it, "Birthday" on a date
// that is not the birthday included (#254).
func TestCustomBirthdayLabelIsKept(t *testing.T) {
	card := decodeCard(t, "BEGIN:VCARD\r\nVERSION:3.0\r\nFN:X\r\nBDAY:1990-01-01\r\n"+
		"item1.X-ABDATE:1991-02-02\r\nitem1.X-ABLabel:Birthday\r\nEND:VCARD\r\n")
	dates := ParseContactDates(card)
	require.Len(t, dates, 2)
	assert.Equal(t, "Birthday", dates[1].Label)
	assert.Equal(t, KindOther, dates[1].Kind)

	WriteContactDates(card, dates)
	assert.Equal(t, "1990-01-01", card.Value(vcard.FieldBirthday))
	require.Len(t, card[FieldAppleLabel], 1)
	assert.Equal(t, "Birthday", card[FieldAppleLabel][0].Value)
	assert.Equal(t, dates, ParseContactDates(card))
}

// A birthday recurs every year, also when the vCard marks it a one-off; a date
// labelled "birthday" is no birthday and may be one (#254).
func TestBirthdayIsAlwaysYearly(t *testing.T) {
	for lines, want := range map[string]bool{
		"BDAY;X-CALCARD-YEARLY=FALSE:1990-01-01\r\n":                                       true,
		"item1.X-ABDATE;X-CALCARD-YEARLY=FALSE:1990-01-01\r\nitem1.X-ABLabel:birthday\r\n": false,
	} {
		dates := ParseContactDates(decodeCard(t, "BEGIN:VCARD\r\nVERSION:3.0\r\nFN:X\r\n"+lines+"END:VCARD\r\n"))
		require.Len(t, dates, 1)
		assert.Equal(t, want, dates[0].Yearly, lines)
	}
}

func TestParseContactDatesInvalidBirthday(t *testing.T) {
	for _, v := range []string{"foo", "2023-13-40", ""} {
		card := decodeCard(t, "BEGIN:VCARD\r\nVERSION:3.0\r\nFN:X\r\nBDAY:"+v+"\r\nEND:VCARD\r\n")
		assert.Empty(t, ParseContactDates(card), v)
	}
	assert.Empty(t, ParseContactDatesFromVCard("not a vcard"))
	assert.Empty(t, ParseContactDatesFromVCard(""))
}

func TestWriteContactDatesRoundTrip(t *testing.T) {
	dates := []ContactDate{
		{Kind: KindBirthday, Label: LabelBirthday, Month: 3, Day: 12, Year: intp(1994), Yearly: true, Reminder: string(ReminderNone)},
		{Kind: KindAnniversary, Label: LabelAnniversary, Month: 6, Day: 1, Yearly: true},
		{Kind: KindOther, Label: "Wedding anniversary", Month: 9, Day: 9, Year: intp(2027), Yearly: false},
		{Kind: KindOther, Label: LabelOther, Month: 2, Day: 29, Yearly: true},
	}
	for _, version := range []string{"3.0", "4.0"} {
		card := decodeCard(t, "BEGIN:VCARD\r\nVERSION:"+version+"\r\nFN:X\r\n"+
			"BDAY:2000-01-01\r\nitem7.X-ABDATE:2001-01-01\r\nitem7.X-ABLabel:Old\r\n"+
			"item8.EMAIL:a@b.c\r\nitem8.X-ABLabel:work-ish\r\nEND:VCARD\r\n")
		WriteContactDates(card, dates)
		var buf bytes.Buffer
		require.NoError(t, vcard.NewEncoder(&buf).Encode(card))
		got := ParseContactDatesFromVCard(buf.String())
		require.Len(t, got, 4, buf.String())
		assert.True(t, got[0].SameDate(dates[0]), version)
		byLabel := map[string]ContactDate{}
		for _, d := range got[1:] {
			byLabel[d.Label] = d
		}
		for _, want := range dates[1:] {
			assert.True(t, byLabel[want.Label].SameDate(want), "%s %s: %+v", version, want.Label, byLabel[want.Label])
		}
		// The old labelled date and its label are gone; the e-mail keeps its.
		assert.NotContains(t, buf.String(), "Old")
		assert.Contains(t, buf.String(), "item8.X-ABLABEL:work-ish")
		if version == "4.0" {
			assert.Contains(t, buf.String(), "ANNIVERSARY:--0601")
		} else {
			assert.Contains(t, buf.String(), "X-APPLE-OMIT-YEAR=1604")
		}
	}
}

func TestDateString(t *testing.T) {
	assert.Equal(t, "1994-03-12", ContactDate{Month: 3, Day: 12, Year: intp(1994)}.DateString())
	assert.Equal(t, "--03-12", ContactDate{Month: 3, Day: 12}.DateString())
}

func TestReminderOptionTrigger(t *testing.T) {
	d, ok := ReminderSameDay0900.TriggerOffset()
	assert.True(t, ok)
	assert.Equal(t, "9h0m0s", d.String())
	d, _ = ReminderDayBefore0900.TriggerOffset()
	assert.Equal(t, "-15h0m0s", d.String())
	_, ok = ReminderNone.TriggerOffset()
	assert.False(t, ok)
}

// SameDates guards the rewrite of the stored rows, so it must see every field
// that the parser derives.
func TestSameDates(t *testing.T) {
	base := ContactDate{Kind: KindBirthday, Label: "Birthday", Month: 3, Day: 12, Year: intp(1994), Yearly: true}
	same := base
	same.ID, same.AddressObjectID, same.Year = 7, 8, intp(1994)
	assert.True(t, SameDates([]ContactDate{base}, []ContactDate{same}), "ids do not count")
	assert.False(t, SameDates([]ContactDate{base}, nil))
	for name, change := range map[string]func(*ContactDate){
		"label":    func(d *ContactDate) { d.Label = "birthday" },
		"kind":     func(d *ContactDate) { d.Kind = KindOther },
		"month":    func(d *ContactDate) { d.Month = 4 },
		"day":      func(d *ContactDate) { d.Day = 13 },
		"year":     func(d *ContactDate) { d.Year = intp(1995) },
		"no year":  func(d *ContactDate) { d.Year = nil },
		"yearly":   func(d *ContactDate) { d.Yearly = false },
		"reminder": func(d *ContactDate) { d.Reminder = string(ReminderNone) },
	} {
		other := base
		change(&other)
		assert.False(t, SameDates([]ContactDate{base}, []ContactDate{other}), name)
	}
}
