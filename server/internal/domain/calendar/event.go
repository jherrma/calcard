package calendar

import (
	"fmt"
	"strings"
	"time"

	"github.com/emersion/go-ical"
	"github.com/teambition/rrule-go"
)

// EventInstance represents a single instance of a recurring event
type EventInstance struct {
	Event        *CalendarObject `json:"event"`
	ID           string          `json:"id"`
	CalendarID   uint            `json:"calendar_id"`
	UID          string          `json:"uid"`
	Summary      string          `json:"summary"`
	Description  string          `json:"description"`
	Location     string          `json:"location"`
	Start        time.Time       `json:"start"`
	End          time.Time       `json:"end"`
	IsAllDay     bool            `json:"is_all_day"`
	RecurrenceID string          `json:"recurrence_id,omitempty"`
	IsException  bool            `json:"is_exception"`
	// Alarms are the occurrence's VALARMs (#169): the override's when it has
	// one, else the master's. Not part of the JSON; the REST layer renders them
	// as `reminders`.
	Alarms []AlarmSpec `json:"-"`
}

// RecurrenceRule represents the recurrence rules for an event
type RecurrenceRule struct {
	Frequency  string   `json:"frequency"`    // daily, weekly, monthly, yearly
	Interval   int      `json:"interval"`     // Every N frequency units
	ByDay      []string `json:"by_day"`       // MO, TU, WE, TH, FR, SA, SU
	ByMonthDay []int    `json:"by_month_day"` // 1-31
	ByMonth    []int    `json:"by_month"`     // 1-12
	Count      *int     `json:"count"`        // Number of occurrences
	Until      *string  `json:"until"`        // End date (ISO 8601)
}

// ToRRule renders the RecurrenceRule as an RFC 5545 RRULE string. It is the
// single canonical renderer: the HTTP DTO delegates here via ToDomain so both
// the create and update paths produce identical output.
//
// allDay selects the value type used for the UNTIL boundary: RFC 5545 §3.3.10
// requires UNTIL to share the series' DTSTART value type, so an all-day
// (VALUE=DATE) series must emit a bare DATE UNTIL (20060102) while a timed
// series emits a UTC DATE-TIME (20060102T150405Z). A mismatched type makes
// strict clients (Apple, DAVx5) reject the whole RRULE. Because the caller
// passes the *raw* Until (still carrying its RFC 3339 offset) together with the
// effective all-day state, the all-day branch preserves the sender's local
// calendar date instead of shifting it a day west of UTC.
func (r *RecurrenceRule) ToRRule(allDay bool) string {
	if r == nil || r.Frequency == "" {
		return ""
	}

	parts := []string{"FREQ=" + strings.ToUpper(r.Frequency)}
	if r.Interval > 1 {
		parts = append(parts, fmt.Sprintf("INTERVAL=%d", r.Interval))
	}
	if len(r.ByDay) > 0 {
		parts = append(parts, "BYDAY="+strings.Join(r.ByDay, ","))
	}
	if len(r.ByMonthDay) > 0 {
		var days []string
		for _, d := range r.ByMonthDay {
			days = append(days, fmt.Sprintf("%d", d))
		}
		parts = append(parts, "BYMONTHDAY="+strings.Join(days, ","))
	}
	if len(r.ByMonth) > 0 {
		var months []string
		for _, m := range r.ByMonth {
			months = append(months, fmt.Sprintf("%d", m))
		}
		parts = append(parts, "BYMONTH="+strings.Join(months, ","))
	}
	if r.Count != nil {
		parts = append(parts, fmt.Sprintf("COUNT=%d", *r.Count))
	}
	if r.Until != nil && *r.Until != "" {
		until := *r.Until
		// The frontend sends UNTIL as RFC 3339 (e.g. 2026-08-01T00:00:00+02:00),
		// but rrule.StrToRRule requires the iCal basic forms (DATE 20060102 or
		// DATE-TIME UTC 20060102T150405Z). Normalize here so both formats are
		// accepted; anything that isn't RFC 3339 is passed through and validated
		// later by StrToRRule.
		if t, err := time.Parse(time.RFC3339, until); err == nil {
			if allDay {
				// Keep the sender's local calendar date (t retains its offset,
				// so 2026-08-01T00:00:00+02:00 renders as 20260801). This both
				// matches DTSTART;VALUE=DATE and — since UNTIL is inclusive —
				// stops the chosen end date's own occurrence being dropped east
				// of UTC, which .UTC() would have done.
				until = t.Format("20060102")
			} else {
				until = t.UTC().Format("20060102T150405Z")
			}
		}
		parts = append(parts, "UNTIL="+until)
	}

	return strings.Join(parts, ";")
}

