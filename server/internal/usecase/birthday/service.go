// Package birthday generates each user's "Birthdays" calendar from the
// birthdays of the address books they can read (#254).
//
// The calendar is a real calendar row (calendar.Calendar.Generated), read-only
// to every object write, holding one all-day VEVENT per contact and year from
// one year before today to two years after. It is rebuilt from the
// contact_dates rows: incrementally for one contact when a contact is written
// (addressbook.BirthdaySync, called by the address-book repository after its
// commit), in full for a user when a share, the reader-side toggle or the
// reminder setting changes, and for every user at boot and once a day (Job).
// The objects are built deterministically, so a rebuild with no input change
// rewrites nothing and leaves the ctag and sync token alone.
package birthday

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/emersion/go-ical"
	"github.com/google/uuid"
	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/jherrma/caldav-server/internal/domain/calendar"
	"github.com/jherrma/caldav-server/internal/domain/user"
)

const (
	// CalendarName is the name a new birthday calendar gets; the user may
	// rename it.
	CalendarName = "Birthdays"
	// DefaultColor is the colour a new birthday calendar gets (#254); the
	// user may change it.
	DefaultColor = "#ffc107"
	// uidPrefix starts the UID of every generated event:
	// birthday-<contact uuid>-<year>@calcard.
	uidPrefix = "birthday-"
	uidDomain = "@calcard"
)

// Service keeps the generated birthday calendars current. It implements
// addressbook.BirthdaySync.
type Service struct {
	books     BookLookup
	calendars calendar.CalendarRepository
	generated calendar.GeneratedCalendarRepository
	dates     addressbook.ContactDateRepository
	prefs     user.UserPreferenceRepository
	now       func() time.Time
	locks     sync.Map // user id -> *sync.Mutex
}

var _ addressbook.BirthdaySync = (*Service)(nil)

// NewService builds the service; a nil clock is time.Now.
func NewService(books BookLookup, calendars calendar.CalendarRepository, generated calendar.GeneratedCalendarRepository,
	dates addressbook.ContactDateRepository, prefs user.UserPreferenceRepository, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{books: books, calendars: calendars, generated: generated, dates: dates, prefs: prefs, now: now}
}

// BookLookup finds an address book by UUID ((nil, nil) when there is none);
// addressbook.Repository satisfies it.
type BookLookup interface {
	GetByUUID(ctx context.Context, uuid string) (*addressbook.AddressBook, error)
}

// ErrBookNotFound: no address book with that UUID is shared with the caller
// (unknown, foreign or not shared: one answer, a 404).
var ErrBookNotFound = errors.New("address book not found")

// ErrOwnBook: the reader-side setting exists only for a book shared with the
// caller; their own books are always in their birthday calendar.
var ErrOwnBook = errors.New("own address book")

// SetBookShown stores the reader-side "show in birthday calendar" setting of
// an address book shared with userID and rebuilds their birthday calendar at
// once (#254). The owner and the other readers are unaffected.
func (s *Service) SetBookShown(ctx context.Context, userID uint, bookUUID string, shown bool) error {
	book, err := s.books.GetByUUID(ctx, bookUUID)
	if err != nil {
		return fmt.Errorf("load address book: %w", err)
	}
	if book == nil {
		return ErrBookNotFound
	}
	if book.UserID == userID {
		return ErrOwnBook
	}
	if err := s.dates.SetBirthdaysHidden(ctx, book.ID, userID, !shown); err != nil {
		if errors.Is(err, addressbook.ErrShareNotFound) {
			return ErrBookNotFound
		}
		return err
	}
	// The setting is stored; a failed rebuild is retried by the daily run.
	if err := s.Regenerate(ctx, userID); err != nil {
		slog.Error("birthday calendar: regeneration after a setting change failed",
			slog.Uint64("user_id", uint64(userID)), slog.Any("error", err))
	}
	return nil
}

