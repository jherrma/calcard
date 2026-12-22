package contact

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/jherrma/caldav-server/internal/domain/contact"
)

// ErrInvalidInput marks a contact request the caller can correct (a 400 with
// the message). Only the contact dates use it so far (#254).
var ErrInvalidInput = errors.New("invalid contact input")

func invalidf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidInput, fmt.Sprintf(format, args...))
}

// InvalidInputMessage is the text of an ErrInvalidInput error without the
// sentinel's prefix.
func InvalidInputMessage(err error) string {
	return strings.TrimPrefix(err.Error(), ErrInvalidInput.Error()+": ")
}

// MaxContactDates caps the dates one contact may carry.
const MaxContactDates = 50

// maxDateLabelRunes caps a date label.
const maxDateLabelRunes = 100

// FromDomainDates renders parsed dates as the API shows them; nil for none.
func FromDomainDates(rows []addressbook.ContactDate) []contact.ContactDate {
	if len(rows) == 0 {
		return nil
	}
	out := make([]contact.ContactDate, 0, len(rows))
	for _, r := range rows {
		yearly, isBirthday := r.Yearly, r.IsBirthday
		d := contact.ContactDate{Label: r.Label, Date: r.DateString(), IsBirthday: &isBirthday, Yearly: &yearly}
		if r.Reminder != "" {
			rem := r.Reminder
			d.Reminder = &rem
		}
		out = append(out, d)
	}
	return out
}

// isBirthdayEntry reports whether d is meant as the birthday: what its
// is_birthday says, else its label.
func isBirthdayEntry(d contact.ContactDate) bool {
	if d.IsBirthday != nil {
		return *d.IsBirthday
	}
	return addressbook.IsBirthdayLabel(d.Label)
}

// takeStored returns the first unused stored date that d repeats — the label,
// date, yearly and reminder the API showed for it, and is_birthday when d sends
// one — and marks it used.
func takeStored(d contact.ContactDate, stored []addressbook.ContactDate, used []bool) (addressbook.ContactDate, bool) {
	m, day, year, ok := addressbook.ParseDateValue(d.Date, "")
	if !ok || strings.ContainsAny(d.Date, "Tt") {
		return addressbook.ContactDate{}, false
	}
	want := addressbook.ContactDate{Label: strings.TrimSpace(d.Label), Month: m, Day: day, Year: year,
		Yearly: d.Yearly == nil || *d.Yearly || year == nil}
	if d.Reminder != nil {
		want.Reminder = strings.TrimSpace(*d.Reminder)
	}
	for i, s := range stored {
		if d.IsBirthday != nil && *d.IsBirthday != s.IsBirthday {
			continue
		}
		same := want
		if same.IsBirthday = s.IsBirthday; s.IsBirthday {
			same.Yearly = true // yearly is ignored on a birthday
		}
		if !used[i] && s.SameDate(same) {
			used[i] = true
			return s, true
		}
	}
	return addressbook.ContactDate{}, false
}

// ToDomainDates validates the API's dates and converts them: a label of 1 to
// 100 characters without control characters ("birthday" and "anniversary" in
// any case are the built-in labels), a date YYYY-MM-DD, YYYYMMDD, --MM-DD or
// --MMDD that exists (Feb 29 only in a leap year or without a year),
// is_birthday true only with the label Birthday (absent, the label decides), a
// reminder from the reminder options or null (yearly is ignored on the birthday,
// which always recurs), at most one birthday and at
// most MaxContactDates dates. Errors are ErrInvalidInput.
//
// stored are the dates the contact has now (nil for a new one). A DAV client
// may have stored what this API would refuse, so an entry that repeats a stored
// date is that date and never refused, a label the contact already has is free
// of the label limits, and a contact with more than MaxContactDates dates may
// keep as many: what was read can be edited and sent back.
func ToDomainDates(in []contact.ContactDate, stored []addressbook.ContactDate) ([]addressbook.ContactDate, error) {
	if len(in) > max(MaxContactDates, len(stored)) {
		return nil, invalidf("a contact can have at most %d dates", MaxContactDates)
	}
	// The repeated dates first: which entry is new decides which one is the
	// birthday when two carry the label.
	used := make([]bool, len(stored))
	out := make([]addressbook.ContactDate, len(in))
	repeated := make([]bool, len(in))
	birthdays := 0
	for i, d := range in {
		if out[i], repeated[i] = takeStored(d, stored, used); out[i].IsBirthday {
			birthdays++
		}
	}
	storedLabels := map[string]bool{}
	for _, s := range stored {
		storedLabels[s.Label] = true
	}
	for i, d := range in {
		if repeated[i] {
			continue
		}
		label := strings.TrimSpace(d.Label)
		switch {
		case label == "":
			return nil, invalidf("dates[%d]: label is required", i)
		case storedLabels[label]:
		case utf8.RuneCountInString(label) > maxDateLabelRunes:
			return nil, invalidf("dates[%d]: label must be at most %d characters", i, maxDateLabelRunes)
		case strings.IndexFunc(label, unicode.IsControl) >= 0:
			return nil, invalidf("dates[%d]: label must not contain control characters", i)
		}
		isBirthday := isBirthdayEntry(d)
		switch {
		case isBirthday && !addressbook.IsBirthdayLabel(label):
			return nil, invalidf("dates[%d]: is_birthday needs the label Birthday", i)
		case isBirthday:
			label = addressbook.LabelBirthday
			birthdays++
		case strings.EqualFold(label, addressbook.LabelAnniversary):
			label = addressbook.LabelAnniversary
		case strings.EqualFold(label, addressbook.LabelOther):
			label = addressbook.LabelOther
		}
		if birthdays > 1 {
			return nil, invalidf("a contact can have only one birthday")
		}
		m, day, year, ok := addressbook.ParseDateValue(d.Date, "")
		if !ok || strings.ContainsAny(d.Date, "Tt") {
			return nil, invalidf("dates[%d]: date must be YYYY-MM-DD or --MM-DD", i)
		}
		row := addressbook.ContactDate{Label: label, IsBirthday: isBirthday, Month: m, Day: day, Year: year, Yearly: true}
		if d.Yearly != nil && !*d.Yearly && year != nil && !isBirthday { // a birthday is always yearly
			row.Yearly = false
		}
		if d.Reminder != nil {
			r := strings.TrimSpace(*d.Reminder)
			if !addressbook.ValidReminderOption(r) {
				return nil, invalidf("dates[%d]: reminder must be one of %s", i, strings.Join(addressbook.ReminderOptions(), ", "))
			}
			row.Reminder = r
		}
		out[i] = row
	}
	return out, nil
}