// Occurrence is one visit of the expansion: a generated beat of a master, a
// single master, an override that replaced a beat, or a stray override.
type Occurrence struct {
	Start, End time.Time
	// Wall is true when the series' DTSTART (the override's own for an
	// override) is a DATE or floating: Start and End then hold a wall clock in
	// UTC (spec R3) and a trigger placed on them needs the owner's zone.
	Wall bool
	// RecurrenceID is the canonical UTC key of the beat (RecurrenceIDLayout);
	// "" for a master without an RRULE and without an override.
	RecurrenceID string
	Master       *ical.Event // nil for a stray override
	Override     *ical.Event // nil when the master's own data applies
}

// isWallProp reports whether a DTSTART property is a DATE or a floating
// DATE-TIME (neither TZID nor Z).
func isWallProp(p *ical.Prop) bool {
	if p == nil {
		return false
	}
	if strings.EqualFold(p.Params.Get(ical.ParamValue), "DATE") {
		return true
	}
	if p.Params.Get(ical.ParamTimezoneID) != "" {
		return false
	}
	v := strings.TrimSpace(p.Value)
	return len(v) > 0 && !strings.HasSuffix(strings.ToUpper(v), "Z")
}

// seriesLocation is the document's base zone: the zone of the first master's
// DTSTART, UTC when there is none or it is floating, a DATE or a `Z` value.
func seriesLocation(masters []ical.Event) *time.Location {
	if len(masters) > 0 {
		if p := masters[0].Props.Get(ical.PropDateTimeStart); p != nil {
			if t, err := p.DateTime(time.UTC); err == nil {
				return t.Location()
			}
		}
	}
	return time.UTC
}

// forEachOccurrence is the expansion ExpandRecurringEvent and ExpandAlarms
// share: it visits every occurrence of cal's VEVENT series that overlaps
// [start, end), in the order the REST list returns them (masters in document
// order, then stray overrides), under the per-object caps of recurrence.go.
// fn returns false to stop the walk.
func forEachOccurrence(cal *ical.Calendar, start, end time.Time, fn func(Occurrence) bool) {
	walkOccurrences(cal, start, end, 0, fn)
}

// WalkUpcoming visits the occurrences of obj that end after from, for GET
// /events/upcoming and MCP get_events without an end (a zero from is the
// beginning of the series): every override that replaced a beat (in document order,
// wherever it moved the beat) and up to count generated occurrences per master,
// earliest first. The caller ranks them together.
//
// visit returns whether the walk should go on with the current series: false
// on a generated occurrence means "this one already ranks past the page", and
// since a master's later beats only start later, the rest of that master is
// skipped (the walk goes on with the next master). The return value is
// ignored for overrides, which come in no particular time order.
//
// The bool is true only when a safety cap (maxRecurrenceIterations,
// maxRecurrenceInstances) stopped a series before it yielded count
// occurrences or ran out, so an occurrence may be missing. Reaching count
// is not a stop. A dense series is expanded from close to from
// (fastForwardDTStart), so its age alone does not hit the cap; a COUNT rule
// still counts from its real DTSTART. The error is a decoding failure.
func WalkUpcoming(obj *CalendarObject, from time.Time, count int, visit func(EventInstance) bool) (bool, error) {
	cal, err := ical.NewDecoder(strings.NewReader(obj.ICalData)).Decode()
	if err != nil {
		return false, fmt.Errorf("failed to parse iCalendar data: %w", err)
	}
	widenOneDayEvents(cal)
	incomplete := walkOccurrences(cal, from, time.Time{}, count, func(o Occurrence) bool {
		return visit(ToEventInstance(obj, o.Start, o.End, o.RecurrenceID, o.Master, o.Override))
	})
	return incomplete, nil
}

