package addressbook

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/emersion/go-vcard"
)

// Contact dates (#254): the dates of a contact — its birthday (vCard BDAY), an
// anniversary (ANNIVERSARY, or Apple's X-ABDATE labelled _$!<Anniversary>!$_)
// and dates with a label of their own (Apple's grouped itemN.X-ABDATE plus
// itemN.X-ABLabel) — parsed out of the vCard into the contact_dates table.
//
// The vCard is the source of truth: the rows are derived from it on every write
// (AddressBookRepository.CreateObject/UpdateObject/MoveObject), removed with the
// contact or its book, and rebuilt by the backfill data migration. Deleting
// every row and rebuilding gives the same rows. A value that does not parse is
// skipped and never fails a contact save.

// Contact date labels the server names itself. Any other label is the user's
// own text (an X-ABLabel), kept as written.
const (
	LabelBirthday    = "Birthday"
	LabelAnniversary = "Anniversary"
	// LabelOther is the label of an X-ABDATE without an X-ABLabel, and of
	// Apple's _$!<Other>!$_.
	LabelOther = "Other"
)

// DateKind says what a contact date is (column contact_dates.kind). The parser
// derives it from the vCard property (ParseContactDates) and it alone decides
// what a date means; the label is the text shown.
type DateKind string

const (
	// KindBirthday is the contact's BDAY, at most one date per contact.
	KindBirthday DateKind = "birthday"
	// KindAnniversary is an ANNIVERSARY, or an X-ABDATE labelled Anniversary.
	KindAnniversary DateKind = "anniversary"
	// KindOther is every other X-ABDATE, one labelled "Birthday" included.
	KindOther DateKind = "other"
)

// DateKinds lists every DateKind.
func DateKinds() []string {
	return []string{string(KindBirthday), string(KindAnniversary), string(KindOther)}
}

// KindForLabel is the kind an API write means when it names none: the one of
// the built-in label "Birthday" or "Anniversary" in any case, else KindOther.
func KindForLabel(label string) DateKind {
	switch label = strings.TrimSpace(label); {
	case strings.EqualFold(label, LabelBirthday):
		return KindBirthday
	case strings.EqualFold(label, LabelAnniversary):
		return KindAnniversary
	}
	return KindOther
}

// vCard property and parameter names of the contact dates.
const (
	FieldAppleDate  = "X-ABDATE"
	FieldAppleLabel = "X-ABLABEL"
	// FieldAppleCountry is the country code of the ADR in the same group.
	FieldAppleCountry = "X-ABADR"
	// ParamAppleOmitYear is Apple's marker for a date stored without a year:
	// BDAY;X-APPLE-OMIT-YEAR=1604:1604-05-01.
	ParamAppleOmitYear = "X-APPLE-OMIT-YEAR"
	// ParamYearly marks a date that is NOT yearly recurring with the value
	// FALSE. Absent (the normal case) means yearly.
	ParamYearly = "X-CALCARD-YEARLY"
	// ParamReminder is a date's own reminder, overriding the user's default
	// (one of the ReminderOption values).
	ParamReminder = "X-CALCARD-REMINDER"
)

// appleLabelPattern matches Apple's built-in labels, _$!<Anniversary>!$_.
var appleLabelPattern = regexp.MustCompile(`^_\$!<(.+)>!\$_$`)

// ReminderOption is a contact-date reminder setting: when, relative to the
// date, a reminder fires. The same values are the user preferences
// birthday_reminder and contact_date_reminder and a date's own override.
type ReminderOption string

const (
	ReminderNone          ReminderOption = "none"
	ReminderSameDay0900   ReminderOption = "same_day_0900"
	ReminderSameDay0600   ReminderOption = "same_day_0600"
	ReminderDayBefore0900 ReminderOption = "day_before_0900"
)

// ReminderOptions lists every accepted ReminderOption.
func ReminderOptions() []string {
	return []string{string(ReminderNone), string(ReminderSameDay0900), string(ReminderSameDay0600), string(ReminderDayBefore0900)}
}

// ValidReminderOption reports whether s is one of the ReminderOptions.
func ValidReminderOption(s string) bool {
	for _, o := range ReminderOptions() {
		if o == s {
			return true
		}
	}
	return false
}

// TriggerOffset is the option as a relative VALARM trigger on an all-day date:
// the offset from the date's midnight (TRIGGER:PT9H is 09:00 on the day,
// -PT15H 09:00 the day before). ok is false for none and unknown values.
func (o ReminderOption) TriggerOffset() (time.Duration, bool) {
	switch o {
	case ReminderSameDay0900:
		return 9 * time.Hour, true
	case ReminderSameDay0600:
		return 6 * time.Hour, true
	case ReminderDayBefore0900:
		return -15 * time.Hour, true
	}
	return 0, false
}

