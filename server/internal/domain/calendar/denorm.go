package calendar

import (
	"fmt"
	"strings"
	"time"

	"github.com/emersion/go-ical"
	"github.com/teambition/rrule-go"
)

// farFuture is the RecurrenceEndTime assigned to unbounded recurring series (or
// series whose RRULE cannot be parsed) so they always match listing windows.
var farFuture = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)

// PopulateDenormFieldsFromICal re-derives every denormalized column on the
// CalendarObject from its ICalData. It is the single source of truth used by
// all write paths (REST create/update, DAV PUT, import) so the denormalized
// fields never drift between paths. It does NOT touch ETag — callers bump that
// explicitly via NewETag(). For a VTODO it also fills the task columns
// (Status, DueAt, CompletedAt, PercentComplete, Priority); a malformed
// optional task property leaves its column nil rather than failing.
//
// Summary, Description and Location hold the master's plain text: the RFC 5545
// TEXT escaping is undone (UnescapeText), so a value the API returns can be
// written back as is. The boot data migration unescapeTextColumns re-derives
// rows stored before.
//
// Returns an error when ICalData is not a decodable VCALENDAR containing at
// least one VEVENT/VTODO component.
func (o *CalendarObject) PopulateDenormFieldsFromICal() error {
	cal, err := ical.NewDecoder(strings.NewReader(o.ICalData)).Decode()
	if err != nil {
		return fmt.Errorf("failed to parse iCalendar data: %w", err)
	}

	o.ContentLength = len(o.ICalData)

	var comps []*ical.Component
	for _, child := range cal.Children {
		if child.Name == ical.CompEvent || child.Name == ical.CompToDo {
			comps = append(comps, child)
		}
	}
	if len(comps) == 0 {
		return fmt.Errorf("iCalendar data contains no VEVENT or VTODO component")
	}

	o.ComponentType = comps[0].Name

	o.HasOverrides = false
	for _, c := range comps {
		if c.Props.Get(ical.PropRecurrenceID) != nil {
			o.HasOverrides = true
			break
		}
	}

	// Masters = components without a RECURRENCE-ID (fall back to all if every
	// component is an override, which shouldn't normally happen).
	var masters []*ical.Component
	for _, c := range comps {
		if c.Props.Get(ical.PropRecurrenceID) == nil {
			masters = append(masters, c)
		}
	}
	if len(masters) == 0 {
		masters = comps
	}

	primary := masters[0]
	// Plain text, not the iCalendar's escaped TEXT form (text.go): these
	// columns are what the REST API, MCP and search show and match.
	o.Summary = TextPropValue(primary, ical.PropSummary)
	o.Description = TextPropValue(primary, ical.PropDescription)
	o.Location = TextPropValue(primary, ical.PropLocation)
	// The UID stays exactly as stored: it is an identifier compared with
	// other raw UIDs (DAV no-uid-conflict, the change log), not shown text.
	if o.UID == "" {
		o.UID = propValue(primary, ical.PropUID)
	}

	// Earliest start / latest end across masters; nil when absent.
	var start, end *time.Time
	for _, c := range masters {
		if p := c.Props.Get(ical.PropDateTimeStart); p != nil {
			if t, err := p.DateTime(time.UTC); err == nil {
				if start == nil || t.Before(*start) {
					tt := t
					start = &tt
				}
			}
		}
		if t, ok := componentEnd(c); ok {
			if end == nil || t.After(*end) {
				tt := t
				end = &tt
			}
		}
	}
	o.StartTime = start
	o.EndTime = end

	o.IsAllDay = false
	if p := primary.Props.Get(ical.PropDateTimeStart); p != nil {
		if p.Params.Get(ical.ParamValue) == string(ical.ValueDate) {
			o.IsAllDay = true
		}
	}

	// Task columns (denorm_task.go): derived from a VTODO primary, which also
	// re-derives IsAllDay from DUE (else DTSTART); cleared otherwise, so a PUT
	// that turns a task into an event keeps no stale task values.
	if primary.Name == ical.CompToDo {
		o.populateTaskFields(primary)
	} else {
		o.clearTaskFields()
	}

	o.RecurrenceEndTime = recurrenceEndTime(masters)
	o.populateAlarmBounds(cal)

	return nil
}