func walkOccurrences(cal *ical.Calendar, start, end time.Time, upcoming int, fn func(Occurrence) bool) (incomplete bool) {
	allEvents := cal.Events()
	if len(allEvents) == 0 {
		return
	}

	// Group components: masters (no RECURRENCE-ID) vs exception overrides.
	var masters, rawExceptions []ical.Event
	for i := range allEvents {
		if allEvents[i].Props.Get(ical.PropRecurrenceID) == nil {
			masters = append(masters, allEvents[i])
		} else {
			rawExceptions = append(rawExceptions, allEvents[i])
		}
	}

	// docLoc is the series' base timezone, taken from the first master's
	// DTSTART (default UTC). A RECURRENCE-ID written without an explicit TZID
	// is interpreted in this zone, matching how clients emit exception/split
	// overrides.
	docLoc := seriesLocation(masters)

	// Key exceptions by their canonical UTC RECURRENCE-ID so TZID= / VALUE=DATE
	// / floating forms all collapse to the same key the generated occurrences
	// use. Fall back to the raw value when the property can't be parsed.
	exceptions := make(map[string]ical.Event, len(rawExceptions))
	var overrideKeys []string // stable document order even if the instance cap is hit
	for i := range rawExceptions {
		rid := rawExceptions[i].Props.Get(ical.PropRecurrenceID)
		key := rid.Value
		if k, err := RecurrenceIDKeyFromProp(rid, docLoc); err == nil {
			key = k
		}
		if _, seen := exceptions[key]; upcoming > 0 && !seen {
			overrideKeys = append(overrideKeys, key)
		}
		exceptions[key] = rawExceptions[i]
	}

	emitted := make(map[string]bool)
	remainingIterations := maxRecurrenceIterations
	remainingInstances := maxRecurrenceInstances
	// emit counts the occurrence against the instance cap and hands it to fn.
	emit := func(o Occurrence) bool {
		remainingInstances--
		emitted[o.RecurrenceID] = true
		return fn(o)
	}

	// Process each master series
	for i := range masters {
		master := &masters[i]
		rruleProp := master.Props.Get(ical.PropRecurrenceRule)
		mStart, err := master.DateTimeStart(time.UTC)
		if err != nil {
			continue // skip events without start date
		}
		mEnd, _ := master.DateTimeEnd(time.UTC)
		mDuration := mEnd.Sub(mStart)
		if mDuration < 0 {
			mDuration = 0
		}
		masterWall := isWallProp(master.Props.Get(ical.PropDateTimeStart))

		// Determine the base timezone
		loc := time.UTC
		if dtstartProp := master.Props.Get(ical.PropDateTimeStart); dtstartProp != nil {
			if t, err := dtstartProp.DateTime(time.UTC); err == nil {
				loc = t.Location()
			}
		}

		// Detached overrides can move across either bound of the generated
		// prefix. Visit them independently and suppress their original beats.
		if upcoming > 0 && i == 0 {
			for _, rid := range overrideKeys {
				exc := exceptions[rid]
				if remainingInstances == 0 {
					return true
				}
				original, _ := time.Parse(RecurrenceIDLayout, rid)
				actualStart, actualEnd, wall := overrideAnchors(exc, original, mDuration, masterWall)
				if actualEnd.After(start) {
					emit(Occurrence{Start: actualStart, End: actualEnd, Wall: wall, RecurrenceID: rid, Master: master, Override: &exc})
				}
			}
		}

		if rruleProp == nil {
			// Single occurrence master
			rid := mStart.UTC().Format("20060102T150405Z")
			if remainingInstances > 0 && (upcoming > 0 || mStart.Before(end)) && mEnd.After(start) {
				var ok bool
				if exc, found := exceptions[rid]; found {
					if upcoming > 0 {
						continue
					}
					ok = emit(Occurrence{Start: mStart, End: mEnd, Wall: masterWall, RecurrenceID: rid, Master: master, Override: &exc})
				} else {
					ok = emit(Occurrence{Start: mStart, End: mEnd, Wall: masterWall, Master: master})
				}
				if !ok && upcoming == 0 {
					return // upcoming mode: the next master may still rank
				}
			}
			continue
		}

		// Expand RRULE
		rule, err := rrule.StrToRRule(rruleProp.Value)
		if err != nil {
			continue // skip invalid rules
		}
		rule.DTStart(mStart.In(loc))
		if upcoming > 0 {
			// Start the iterator close to the window instead of at DTSTART,
			// so a long-running dense series stays within the iteration cap.
			// Upcoming mode only: the listing and the alarm expansion
			// (seriesBeats) share the budget counted from DTSTART and must
			// keep agreeing on which beats exist.
			if ff := fastForwardDTStart(rule, mStart.In(loc), start.Add(-mDuration).In(loc)); !ff.Equal(mStart) {
				rule.DTStart(ff)
			}
		}

		// Collect EXDATEs as canonical UTC keys for this master. EXDATEKeys
		// understands comma-separated lists, TZID=, and VALUE=DATE forms.
		exMap := make(map[string]bool)
		for _, p := range master.Props["EXDATE"] {
			for _, key := range EXDATEKeys(&p, loc) {
				exMap[key] = true
			}
		}

		// Generate within range in the series timezone.
		// Widen the lower bound by the event duration so an occurrence that
		// STARTED before the window but is still running inside it is produced;
		// the overlap filter below discards any that don't actually intersect.
		// The iterator starts at DTSTART even for a much later window, so cap
		// both the scan and the number of returned instances.
		lower := start.Add(-mDuration).In(loc)
		upper := end.In(loc)
		next := rule.Iterator()
		generated := 0
		for {
			if remainingIterations == 0 || remainingInstances == 0 {
				// A cap ended the series early. Checked before the next
				// iteration, never after the last wanted beat: a series that
				// yields its count-th beat on the very last iteration is
				// complete (the walk breaks below first).
				incomplete = true
				break
			}
			remainingIterations--
			dt, ok := next()
			if !ok || (upcoming == 0 && dt.After(upper)) {
				break
			}
			if dt.Before(lower) {
				continue
			}
			dtUTC := dt.UTC()
			rid := dtUTC.Format("20060102T150405Z")

			if exMap[rid] {
				continue
			}

			if exc, ok := exceptions[rid]; ok {
				if upcoming > 0 {
					continue
				}
				// Use exception data
				tStart, tEnd, wall := overrideAnchors(exc, dt, mDuration, masterWall)

				if !tStart.Before(end) || !tEnd.After(start) {
					continue
				}
				if !emit(Occurrence{Start: tStart, End: tEnd, Wall: wall, RecurrenceID: rid, Master: master, Override: &exc}) {
					return
				}
			} else {
				// Keep only occurrences that actually overlap [start, end): the
				// widened lower bound can surface beats that ended before the
				// window opened.
				occEnd := dt.Add(mDuration)
				if (upcoming == 0 && !dt.Before(end)) || !occEnd.After(start) {
					continue
				}
				if !emit(Occurrence{Start: dt, End: occEnd, Wall: masterWall, RecurrenceID: rid, Master: master}) {
					if upcoming > 0 {
						break // the rest of this master ranks past the caller's page
					}
					return
				}
				generated++
				if generated == upcoming {
					break
				}
			}
		}
	}

	if upcoming > 0 && len(masters) > 0 {
		return incomplete
	}

	// Add any "stray" exceptions that weren't picked up by any master expansion
	// (This can happen if an exception's recurrence-id doesn't match expansion beats)
	for rid, e := range exceptions {
		if remainingInstances == 0 {
			break
		}
		if !emitted[rid] {
			tStart, _ := e.DateTimeStart(time.UTC)
			tEnd, _ := e.DateTimeEnd(time.UTC)
			if (upcoming > 0 || tStart.Before(end)) && tEnd.After(start) {
				e := e
				// Upcoming mode: strays come in map order, so a false from fn
				// cannot end the walk (a later stray may still rank).
				if !emit(Occurrence{Start: tStart, End: tEnd, Wall: isWallProp(e.Props.Get(ical.PropDateTimeStart)), RecurrenceID: rid, Override: &e}) && upcoming == 0 {
					return
				}
			}
		}
	}
	return incomplete || remainingInstances == 0
}