// ContactDate is one parsed date of a contact (table contact_dates). Year is
// nil when the vCard gives no year (see ParseDateValue).
type ContactDate struct {
	ID              uint   `gorm:"primaryKey"`
	AddressObjectID uint   `gorm:"index;not null"`
	AddressBookID   uint   `gorm:"not null;index:idx_contact_dates_book_md,priority:1"`
	Label           string `gorm:"size:255;not null"`
	// Kind is what the date is, one of the DateKinds; at most one row per
	// contact is the birthday.
	Kind  DateKind `gorm:"size:16;not null"`
	Month int      `gorm:"not null;index:idx_contact_dates_book_md,priority:2"`
	Day   int      `gorm:"not null;index:idx_contact_dates_book_md,priority:3"`
	Year  *int
	// Yearly is false only for a date marked X-CALCARD-YEARLY=FALSE that has
	// a year: a one-off date. A date without a year is always yearly, and so
	// is the birthday.
	// No GORM default on purpose: a default makes GORM skip a false value
	// on insert.
	Yearly bool `gorm:"not null"`
	// Reminder is the date's own reminder (a ReminderOption), "" for the
	// user's default.
	Reminder string `gorm:"size:32;not null;default:''"`
}

// TableName is contact_dates.
func (ContactDate) TableName() string { return "contact_dates" }

// IsBirthday reports whether the date is the contact's birthday.
func (d ContactDate) IsBirthday() bool { return d.Kind == KindBirthday }

// DateString renders the date as the API shows it: YYYY-MM-DD with a year,
// --MM-DD without one.
func (d ContactDate) DateString() string {
	if d.Year == nil {
		return fmt.Sprintf("--%02d-%02d", d.Month, d.Day)
	}
	return fmt.Sprintf("%04d-%02d-%02d", *d.Year, d.Month, d.Day)
}

// SameDate reports whether two rows hold the same kind, label, date and settings.
func (d ContactDate) SameDate(o ContactDate) bool {
	if d.Label != o.Label || d.Kind != o.Kind || d.Month != o.Month || d.Day != o.Day || d.Yearly != o.Yearly || d.Reminder != o.Reminder {
		return false
	}
	if (d.Year == nil) != (o.Year == nil) {
		return false
	}
	return d.Year == nil || *d.Year == *o.Year
}

// ParseDateValue parses a vCard date value into month, day and an optional
// year. Accepted: YYYY-MM-DD, YYYYMMDD, --MM-DD, --MMDD, and date-times in
// either form (YYYY-MM-DDTHH:MM:SS…, YYYYMMDDTHHMMSS…), reduced to their date.
// The year is nil for the forms without one, for 0000, for 1604 (Apple's and
// Google's placeholder for "no year") and when omitYear (the
// X-APPLE-OMIT-YEAR parameter) names the year written. 1900 is a real year. A
// month or day out of range (Feb 29 of a known non-leap year included) is not
// a date: ok is false.
func ParseDateValue(value, omitYear string) (month, day int, year *int, ok bool) {
	v := strings.TrimSpace(value)
	if i := strings.IndexAny(v, "Tt"); i >= 0 {
		v = v[:i]
	}
	var y, m, d int
	hasYear := false
	switch {
	case len(v) == 7 && strings.HasPrefix(v, "--") && v[4] == '-': // --MM-DD
		m, d, ok = atoi2(v[2:4]), atoi2(v[5:7]), digits(v[2:4]+v[5:7])
	case len(v) == 6 && strings.HasPrefix(v, "--"): // --MMDD
		m, d, ok = atoi2(v[2:4]), atoi2(v[4:6]), digits(v[2:6])
	case len(v) == 10 && v[4] == '-' && v[7] == '-': // YYYY-MM-DD
		ok = digits(v[0:4] + v[5:7] + v[8:10])
		y, m, d, hasYear = atoiN(v[0:4]), atoi2(v[5:7]), atoi2(v[8:10]), true
	case len(v) == 8 && digits(v): // YYYYMMDD
		ok = true
		y, m, d, hasYear = atoiN(v[0:4]), atoi2(v[4:6]), atoi2(v[6:8]), true
	}
	if !ok {
		return 0, 0, nil, false
	}
	if hasYear && (y == 0 || y == 1604 || strconv.Itoa(y) == strings.TrimSpace(omitYear)) {
		hasYear = false
	}
	if m < 1 || m > 12 || d < 1 {
		return 0, 0, nil, false
	}
	// Without a year Feb 29 is a valid date (it falls on Feb 28 in other
	// years); with one, the day must exist in that year.
	refYear := 2000
	if hasYear {
		refYear = y
	}
	if d > daysIn(refYear, time.Month(m)) {
		return 0, 0, nil, false
	}
	if !hasYear {
		return m, d, nil, true
	}
	yy := y
	return m, d, &yy, true
}

