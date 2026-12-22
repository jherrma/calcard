package contactdate

import (
	"context"
	"fmt"
	"time"

	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/jherrma/caldav-server/internal/domain/calendar"
	"github.com/jherrma/caldav-server/internal/domain/user"
	addressbookuc "github.com/jherrma/caldav-server/internal/usecase/addressbook"
	alarmuc "github.com/jherrma/caldav-server/internal/usecase/alarm"
)

// AlarmSource gives the reminders of the contact dates other than birthdays
// (#254) to GET /api/v1/alarms/upcoming. Birthdays are left out: their
// reminders are VALARMs in the generated birthday calendar, which the alarm
// use case already reads. A date's reminder is its own (X-CALCARD-REMINDER),
// else the user's contact_date_reminder preference (default same day at
// 09:00); "none" gives no reminder. The trigger is the occurrence's midnight in
// the user's time zone plus the option's offset, the same rule as a VALARM
// TRIGGER:PT9H on an all-day event.
type AlarmSource struct {
	books *addressbookuc.ListUseCase
	dates addressbook.ContactDateRepository
	prefs user.UserPreferenceRepository
	zones ZoneSource
}

var _ alarmuc.ContactDateAlarmSource = (*AlarmSource)(nil)

// NewAlarmSource builds the source; zones may be nil (UTC).
func NewAlarmSource(books *addressbookuc.ListUseCase, dates addressbook.ContactDateRepository, prefs user.UserPreferenceRepository, zones ZoneSource) *AlarmSource {
	return &AlarmSource{books: books, dates: dates, prefs: prefs, zones: zones}
}

// ContactDateAlarms implements alarmuc.ContactDateAlarmSource.
func (s *AlarmSource) ContactDateAlarms(ctx context.Context, userID uint, from, until time.Time) ([]alarmuc.Upcoming, error) {
	loc := time.UTC
	if s.zones != nil {
		if l, ok, err := s.zones.One(ctx, userID); err != nil {
			return nil, fmt.Errorf("load time zone: %w", err)
		} else if ok && l != nil {
			loc = l
		}
	}
	def := addressbook.ReminderSameDay0900
	if s.prefs != nil {
		rows, err := s.prefs.ListByKey(ctx, []uint{userID}, user.PrefContactDateReminder)
		if err != nil {
			return nil, fmt.Errorf("load contact date reminder preference: %w", err)
		}
		for _, r := range rows {
			if r.UserID == userID && addressbook.ValidReminderOption(r.Value) {
				def = addressbook.ReminderOption(r.Value)
			}
		}
	}
	readable, err := s.books.Execute(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list address books: %w", err)
	}
	ids := make([]uint, 0, len(readable))
	for _, b := range readable {
		ids = append(ids, b.ID)
	}
	// A trigger can lie up to a day before its date (day_before_0900), so the
	// dates of the window's days and the day after it are candidates.
	first := time.Date(from.In(loc).Year(), from.In(loc).Month(), from.In(loc).Day(), 0, 0, 0, 0, time.UTC)
	last := time.Date(until.In(loc).Year(), until.In(loc).Month(), until.In(loc).Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, 1)
	rows, err := s.dates.ListDates(ctx, ids, monthsBetween(first, last))
	if err != nil {
		return nil, fmt.Errorf("list contact dates: %w", err)
	}

	var out []alarmuc.Upcoming
	// A contact can hold two dates with the same label and date; the uid
	// carries each one's ordinal among them, or the alarm de-duplication would
	// drop one. ListDates orders a contact's rows of one day by id, and the
	// rows are written in the vCard's order, so the ordinal is stable while
	// the vCard keeps its order; the first one's ordinal is 0.
	seen := map[string]int{}
	for _, r := range rows {
		if r.IsBirthday() {
			continue
		}
		base := fmt.Sprintf("contact-date|%s|%s|%s", r.ContactUUID, r.Label, r.DateString())
		ordinal := seen[base]
		seen[base]++
		option := def
		if r.Reminder != "" {
			option = addressbook.ReminderOption(r.Reminder)
		}
		offset, ok := option.TriggerOffset()
		if !ok {
			continue
		}
		for _, day := range occurrencesBetween(r.ContactDate, first, last) {
			local := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, loc)
			trigger := local.Add(offset).UTC().Truncate(time.Second)
			if trigger.Before(from) || trigger.After(until) {
				continue
			}
			uid := fmt.Sprintf("%s|%d", base, ordinal)
			out = append(out, alarmuc.Upcoming{
				AlarmInstance: calendar.AlarmInstance{
					Key:           calendar.AlarmKey(uid, "", trigger),
					TriggerAt:     trigger,
					UID:           uid,
					Action:        "DISPLAY",
					Description:   r.Label,
					Summary:       r.Label + ": " + r.FormattedName,
					Start:         day,
					Wall:          true,
					ZoneDependent: true,
				},
				ContactDate: &alarmuc.ContactDateAlarm{
					ContactUUID:     r.ContactUUID,
					Name:            r.FormattedName,
					Label:           r.Label,
					AddressBookUUID: r.AddressBookUUID,
					Date:            day.Format("2006-01-02"),
				},
			})
		}
	}
	return out, nil
}

// occurrencesBetween lists the days in [first, last] a date falls on.
func occurrencesBetween(d addressbook.ContactDate, first, last time.Time) []time.Time {
	var out []time.Time
	if !d.Yearly && d.Year != nil {
		day := addressbook.OccurrenceIn(d.Month, d.Day, *d.Year)
		if !day.Before(first) && !day.After(last) {
			out = append(out, day)
		}
		return out
	}
	for y := first.Year(); y <= last.Year(); y++ {
		day := addressbook.OccurrenceIn(d.Month, d.Day, y)
		if !day.Before(first) && !day.After(last) {
			out = append(out, day)
		}
	}
	return out
}