// overrideAnchors is the start and end of a series occurrence that an override
// replaces: the override's DTSTART, else the occurrence's own time (ridTime);
// the override's DTEND, else start plus the master's duration. wall reports a
// floating/DATE start. The relative alarms of forEachOccurrence and the
// absolute alarms of expandEventAlarms both use it, so they cannot drift.
func overrideAnchors(exc ical.Event, ridTime time.Time, masterDuration time.Duration, masterWall bool) (start, end time.Time, wall bool) {
	startProp := exc.Props.Get(ical.PropDateTimeStart)
	start, wall = ridTime, masterWall
	if startProp != nil {
		start, _ = startProp.DateTime(time.UTC)
		wall = isWallProp(startProp)
	}
	end = start.Add(masterDuration)
	if endProp := exc.Props.Get(ical.PropDateTimeEnd); endProp != nil {
		end, _ = endProp.DateTime(time.UTC)
	}
	return start, end, wall
}

// ExpandRecurringEvent expands a recurring event into instances within a time range
func ExpandRecurringEvent(obj *CalendarObject, start, end time.Time) ([]EventInstance, error) {
	cal, err := ical.NewDecoder(strings.NewReader(obj.ICalData)).Decode()
	if err != nil {
		return nil, fmt.Errorf("failed to parse iCalendar data: %w", err)
	}

	widenOneDayEvents(cal)
	var instances []EventInstance
	forEachOccurrence(cal, start, end, func(o Occurrence) bool {
		instances = append(instances, ToEventInstance(obj, o.Start, o.End, o.RecurrenceID, o.Master, o.Override))
		return true
	})
	return instances, nil
}