func digits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func atoi2(s string) int { n, _ := strconv.Atoi(s); return n }

func atoiN(s string) int { n, _ := strconv.Atoi(s); return n }

func daysIn(year int, m time.Month) int {
	return time.Date(year, m+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

// IsLeapYear reports whether year has a Feb 29.
func IsLeapYear(year int) bool { return daysIn(year, time.February) == 29 }

// OccurrenceIn is the day a yearly date falls on in year: its own month and
// day, except Feb 29, which falls on Feb 28 in a year without one (#254).
func OccurrenceIn(month, day, year int) time.Time {
	if month == 2 && day == 29 && !IsLeapYear(year) {
		day = 28
	}
	return time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
}

// AgeIn is the number of years a date with a known year completes in the
// occurrence year: occurrenceYear − year. It is nil without a year and when
// the year is later than the occurrence year (an age is never negative).
func AgeIn(year *int, occurrenceYear int) *int {
	if year == nil || *year > occurrenceYear {
		return nil
	}
	a := occurrenceYear - *year
	return &a
}

// fieldDate parses one date property with its parameters into a row (without
// ids). A birthday recurs every year, whatever X-CALCARD-YEARLY says: the
// birthday calendar has no one-off birthdays, and the widget and MCP must agree
// with it (#254). ok is false when the value is not a date (or VALUE=text).
func fieldDate(f *vcard.Field, kind DateKind, label string) (ContactDate, bool) {
	if f == nil || strings.EqualFold(f.Params.Get(vcard.ParamValue), "text") {
		return ContactDate{}, false
	}
	m, d, y, ok := ParseDateValue(f.Value, f.Params.Get(ParamAppleOmitYear))
	if !ok {
		return ContactDate{}, false
	}
	row := ContactDate{Kind: kind, Label: label, Month: m, Day: d, Year: y, Yearly: true}
	if kind != KindBirthday && y != nil && strings.EqualFold(strings.TrimSpace(f.Params.Get(ParamYearly)), "false") {
		row.Yearly = false
	}
	if r := strings.ToLower(strings.TrimSpace(f.Params.Get(ParamReminder))); ValidReminderOption(r) {
		row.Reminder = r
	}
	return row, true
}

// AppleLabelText maps an X-ABLabel value to the label the API shows:
// _$!<Anniversary>!$_ is "Anniversary", _$!<Other>!$_ "Other", any other
// Apple built-in its inner text, a custom label itself, empty "Other". The text
// carries no space at either end, wherever it stood: a label sent back over the
// API is compared trimmed (takeStored).
func AppleLabelText(v string) string {
	v = strings.TrimSpace(v)
	if m := appleLabelPattern.FindStringSubmatch(v); m != nil {
		v = strings.TrimSpace(m[1])
	}
	if v == "" {
		return LabelOther
	}
	return v
}

// groupLabel is the X-ABLabel of the group a grouped property belongs to.
func groupLabel(card vcard.Card, group string) string {
	if group == "" {
		return ""
	}
	for _, l := range card[FieldAppleLabel] {
		if strings.EqualFold(l.Group, group) {
			return l.Value
		}
	}
	return ""
}

// ParseContactDates returns the dates of card in a fixed order: the birthday
// (the first BDAY that parses), then every ANNIVERSARY, then every X-ABDATE
// with its group's X-ABLabel. Values that do not parse are skipped.
//
// Only a BDAY is the birthday (KindBirthday). An ANNIVERSARY and an X-ABDATE
// labelled "Anniversary" in any case are KindAnniversary; every other X-ABDATE is
// KindOther, one labelled "Birthday" too, with its label as written.
func ParseContactDates(card vcard.Card) []ContactDate {
	var out []ContactDate
	for _, s := range storedDates(card) {
		out = append(out, s.row)
	}
	return out
}

// storedDate is one parsed date with the property it came from.
type storedDate struct {
	field *vcard.Field
	row   ContactDate
}

// storedDates is ParseContactDates with the property of each date.
func storedDates(card vcard.Card) []storedDate {
	var out []storedDate
	for _, f := range card[vcard.FieldBirthday] {
		if row, ok := fieldDate(f, KindBirthday, LabelBirthday); ok {
			out = append(out, storedDate{f, row})
			break
		}
	}
	for _, f := range card[vcard.FieldAnniversary] {
		if row, ok := fieldDate(f, KindAnniversary, LabelAnniversary); ok {
			out = append(out, storedDate{f, row})
		}
	}
	for _, f := range card[FieldAppleDate] {
		label := AppleLabelText(groupLabel(card, f.Group))
		kind := KindOther
		if strings.EqualFold(label, LabelAnniversary) {
			kind = KindAnniversary
		}
		if row, ok := fieldDate(f, kind, truncateLabel(label)); ok {
			out = append(out, storedDate{f, row})
		}
	}
	return out
}

// MaxLabelRunes is the most characters a stored date label has: the column is
// size:255, and PostgreSQL refuses a longer value (the whole contact save would
// fail), so a longer X-ABLabel from a DAV client or an import is cut.
const MaxLabelRunes = 255

// truncateLabel cuts label to MaxLabelRunes characters, and a space the cut
// leaves at the end.
func truncateLabel(label string) string {
	if utf8.RuneCountInString(label) <= MaxLabelRunes {
		return label
	}
	return strings.TrimSpace(string([]rune(label)[:MaxLabelRunes]))
}

// ParseContactDatesFromVCard decodes vcardData and returns its dates; an
// undecodable vCard has none.
func ParseContactDatesFromVCard(vcardData string) []ContactDate {
	if strings.TrimSpace(vcardData) == "" {
		return nil
	}
	card, err := vcard.NewDecoder(strings.NewReader(vcardData)).Decode()
	if err != nil {
		return nil
	}
	return ParseContactDates(card)
}

// SameDates reports whether two lists hold the same dates in the same order.
func SameDates(a, b []ContactDate) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !a[i].SameDate(b[i]) {
			return false
		}
	}
	return true
}

