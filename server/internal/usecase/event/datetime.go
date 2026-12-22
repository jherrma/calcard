package event

import (
	"fmt"
	"time"
)

// icalDateTime prepares a timed DTSTART/DTEND value for go-ical's SetDateTime,
// which writes the UTC form (…Z) only for time.UTC and otherwise copies
// t.Location().String() into a TZID parameter. That is right for a named IANA
// zone — one from the request's `timezone` or from the event's stored TZID —
// but not for the zones an RFC 3339 timestamp parses into (F22): an offset like
// +05:00 becomes an unnamed time.FixedZone, written as an empty TZID that every
// reader takes for UTC (the instant shifts by the offset), and an offset that
// happens to equal the server's own becomes time.Local, written as TZID=Local
// (no client can resolve it) or, with TZ set, as the server's zone, which the
// client never asked for. A time read back from the database may be in
// time.Local too. Those values are absolute instants, so they are stored in UTC
// (RFC 5545 3.3.5, form #2): the same instant, now unambiguous.
func icalDateTime(t time.Time) time.Time {
	loc := t.Location()
	if loc == time.Local || loc.String() == "" || loc.String() == "UTC" {
		return t.UTC()
	}
	return t
}

// errEndBeforeStart refuses an event that ends before it starts.
var errEndBeforeStart = fmt.Errorf("%w: end time is before start time", ErrInvalidInput)

// allDayEnd is the DTEND an all-day event is stored with, given the start and
// the end a request asks for (or the event has). DTEND is exclusive (RFC 5545
// §3.6.1), so an end on the start's own date would be an event of no length that
// no range query finds: it means a one-day event (#315). A later end is kept.
// Only the calendar dates count, each read in its value's own location as
// SetDate writes it, not the instants: an end at 00:00 of the start's day is
// not "before" a start at 10:00.
func allDayEnd(start, end time.Time) (time.Time, error) {
	day := func(t time.Time) time.Time {
		y, m, d := t.Date()
		return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	}
	first, last := day(start), day(end)
	if last.Before(first) {
		return time.Time{}, errEndBeforeStart
	}
	if last.Equal(first) {
		last = first.AddDate(0, 0, 1)
	}
	return last, nil
}
