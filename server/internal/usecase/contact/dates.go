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

// ToDomainDates validates the API's dates and converts them: a label of 1 to
// 100 characters without control characters ("birthday" and "anniversary" in
// any case are the built-in labels), a date YYYY-MM-DD, YYYYMMDD, --MM-DD or
// --MMDD that exists (Feb 29 only in a leap year or without a year), is_birthday
// true only with the label Birthday (absent, the label decides), a
// reminder from the reminder options or null, at most one birthday and at
// most MaxContactDates dates. Errors are ErrInvalidInput.
func ToDomainDates(in []contact.ContactDate) ([]addressbook.ContactDate, error) {
	if len(in) > MaxContactDates {
		return nil, invalidf("a contact can have at most %d dates", MaxContactDates)
	}
	out := make([]addressbook.ContactDate, 0, len(in))
	birthdays := 0
	for i, d := range in {
		label := strings.TrimSpace(d.Label)
		switch {
		case label == "":
			return nil, invalidf("dates[%d]: label is required", i)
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
		if d.Yearly != nil && !*d.Yearly && year != nil {
			row.Yearly = false
		}
		if d.Reminder != nil {
			r := strings.TrimSpace(*d.Reminder)
			if !addressbook.ValidReminderOption(r) {
				return nil, invalidf("dates[%d]: reminder must be one of %s", i, strings.Join(addressbook.ReminderOptions(), ", "))
			}
			row.Reminder = r
		}
		out = append(out, row)
	}
	return out, nil
}