// BirthdayOf returns the birthday among dates, if any.
func BirthdayOf(dates []ContactDate) (ContactDate, bool) {
	for _, d := range dates {
		if d.IsBirthday() {
			return d, true
		}
	}
	return ContactDate{}, false
}

// DatedContact is one contact date together with the contact it belongs to,
// as the birthday calendar, the dashboard widget and the MCP tool read them.
type DatedContact struct {
	ContactDate
	ContactUUID     string
	ContactUID      string
	FormattedName   string
	AddressBookUUID string
	AddressBookName string
}

// ContactDateRepository reads the derived contact_dates rows (#254). The rows
// are written by the address-book repository inside its own transactions.
type ContactDateRepository interface {
	// ListBirthdaysForUser returns the birthday rows of every live contact in
	// the address books userID can read and has not hidden from the birthday
	// calendar: their own, and those shared with them whose share does not
	// hide birthdays. contactUUID, when not empty, narrows to that contact.
	ListBirthdaysForUser(ctx context.Context, userID uint, contactUUID string) ([]DatedContact, error)

	// ListDates returns every date row (birthdays included) of the live
	// contacts of addressBookIDs whose month is in months (nil = any). An
	// empty id list matches nothing. The caller resolves which books may be
	// read; the ids are never widened.
	ListDates(ctx context.Context, addressBookIDs []uint, months []int) ([]DatedContact, error)

	// AffectedUsers returns the owners of addressBookIDs and every user they
	// are shared with, without duplicates.
	AffectedUsers(ctx context.Context, addressBookIDs []uint) ([]uint, error)

	// ListActiveUserIDs returns every live (not deleted) user account.
	ListActiveUserIDs(ctx context.Context) ([]uint, error)

	// SetBirthdaysHidden stores the reader-side "show in birthday calendar"
	// setting of the share of addressBookID with userID (hidden = not shown).
	// No share is ErrShareNotFound.
	SetBirthdaysHidden(ctx context.Context, addressBookID, userID uint, hidden bool) error

	// Rebuild re-derives the rows of one contact from its stored vCard (the
	// backfill).
	Rebuild(ctx context.Context, obj *AddressObject) error
}

// ErrShareNotFound is SetBirthdaysHidden's answer when the user has no share
// on the address book.
var ErrShareNotFound = fmt.Errorf("address book share not found")

// BirthdaySync is told, after a commit, that the inputs of users' generated
// birthday calendars may have changed (#254). Implementations log their own
// failures: a contact save never fails because a calendar could not be
// regenerated.
type BirthdaySync interface {
	// ContactChanged: the dates or the name of one contact changed, or it was
	// created, deleted or moved. addressBookIDs are the books involved (the
	// source and the target of a move).
	ContactChanged(ctx context.Context, contactUUID string, addressBookIDs ...uint)
	// UsersChanged: rebuild the whole birthday calendar of these users (a
	// share created or revoked, a book deleted, a batch of contacts imported,
	// a setting changed).
	UsersChanged(ctx context.Context, userIDs ...uint)
}
