package contact

import (
	"errors"
	"fmt"
	"slices"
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
		yearly := r.Yearly
		d := contact.ContactDate{Label: r.Label, Date: r.DateString(), Kind: string(r.Kind), Yearly: &yearly}
		if r.Reminder != "" {
			rem := r.Reminder
			d.Reminder = &rem
		}
		out = append(out, d)
	}
	return out
}

// entryKind is the kind of a new or changed entry with the (trimmed) label: the
// one it names, else the one its label means. The vCard must read back as the
// same kind, so a birthday needs the label Birthday, and the label Anniversary
// belongs to anniversaries alone; Birthday may label an "other" date.
func entryKind(d contact.ContactDate, label string) (addressbook.DateKind, error) {
	byLabel := addressbook.KindForLabel(label)
	switch kind := addressbook.DateKind(d.Kind); {
	case d.Kind == "":
		return byLabel, nil
	case !slices.Contains(addressbook.DateKinds(), d.Kind):
		return "", fmt.Errorf("kind must be one of %s", strings.Join(addressbook.DateKinds(), ", "))
	case kind == addressbook.KindBirthday && byLabel != kind:
		return "", errors.New("kind birthday needs the label Birthday")
	case kind == addressbook.KindAnniversary && byLabel != kind:
		return "", errors.New("kind anniversary needs the label Anniversary")
	case kind == addressbook.KindOther && byLabel == addressbook.KindAnniversary:
		return "", errors.New("the label Anniversary needs the kind anniversary")
	default:
		return kind, nil
	}
}

// takeStored returns the first unused stored date that d repeats — the label,
// date, yearly and reminder the API showed for it, and the kind when d sends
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
		if d.Kind != "" && d.Kind != string(s.Kind) {
			continue
		}
		same := want
		if same.Kind = s.Kind; s.IsBirthday() {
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
// a kind that fits the label (entryKind; absent, the label decides), a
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
		if out[i], repeated[i] = takeStored(d, stored, used); out[i].IsBirthday() {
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
		kind, err := entryKind(d, label)
		if err != nil {
			return nil, invalidf("dates[%d]: %s", i, err)
		}
		switch {
		case kind == addressbook.KindBirthday:
			label = addressbook.LabelBirthday
			birthdays++
		case kind == addressbook.KindAnniversary:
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
		row := addressbook.ContactDate{Kind: kind, Label: label, Month: m, Day: day, Year: year, Yearly: true}
		if d.Yearly != nil && !*d.Yearly && year != nil && kind != addressbook.KindBirthday { // a birthday is always yearly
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