// lock serialises the work on one user's calendar, so two writes that both
// find no calendar never create two.
func (s *Service) lock(userID uint) func() {
	m, _ := s.locks.LoadOrStore(userID, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// EnsureCalendar returns the user's birthday calendar, creating it on first
// need (#254: lazily, and for every user at boot).
func (s *Service) EnsureCalendar(ctx context.Context, userID uint) (*calendar.Calendar, error) {
	defer s.lock(userID)()
	return s.ensureLocked(ctx, userID)
}

func (s *Service) ensureLocked(ctx context.Context, userID uint) (*calendar.Calendar, error) {
	cal, err := s.generated.GetGeneratedCalendar(ctx, userID)
	if err == nil {
		return cal, nil
	}
	if !errors.Is(err, calendar.ErrNotFound) {
		return nil, fmt.Errorf("load birthday calendar: %w", err)
	}
	id := uuid.New().String()
	cal = &calendar.Calendar{
		UUID:                id,
		UserID:              userID,
		Path:                id + ".ics",
		Name:                CalendarName,
		Description:         "Birthdays of your contacts. Generated from your address books; read-only.",
		Color:               DefaultColor,
		Timezone:            "UTC",
		SupportedComponents: calendar.ComponentEvent,
		Generated:           true,
	}
	if err := s.calendars.Create(ctx, cal); err != nil {
		return nil, fmt.Errorf("create birthday calendar: %w", err)
	}
	return cal, nil
}

// Regenerate rebuilds the user's whole birthday calendar.
func (s *Service) Regenerate(ctx context.Context, userID uint) error {
	defer s.lock(userID)()
	return s.rebuild(ctx, userID, "")
}

// RegenerateContact rebuilds the events of one contact in the user's
// birthday calendar.
func (s *Service) RegenerateContact(ctx context.Context, userID uint, contactUUID string) error {
	if contactUUID == "" {
		return errors.New("contact uuid is required")
	}
	defer s.lock(userID)()
	return s.rebuild(ctx, userID, contactUUID)
}

func (s *Service) rebuild(ctx context.Context, userID uint, contactUUID string) error {
	cal, err := s.ensureLocked(ctx, userID)
	if err != nil {
		return err
	}
	rows, err := s.dates.ListBirthdaysForUser(ctx, userID, contactUUID)
	if err != nil {
		return fmt.Errorf("list birthdays: %w", err)
	}
	option, err := s.reminderOption(ctx, userID)
	if err != nil {
		return err
	}
	objs, err := BuildEvents(rows, option, s.now())
	if err != nil {
		return err
	}
	prefix := uidPrefix
	if contactUUID != "" {
		prefix = uidPrefix + contactUUID + "-"
	}
	if _, err := s.generated.ReplaceGeneratedObjects(ctx, cal.ID, prefix, objs); err != nil {
		return fmt.Errorf("store birthday events: %w", err)
	}
	return nil
}

// reminderOption is the user's birthday_reminder preference (default
// same_day_0900).
func (s *Service) reminderOption(ctx context.Context, userID uint) (addressbook.ReminderOption, error) {
	option := addressbook.ReminderSameDay0900
	if s.prefs == nil {
		return option, nil
	}
	rows, err := s.prefs.ListByKey(ctx, []uint{userID}, user.PrefBirthdayReminder)
	if err != nil {
		return option, fmt.Errorf("load birthday reminder preference: %w", err)
	}
	for _, r := range rows {
		if r.UserID == userID && addressbook.ValidReminderOption(r.Value) {
			option = addressbook.ReminderOption(r.Value)
		}
	}
	return option, nil
}

// ContactChanged implements addressbook.BirthdaySync: the events of one
// contact are rebuilt for the owner and every reader of the books involved.
// Failures are logged; the contact write already succeeded.
func (s *Service) ContactChanged(ctx context.Context, contactUUID string, addressBookIDs ...uint) {
	users, err := s.dates.AffectedUsers(ctx, addressBookIDs)
	if err != nil {
		slog.Error("birthday calendar: could not resolve the users of an address book",
			slog.String("contact_uuid", contactUUID), slog.Any("error", err))
		return
	}
	for _, u := range users {
		if err := s.RegenerateContact(ctx, u, contactUUID); err != nil {
			slog.Error("birthday calendar: regeneration for a contact failed",
				slog.Uint64("user_id", uint64(u)), slog.String("contact_uuid", contactUUID), slog.Any("error", err))
		}
	}
}

// UsersChanged implements addressbook.BirthdaySync: each user's whole
// calendar is rebuilt. A failure for one user is logged and the others go on.
func (s *Service) UsersChanged(ctx context.Context, userIDs ...uint) {
	for _, u := range userIDs {
		if err := s.Regenerate(ctx, u); err != nil {
			slog.Error("birthday calendar: regeneration failed",
				slog.Uint64("user_id", uint64(u)), slog.Any("error", err))
		}
	}
}

// RegenerateAll rebuilds the birthday calendar of every live account (boot
// and the daily run). It returns how many failed; each failure is logged.
func (s *Service) RegenerateAll(ctx context.Context) (failed int, err error) {
	users, err := s.dates.ListActiveUserIDs(ctx)
	if err != nil {
		return 0, fmt.Errorf("list users: %w", err)
	}
	for _, u := range users {
		if ctx.Err() != nil {
			return failed, ctx.Err()
		}
		if err := s.Regenerate(ctx, u); err != nil {
			failed++
			slog.Error("birthday calendar: regeneration failed",
				slog.Uint64("user_id", uint64(u)), slog.Any("error", err))
		}
	}
	return failed, nil
}

// Window is the span of generated occurrences around today: one year back
// and two years ahead, both inclusive (#254). Around a Feb 29 both ends are
// Feb 28 where the year has no leap day; AddDate would overflow to Mar 1 (#285).
func Window(now time.Time) (from, to time.Time) {
	year, month, day := now.UTC().Date()
	return addressbook.OccurrenceIn(int(month), day, year-1), addressbook.OccurrenceIn(int(month), day, year+2)
}

// Title is an event's summary: the name, and the age turned that day in
// brackets when the birth year is known and not after the occurrence year —
// "John Doe (32 years)", "(1 year)", "(0 years)".
func Title(name string, birthYear *int, occurrenceYear int) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "Unnamed contact"
	}
	age := addressbook.AgeIn(birthYear, occurrenceYear)
	if age == nil {
		return name
	}
	if *age == 1 {
		return name + " (1 year)"
	}
	return fmt.Sprintf("%s (%d years)", name, *age)
}

