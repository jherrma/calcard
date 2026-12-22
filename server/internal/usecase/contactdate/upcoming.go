// Package contactdate answers "whose date is coming up?" over the parsed
// contact dates (#254): the dashboard widget (GET /api/v1/contact-dates/upcoming)
// and the MCP tool list_upcoming_birthdays.
package contactdate

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	addressbookuc "github.com/jherrma/caldav-server/internal/usecase/addressbook"
)

// ErrAddressBookNotFound: the address_book_id names no book the caller can
// read (unknown, foreign or unreadable: one answer, never an empty list).
var ErrAddressBookNotFound = errors.New("address book not found")

// MaxLimit caps one answer.
const MaxLimit = 500

// ZoneSource gives the user's time zone (the timezone preference); ok false
// means none, so UTC. ownerzone.Resolver satisfies it.
type ZoneSource interface {
	One(ctx context.Context, userID uint) (*time.Location, bool, error)
}

// UpcomingInput asks for the dates in [today, Until] of the caller's readable
// address books.
type UpcomingInput struct {
	UserID uint
	// AddressBookUUID, when set, narrows to that one readable book.
	AddressBookUUID string
	// Now is the clock; today is its date in the user's time zone.
	Now time.Time
	// Horizon gives the last day included from today (today itself is day 0).
	Horizon func(today time.Time) time.Time
	// BirthdaysOnly leaves out every date but the birthdays.
	BirthdaysOnly bool
	// Limit caps the answer (<= 0 or over MaxLimit: MaxLimit).
	Limit int
}

// UpcomingDate is one date's next occurrence.
type UpcomingDate struct {
	ContactID       string
	Name            string
	AddressBookID   string
	AddressBookName string
	Label           string
	Kind            addressbook.DateKind
	// Date is the stored date, YYYY-MM-DD or --MM-DD.
	Date string
	// Next is the next occurrence (a date, UTC midnight), today included.
	// Feb 29 falls on Feb 28 in a year without one.
	Next time.Time
	// Years is the age turned (a birthday) or the years completed (another
	// date) on Next; nil without a known year, for a year after Next, and
	// for a one-off date.
	Years     *int
	DaysUntil int
}

// UpcomingOutput is the answer: the dates sorted by days until, then name,
// then label, and the window that was searched.
type UpcomingOutput struct {
	Dates     []UpcomingDate
	Today     time.Time
	Until     time.Time
	Truncated bool
}

// UpcomingUseCase lists upcoming contact dates.
type UpcomingUseCase struct {
	books *addressbookuc.ListUseCase
	dates addressbook.ContactDateRepository
	zones ZoneSource
}

// NewUpcomingUseCase builds the use case. books resolves the readable address
// books (owned and shared), as contact search does; zones may be nil (UTC).
func NewUpcomingUseCase(books *addressbookuc.ListUseCase, dates addressbook.ContactDateRepository, zones ZoneSource) *UpcomingUseCase {
	return &UpcomingUseCase{books: books, dates: dates, zones: zones}
}

// Execute answers the upcoming dates.
func (uc *UpcomingUseCase) Execute(ctx context.Context, in UpcomingInput) (*UpcomingOutput, error) {
	loc := time.UTC
	if uc.zones != nil {
		if l, ok, err := uc.zones.One(ctx, in.UserID); err != nil {
			return nil, fmt.Errorf("load time zone: %w", err)
		} else if ok && l != nil {
			loc = l
		}
	}
	local := in.Now.In(loc)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
	until := today.AddDate(0, 0, 30)
	if in.Horizon != nil {
		until = in.Horizon(today)
	}
	limit := in.Limit
	if limit <= 0 || limit > MaxLimit {
		limit = MaxLimit
	}
	out := &UpcomingOutput{Dates: []UpcomingDate{}, Today: today, Until: until}

	readable, err := uc.books.Execute(ctx, in.UserID)
	if err != nil {
		return nil, fmt.Errorf("list address books: %w", err)
	}
	var ids []uint
	for _, b := range readable {
		if in.AddressBookUUID == "" || b.UUID == in.AddressBookUUID {
			ids = append(ids, b.ID)
		}
	}
	if in.AddressBookUUID != "" && len(ids) == 0 {
		return nil, ErrAddressBookNotFound
	}
	if len(ids) == 0 || until.Before(today) {
		return out, nil
	}

	rows, err := uc.dates.ListDates(ctx, ids, monthsBetween(today, until))
	if err != nil {
		return nil, fmt.Errorf("list contact dates: %w", err)
	}
	for _, r := range rows {
		if in.BirthdaysOnly && !r.IsBirthday() {
			continue
		}
		next, ok := NextOccurrence(r.ContactDate, today)
		if !ok || next.After(until) {
			continue
		}
		d := UpcomingDate{
			ContactID: r.ContactUUID, Name: r.FormattedName, AddressBookID: r.AddressBookUUID,
			AddressBookName: r.AddressBookName, Label: r.Label, Kind: r.Kind,
			Date: r.DateString(), Next: next, DaysUntil: int(next.Sub(today).Hours() / 24),
		}
		if r.Yearly || r.Year == nil {
			d.Years = addressbook.AgeIn(r.Year, next.Year())
		}
		out.Dates = append(out.Dates, d)
	}
	sort.SliceStable(out.Dates, func(i, j int) bool {
		a, b := out.Dates[i], out.Dates[j]
		if a.DaysUntil != b.DaysUntil {
			return a.DaysUntil < b.DaysUntil
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		if a.Label != b.Label {
			return a.Label < b.Label
		}
		return a.ContactID < b.ContactID
	})
	if len(out.Dates) > limit {
		out.Dates = out.Dates[:limit]
		out.Truncated = true
	}
	return out, nil
}

// NextOccurrence is the first day on or after today a date falls on: this
// year's or next year's for a yearly date (Feb 29 on Feb 28 in other years),
// the date itself for a one-off date with a year (ok false once past).
func NextOccurrence(d addressbook.ContactDate, today time.Time) (time.Time, bool) {
	if !d.Yearly && d.Year != nil {
		// A one-off date with a year exists in that year (Feb 29 included).
		day := addressbook.OccurrenceIn(d.Month, d.Day, *d.Year)
		return day, !day.Before(today)
	}
	day := addressbook.OccurrenceIn(d.Month, d.Day, today.Year())
	if day.Before(today) {
		day = addressbook.OccurrenceIn(d.Month, d.Day, today.Year()+1)
	}
	return day, true
}

// monthsBetween lists the months [from, until] touches, nil when that is all
// twelve (no filter). A Feb 29 date is stored in February, so the months of
// the occurrences are the months of the rows.
func monthsBetween(from, until time.Time) []int {
	seen := map[int]bool{}
	var out []int
	for d := time.Date(from.Year(), from.Month(), 1, 0, 0, 0, 0, time.UTC); !d.After(until); d = d.AddDate(0, 1, 0) {
		m := int(d.Month())
		if !seen[m] {
			seen[m] = true
			out = append(out, m)
		}
	}
	if len(out) >= 12 {
		return nil
	}
	return out
}
