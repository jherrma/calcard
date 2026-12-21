package webdav

import (
	"context"
	"time"

	"github.com/emersion/go-ical"
	"github.com/emersion/go-webdav/caldav"
)

const skipCalendarDataKey contextKey = "skip-calendar-data"

// withoutCalendarData marks a request whose answer holds no calendar-data
// (#268, finding 5): the backend then reads no iCalendar bodies and leaves
// CalendarObject.Data nil. Only Handler.Handler sets it, for a PROPFIND that
// names its properties and none of them is calendar-data.
func withoutCalendarData(ctx context.Context) context.Context {
	return context.WithValue(ctx, skipCalendarDataKey, true)
}

func calendarDataSkipped(ctx context.Context) bool {
	skip, _ := ctx.Value(skipCalendarDataKey).(bool)
	return skip
}

// propfindServesCalendarData reports whether a PROPFIND body can make go-webdav
// encode an object's calendar-data: allprop (also an empty or unreadable body)
// encodes every property it knows, calendar-data included, and a named
// calendar-data prop does. propname only lists names, but is kept on the
// decoding path, the old behaviour, since it is rare.
func propfindServesCalendarData(body []byte) bool {
	req := parsePropfindRequest(body)
	if req.all {
		return true
	}
	for _, n := range req.names {
		if n.Local == "calendar-data" {
			return true
		}
	}
	return false
}

// eventWindow is the range of a VEVENT time-range calendar-query; a zero end is
// unbounded.
type eventWindow struct {
	start, end time.Time
}

// eventQueryWindow returns the time-range of a calendar-query's VEVENT
// comp-filter, or nil when the query has none the database can pre-filter by:
// the VCALENDAR filter must be a positive one holding a positive VEVENT
// comp-filter with a time-range start (go-webdav ignores a time-range without
// one). Every child of the VCALENDAR filter must match, so the VEVENT one alone
// already narrows the candidates.
func eventQueryWindow(query *caldav.CalendarQuery) *eventWindow {
	if query == nil {
		return nil
	}
	f := query.CompFilter
	if f.Name != ical.CompCalendar || f.IsNotDefined {
		return nil
	}
	for _, child := range f.Comps {
		if child.Name == ical.CompEvent && !child.IsNotDefined && !child.Start.IsZero() {
			return &eventWindow{start: child.Start, end: child.End}
		}
	}
	return nil
}