// recurrenceEndTime computes the latest instant any recurring master produces an
// occurrence end, considering both RRULE and RDATE (RFC 5545 §3.8.5). Returns
// nil when no master carries an RRULE or RDATE (i.e. a non-recurring object).
func recurrenceEndTime(masters []*ical.Component) *time.Time {
	var result *time.Time
	remaining := maxRecurrenceIterations
	update := func(candidate time.Time) {
		if result == nil || candidate.After(*result) {
			c := candidate
			result = &c
		}
	}

	for _, c := range masters {
		startProp := c.Props.Get(ical.PropDateTimeStart)
		if startProp == nil {
			continue
		}
		mStart, err := startProp.DateTime(time.UTC)
		if err != nil {
			continue
		}
		dur := time.Duration(0)
		if mEnd, ok := componentEnd(c); ok {
			if d := mEnd.Sub(mStart); d > 0 {
				dur = d
			}
		}

		if rruleProp := c.Props.Get(ical.PropRecurrenceRule); rruleProp != nil {
			rule, err := rrule.StrToRRule(rruleProp.Value)
			if err != nil {
				update(farFuture)
			} else {
				rule.DTStart(mStart)
				// Inspect OrigOptions (the parsed input) rather than GetUntil():
				// rrule-go synthesizes a ~292-year UNTIL for unbounded rules,
				// which we must treat as far-future, not a real bound.
				switch {
				case rule.OrigOptions.Count > 0:
					// A large COUNT must not materialize the entire series. Keep
					// the exact end for short series and conservatively include
					// longer ones in listing windows.
					if rule.OrigOptions.Count > remaining {
						update(farFuture)
						break
					}
					next := rule.Iterator()
					last := mStart
					for range rule.OrigOptions.Count {
						remaining--
						occurrence, ok := next()
						if !ok {
							break
						}
						last = occurrence
					}
					update(last.Add(dur))
				case !rule.OrigOptions.Until.IsZero():
					update(rule.OrigOptions.Until.Add(dur))
				default:
					update(farFuture)
				}
			}
		}

		// RDATE occurrences (RFC 5545 §3.8.5.2). Without this an RDATE-only event
		// (no RRULE) is treated as non-recurring: RecurrenceEndTime stays nil and
		// the extra occurrences drop out of any listing window past the first.
		if rEnd, ok := latestRDate(c, dur); ok {
			update(rEnd)
		}
	}
	return result
}

// latestRDate returns the latest occurrence-end contributed by a component's
// RDATE properties. Each RDATE value is an occurrence start; the master's
// duration is added to obtain the end. It handles comma-separated DATE and
// DATE-TIME lists and the start instant of a PERIOD value. The bool is false
// when the component carries no parseable RDATE.
func latestRDate(c *ical.Component, dur time.Duration) (time.Time, bool) {
	var latest time.Time
	found := false
	for _, prop := range c.Props[ical.PropRecurrenceDates] {
		isPeriod := strings.EqualFold(prop.Params.Get(ical.ParamValue), string(ical.ValuePeriod))
		for _, token := range strings.Split(prop.Value, ",") {
			token = strings.TrimSpace(token)
			if token == "" {
				continue
			}
			tokenProp := &ical.Prop{Name: ical.PropRecurrenceDates, Value: token, Params: prop.Params}
			if isPeriod {
				// A PERIOD is start/(end|duration); use the start instant, which
				// is always a DATE-TIME. The master duration approximates length.
				tokenProp.Value = strings.SplitN(token, "/", 2)[0]
				tokenProp.Params = ical.Params{ical.ParamValue: []string{string(ical.ValueDateTime)}}
			}
			t, err := tokenProp.DateTime(time.UTC)
			if err != nil {
				continue
			}
			if occEnd := t.Add(dur); !found || occEnd.After(latest) {
				latest = occEnd
				found = true
			}
		}
	}
	return latest, found
}

// componentEnd resolves the non-inclusive end instant of a VEVENT/VTODO using
// go-ical's full RFC 5545 semantics: a literal DTEND, else DTSTART+DURATION,
// else the one-day default for an all-day (VALUE=DATE) DTSTART. For a VTODO
// that carries only DUE (no DTEND/DTSTART/DURATION) it falls back to DUE. The
// bool is false when no end can be derived, so callers keep EndTime nil rather
// than fabricating one.
//
// An all-day VEVENT whose DTEND is its DTSTART counts as one day (oneDayEnd).
func componentEnd(c *ical.Component) (time.Time, bool) {
	if t, ok := oneDayEnd(c); ok {
		return t, true
	}
	ev := &ical.Event{Component: c}
	if t, err := ev.DateTimeEnd(time.UTC); err == nil && !t.IsZero() {
		return t, true
	}
	if c.Name == ical.CompToDo {
		if p := c.Props.Get(ical.PropDue); p != nil {
			if t, err := p.DateTime(time.UTC); err == nil {
				return t, true
			}
		}
	}
	return time.Time{}, false
}

// oneDayEnd is the day after the DTSTART of an all-day VEVENT whose DTEND names
// the same date, and false for any other component. RFC 5545 §3.6.1 wants a
// later DTEND (it is exclusive); some clients, and the REST API and MCP before
// #315, write the last day instead. Taken literally the event has no length and
// no range query finds it, so it is read as the one day it means. The stored
// iCalendar is not touched.
func oneDayEnd(c *ical.Component) (time.Time, bool) {
	if c.Name != ical.CompEvent {
		return time.Time{}, false
	}
	startProp, endProp := c.Props.Get(ical.PropDateTimeStart), c.Props.Get(ical.PropDateTimeEnd)
	first, ok := DatePropDay(startProp)
	last, okEnd := DatePropDay(endProp)
	if !ok || !okEnd || first != last {
		return time.Time{}, false
	}
	start, err := startProp.DateTime(time.UTC)
	if err != nil {
		return time.Time{}, false
	}
	return start.AddDate(0, 0, 1), true
}

// widenOneDayEvents gives every all-day event of cal that oneDayEnd recognises
// the exclusive DTEND it should have. For a decoded copy about to be listed,
// never for data that is stored; the alarm expansion does not use it, so a
// trigger relative to the end keeps its time.
func widenOneDayEvents(cal *ical.Calendar) {
	for _, c := range cal.Children {
		if end, ok := oneDayEnd(c); ok {
			c.Props.SetDate(ical.PropDateTimeEnd, end)
		}
	}
}

func propValue(c *ical.Component, name string) string {
	if p := c.Props.Get(name); p != nil {
		return p.Value
	}
	return ""
}