// ToEventInstance converts a CalendarObject to an EventInstance, with optional property overrides from a VEVENT component
func ToEventInstance(obj *CalendarObject, start, end time.Time, recurrenceID string, master *ical.Event, override *ical.Event) EventInstance {
	inst := EventInstance{
		Event:        obj,
		ID:           obj.UUID,
		CalendarID:   obj.CalendarID,
		UID:          obj.UID,
		Summary:      obj.Summary,
		Description:  obj.Description,
		Location:     obj.Location,
		Start:        start,
		End:          end,
		IsAllDay:     obj.IsAllDay,
		RecurrenceID: recurrenceID,
	}

	// Use master properties if available. Text is unescaped (text.go), like
	// the denormalized columns above.
	if master != nil {
		if p := master.Props.Get(ical.PropSummary); p != nil {
			inst.Summary = UnescapeText(p.Value)
		}
		if p := master.Props.Get(ical.PropDescription); p != nil {
			inst.Description = UnescapeText(p.Value)
		}
		if p := master.Props.Get(ical.PropLocation); p != nil {
			inst.Location = UnescapeText(p.Value)
		}
	}

	// Alarms come from the override when present, else the master: the
	// components are already decoded, so this costs no extra parse.
	if override != nil {
		inst.Alarms = ParseAlarms(override.Component)
	} else if master != nil {
		inst.Alarms = ParseAlarms(master.Component)
	}

	// Override with exception properties
	if override != nil {
		if p := override.Props.Get(ical.PropSummary); p != nil {
			inst.Summary = UnescapeText(p.Value)
		}
		if p := override.Props.Get(ical.PropDescription); p != nil {
			inst.Description = UnescapeText(p.Value)
		}
		if p := override.Props.Get(ical.PropLocation); p != nil {
			inst.Location = UnescapeText(p.Value)
		}
		inst.IsException = true
	}

	return inst
}

// EventAlarms decodes the object's iCalendar data and reads the VALARMs of its
// master VEVENT (the first one without RECURRENCE-ID, else the first). Nil when
// the data does not decode or holds no VEVENT. For an object that is not
// expanded (a plain event, the single-event routes).
func (o *CalendarObject) EventAlarms() []AlarmSpec {
	cal, err := ical.NewDecoder(strings.NewReader(o.ICalData)).Decode()
	if err != nil {
		return nil
	}
	var first *ical.Component
	for _, child := range cal.Children {
		if child.Name != ical.CompEvent {
			continue
		}
		if child.Props.Get(ical.PropRecurrenceID) == nil {
			return ParseAlarms(child)
		}
		if first == nil {
			first = child
		}
	}
	return ParseAlarms(first)
}