// EventUID is the stable UID of a contact's birthday event in one year.
func EventUID(contactUUID string, year int) string {
	return fmt.Sprintf("%s%s-%d%s", uidPrefix, contactUUID, year, uidDomain)
}

// BuildEvents turns birthday rows into the calendar objects of the window
// around now. Each event carries only its UID, the date, the summary, a
// constant DTSTAMP (so a rebuild is byte-identical), TRANSP:TRANSPARENT and,
// unless the reminder is "none", one VALARM. A row's own reminder overrides
// option. Feb 29 falls on Feb 28 in a year without one.
func BuildEvents(rows []addressbook.DatedContact, option addressbook.ReminderOption, now time.Time) ([]*calendar.CalendarObject, error) {
	from, to := Window(now)
	var out []*calendar.CalendarObject
	for _, row := range rows {
		if !row.IsBirthday() || row.ContactUUID == "" {
			continue
		}
		reminder := option
		if row.Reminder != "" {
			reminder = addressbook.ReminderOption(row.Reminder)
		}
		for y := from.Year(); y <= to.Year(); y++ {
			day := addressbook.OccurrenceIn(row.Month, row.Day, y)
			if day.Before(from) || day.After(to) {
				continue
			}
			obj, err := buildEvent(row, y, day, reminder)
			if err != nil {
				return nil, err
			}
			out = append(out, obj)
		}
	}
	return out, nil
}

func buildEvent(row addressbook.DatedContact, year int, day time.Time, reminder addressbook.ReminderOption) (*calendar.CalendarObject, error) {
	uid := EventUID(row.ContactUUID, year)
	title := Title(row.FormattedName, row.Year, year)

	ev := ical.NewComponent(ical.CompEvent)
	ev.Props.SetText(ical.PropUID, uid)
	stamp := ical.NewProp(ical.PropDateTimeStamp)
	stamp.Value = day.Format("20060102") + "T000000Z"
	ev.Props.Set(stamp)
	start := ical.NewProp(ical.PropDateTimeStart)
	start.SetDate(day)
	ev.Props.Set(start)
	end := ical.NewProp(ical.PropDateTimeEnd)
	end.SetDate(day.AddDate(0, 0, 1))
	ev.Props.Set(end)
	ev.Props.Set(calendar.NewTextProp(ical.PropSummary, title))
	transp := ical.NewProp(ical.PropTransparency)
	transp.Value = "TRANSPARENT"
	ev.Props.Set(transp)
	if offset, ok := reminder.TriggerOffset(); ok {
		alarm := ical.NewComponent(ical.CompAlarm)
		action := ical.NewProp(ical.PropAction)
		action.Value = "DISPLAY"
		alarm.Props.Set(action)
		alarm.Props.Set(calendar.NewTextProp(ical.PropDescription, title))
		trigger := ical.NewProp(ical.PropTrigger)
		trigger.Value = calendar.FormatAlarmDuration(int64(offset / time.Second))
		alarm.Props.Set(trigger)
		alarm.Props.SetText(ical.PropUID, strings.TrimSuffix(uid, uidDomain)+"-reminder"+uidDomain)
		ev.Children = append(ev.Children, alarm)
	}

	cal := ical.NewCalendar()
	cal.Props.SetText(ical.PropVersion, "2.0")
	cal.Props.SetText(ical.PropProductID, "-//calcard//Birthdays//EN")
	cal.Children = append(cal.Children, ev)
	var buf bytes.Buffer
	if err := ical.NewEncoder(&buf).Encode(cal); err != nil {
		return nil, fmt.Errorf("encode birthday event: %w", err)
	}

	obj := &calendar.CalendarObject{
		// A fresh UUID: the same contact's event lives in the calendar of
		// every reader. A rebuild keeps the stored object's UUID.
		UUID:          uuid.New().String(),
		Path:          strings.TrimSuffix(uid, uidDomain) + ".ics",
		UID:           uid,
		ETag:          calendar.NewETag(),
		ComponentType: calendar.ComponentEvent,
		ICalData:      buf.String(),
		ContentLength: buf.Len(),
	}
	if err := obj.PopulateDenormFieldsFromICal(); err != nil {
		return nil, fmt.Errorf("derive birthday event columns: %w", err)
	}
	return obj, nil
}
