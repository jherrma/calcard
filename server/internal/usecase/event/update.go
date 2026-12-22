package event

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-ical"
	"github.com/jherrma/caldav-server/internal/domain/calendar"
	"github.com/jherrma/caldav-server/internal/usecase/ownerzone"
	"github.com/teambition/rrule-go"
)

type UpdateEventInput struct {
	UUID        string
	Summary     *string
	Description *string
	Location    *string
	Start       *string // ISO 8601
	End         *string // ISO 8601
	IsAllDay    *bool
	// Recurrence carries the raw recurrence rule (UNTIL still in its RFC 3339
	// form). The RRULE string is rendered here, once obj.IsAllDay is resolved,
	// so a partial update that omits all_day still emits an UNTIL value type
	// matching DTSTART (issue #118). A nil pointer leaves the stored RRULE
	// untouched.
	Recurrence   *calendar.RecurrenceRule
	Timezone     *string
	RecurrenceID string // Specific instance to update (RFC 5545 format, e.g., 20230101T100000Z)
	Scope        string // this, this_and_future, all
	// Reminders (#169): nil leaves the VALARMs untouched, a pointer to an empty
	// slice removes every editable VALARM of the target component, a non-empty
	// slice is the desired multiset of editable reminders.
	Reminders *[]calendar.ReminderInput
}

type UpdateEventUseCase struct {
	calendarRepo calendar.CalendarRepository
	zones        ownerzone.Source
}

// WithOwnerZones sets the resolver of the calendar owner's time zone, used to
// shift the absolute reminders of an all-day event whose date moves (#169, spec
// §7.5 step 4). Without one the shift counts whole UTC days.
func (uc *UpdateEventUseCase) WithOwnerZones(z ownerzone.Source) *UpdateEventUseCase {
	uc.zones = z
	return uc
}

func NewUpdateEventUseCase(calendarRepo calendar.CalendarRepository) *UpdateEventUseCase {
	return &UpdateEventUseCase{calendarRepo: calendarRepo}
}

func (uc *UpdateEventUseCase) Execute(ctx context.Context, input UpdateEventInput) (*calendar.CalendarObject, error) {
	// A task is ErrNotFound (#170), checked before the calendar's component
	// set: a task in a task list is an unknown event, not a refused write.
	obj, err := loadEvent(ctx, uc.calendarRepo, input.UUID)
	if err != nil {
		return nil, err
	}
	// Rewriting an event in a calendar that does not store events is refused
	// like a create (#170), as a DAV PUT of it would be. Deleting it stays
	// possible.
	evCal, err := requireEventCalendar(ctx, uc.calendarRepo, obj.CalendarID)
	if err != nil {
		return nil, err
	}

	cal, err := ical.NewDecoder(strings.NewReader(obj.ICalData)).Decode()
	if err != nil {
		return nil, fmt.Errorf("failed to parse iCalendar data: %w", err)
	}

	if len(cal.Events()) == 0 {
		return nil, fmt.Errorf("no VEVENT found in iCalendar data")
	}

	// Find or create the target event component based on scope
	var targetEvent *ical.Event
	allEvents := cal.Events()
	// createdTarget: the edit built a new override or master (scope this /
	// this_and_future), which is a change whatever the reminders say.
	createdTarget := false
	if input.Reminders != nil {
		if err := calendar.CheckReminderShape(*input.Reminders); err != nil {
			return nil, invalidInput(err)
		}
	}

	if input.Scope == "this" && input.RecurrenceID != "" {
		// Normalize the requested instance to a canonical UTC key so an
		// exception stored with a TZID= or floating RECURRENCE-ID still matches.
		occStart, err := calendar.ParseRecurrenceIDString(input.RecurrenceID)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
		wantKey := occStart.UTC().Format(calendar.RecurrenceIDLayout)
		docLoc := seriesLocation(allEvents)

		// Look for an existing exception with this RECURRENCE-ID
		for i := range allEvents {
			rid := allEvents[i].Props.Get(ical.PropRecurrenceID)
			if rid == nil {
				continue
			}
			key, err := calendar.RecurrenceIDKeyFromProp(rid, docLoc)
			if err != nil {
				// Can't read this exception's RECURRENCE-ID, so we can't
				// confidently match it to the requested instance — skip
				// it rather than pretend the raw value is canonical. A new
				// canonical exception is created below if none matches.
				continue
			}
			if key == wantKey {
				targetEvent = &allEvents[i]
				break
			}
		}

		if targetEvent == nil {
			// Create a new exception component, copying base props from the
			// series master (scan for the RECURRENCE-ID-less component; an
			// override may precede it). Fall back to the first component only
			// when the object contains no true master.
			master := masterEvent(allEvents)
			if master == nil {
				master = &allEvents[0]
			}
			event := ical.NewEvent()
			event.Props.SetText(ical.PropUID, obj.UID)
			// RFC 5545: RECURRENCE-ID's value type must match the series'
			// DTSTART. An all-day (VALUE=DATE) series needs a VALUE=DATE
			// RECURRENCE-ID; a UTC DATE-TIME here makes strict clients (Apple,
			// DAVx5) ignore the exception.
			if obj.IsAllDay {
				event.Props.SetDate(ical.PropRecurrenceID, occStart)
			} else {
				event.Props.Set(&ical.Prop{
					Name:  ical.PropRecurrenceID,
					Value: input.RecurrenceID,
				})
			}
			if p := master.Props.Get(ical.PropSummary); p != nil {
				event.Props.Set(p)
			}
			if p := master.Props.Get(ical.PropDescription); p != nil {
				event.Props.Set(p)
			}
			if p := master.Props.Get(ical.PropLocation); p != nil {
				event.Props.Set(p)
			}
			// Default the exception's DTSTART/DTEND to its own occurrence time
			// (RECURRENCE-ID + the master's duration) so a summary-only edit
			// keeps this instance in place instead of snapping to the series'
			// first occurrence. input.Start/End (handled below) still override.
			occDuration := time.Hour
			if mStart, err := master.DateTimeStart(time.UTC); err == nil {
				if mEnd, err := master.DateTimeEnd(time.UTC); err == nil && mEnd.After(mStart) {
					occDuration = mEnd.Sub(mStart)
				}
			}
			if obj.IsAllDay {
				event.Props.SetDate(ical.PropDateTimeStart, occStart)
				event.Props.SetDate(ical.PropDateTimeEnd, occStart.Add(occDuration))
			} else {
				event.Props.SetDateTime(ical.PropDateTimeStart, occStart)
				event.Props.SetDateTime(ical.PropDateTimeEnd, occStart.Add(occDuration))
			}
			copyRelativeAlarms(master.Component, event.Component)
			cal.Children = append(cal.Children, event.Component)
			targetEvent = event
			createdTarget = true
		}
	} else if input.Scope == "this_and_future" && input.RecurrenceID != "" {
		// SPLIT SERIES:
		var originalRRule string
		// 1. Find the current master series
		var master *ical.Event
		for i := range allEvents {
			if allEvents[i].Props.Get(ical.PropRecurrenceID) == nil {
				master = &allEvents[i]
				break
			}
		}
		if master == nil {
			return nil, fmt.Errorf("master event not found for split")
		}

		// 2. Format split time for UNTIL (one second before split). Fail loudly
		// on an unparseable RECURRENCE-ID rather than splitting at the zero time
		// (which would write UNTIL=0001-… and wipe the series). The helper also
		// accepts the VALUE=DATE form, so all-day splits work.
		splitTime, err := calendar.ParseRecurrenceIDString(input.RecurrenceID)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
		untilTime := splitTime.Add(-time.Second)
		untilStr := formatUntilBoundary(untilTime, obj.IsAllDay)

		// 3. Update old master with UNTIL
		rruleProp := master.Props.Get(ical.PropRecurrenceRule)
		if rruleProp != nil {
			// Capture original RRULE before modification
			originalRRule = rruleProp.Value

			// Remove existing UNTIL/COUNT if any and add new UNTIL
			parts := strings.Split(rruleProp.Value, ";")
			var newParts []string
			for _, p := range parts {
				if !strings.HasPrefix(p, "UNTIL=") && !strings.HasPrefix(p, "COUNT=") {
					newParts = append(newParts, p)
				}
			}
			newParts = append(newParts, "UNTIL="+untilStr)
			rruleProp.Value = strings.Join(newParts, ";")
		}

		// 4. Create NEW master series
		newMaster := ical.NewEvent()
		newMaster.Props.SetText(ical.PropUID, obj.UID)
		// Copy base props from old master
		if p := master.Props.Get(ical.PropSummary); p != nil {
			newMaster.Props.Set(p)
		}
		if p := master.Props.Get(ical.PropDescription); p != nil {
			newMaster.Props.Set(p)
		}
		if p := master.Props.Get(ical.PropLocation); p != nil {
			newMaster.Props.Set(p)
		}
		if originalRRule != "" {
			// Count how many instances the old (truncated) master produces
			// so the new master's COUNT can be reduced accordingly.
			oldMasterInstances := 0
			if mStart, err := master.DateTimeStart(time.UTC); err == nil {
				truncatedRule := master.Props.Get(ical.PropRecurrenceRule)
				if truncatedRule != nil {
					if r, err := rrule.StrToRRule(truncatedRule.Value); err == nil {
						r.DTStart(mStart)
						// Count instances up to a generous horizon.
						oldMasterInstances = len(r.Between(
							mStart.Add(-time.Second), splitTime, true))
					}
				}
			}

			// Build the new master's RRULE from the original, stripping
			// UNTIL (the new series runs from splitTime forward) and
			// adjusting COUNT so the total stays correct.
			parts := strings.Split(originalRRule, ";")
			var filtered []string
			for _, p := range parts {
				if strings.HasPrefix(p, "UNTIL=") {
					continue
				}
				if strings.HasPrefix(p, "COUNT=") && oldMasterInstances > 0 {
					if orig, err := strconv.Atoi(strings.TrimPrefix(p, "COUNT=")); err == nil {
						remaining := orig - oldMasterInstances
						if remaining < 1 {
							remaining = 1
						}
						filtered = append(filtered, fmt.Sprintf("COUNT=%d", remaining))
						continue
					}
				}
				filtered = append(filtered, p)
			}
			newMaster.Props.Set(&ical.Prop{
				Name:  ical.PropRecurrenceRule,
				Value: strings.Join(filtered, ";"),
			})
		}

		copyRelativeAlarms(master.Component, newMaster.Component)
		cal.Children = append(cal.Children, newMaster.Component)
		targetEvent = newMaster
		createdTarget = true

		// 4b. Ensure the new master has valid DTSTART/DTEND from the split point
		// so that if input.Start/End are nil, it still starts at the right place.
		mDuration := time.Hour
		if mStart, err := master.DateTimeStart(time.UTC); err == nil {
			if mEnd, err := master.DateTimeEnd(time.UTC); err == nil {
				mDuration = mEnd.Sub(mStart)
			}
		}
		if obj.IsAllDay {
			targetEvent.Props.SetDate(ical.PropDateTimeStart, splitTime)
			targetEvent.Props.SetDate(ical.PropDateTimeEnd, splitTime.Add(mDuration))
		} else {
			targetEvent.Props.SetDateTime(ical.PropDateTimeStart, splitTime)
			targetEvent.Props.SetDateTime(ical.PropDateTimeEnd, splitTime.Add(mDuration))
		}

		// 5. Cleanup future exceptions that belonged to the old series
		docLoc := seriesLocation(allEvents)
		var newChildren []*ical.Component
		for _, child := range cal.Children {
			keep := true
			if child.Name == "VEVENT" {
				if rid := child.Props.Get(ical.PropRecurrenceID); rid != nil {
					if t, err := rid.DateTime(docLoc); err == nil && !t.UTC().Before(splitTime) {
						keep = false // drop exceptions at/after the split
					}
					// On parse failure keep the component — never silently
					// drop an exception we can't read.
				}
				// Always keep masters (rid == nil) and past exceptions
			}
			if keep {
				newChildren = append(newChildren, child)
			}
		}
		cal.Children = newChildren

	} else {
		// Default to the master series (the RECURRENCE-ID-less component), not
		// blindly the first VEVENT — a DAV object may list an override first.
		targetEvent = masterEvent(allEvents)
		if targetEvent == nil {
			targetEvent = &allEvents[0]
		}
	}

	// Spec §7.5 step 1: the target's date before the field edits. A component
	// this request created has no earlier date and is never shifted.
	beforeDay, beforeAllDay := 0, false
	if !createdTarget {
		beforeDay, beforeAllDay = calendar.DatePropDay(targetEvent.Props.Get(ical.PropDateTimeStart))
	}

	if input.Summary != nil {
		// Denormalized obj.Summary is rederived by PopulateDenormFieldsFromICal
		// after re-encoding; only the iCal property needs setting here. The
		// API's text is plain: calendar.NewTextProp escapes it once, so an
		// event read over REST and sent back unchanged stays unchanged.
		targetEvent.Props.Set(calendar.NewTextProp(ical.PropSummary, *input.Summary))
	}

	if input.Description != nil {
		targetEvent.Props.Set(calendar.NewTextProp(ical.PropDescription, *input.Description))
	}

	if input.Location != nil {
		targetEvent.Props.Set(calendar.NewTextProp(ical.PropLocation, *input.Location))
	}

	// Determine current effective times
	effectiveStart := time.Now().UTC()
	if obj.StartTime != nil {
		effectiveStart = *obj.StartTime
	}
	if p := targetEvent.Props.Get(ical.PropDateTimeStart); p != nil {
		if t, err := p.DateTime(time.UTC); err == nil {
			effectiveStart = t
		}
	}

	effectiveEnd := effectiveStart.Add(time.Hour)
	if obj.EndTime != nil {
		effectiveEnd = *obj.EndTime
	}
	// The target's own end, also when it is a DURATION or the one day of a DATE
	// start without DTEND: obj.EndTime is the master's, wrong for an override.
	if t, err := targetEvent.DateTimeEnd(time.UTC); err == nil && !t.IsZero() {
		effectiveEnd = t
	}
	// A stored DATE is a calendar date without a zone, read above as UTC
	// midnight; converting it to a zone west of UTC would move it a day back.
	_, storedDates := calendar.DatePropDay(targetEvent.Props.Get(ical.PropDateTimeStart))

	if input.IsAllDay != nil {
		if input.Scope == "all" {
			obj.IsAllDay = *input.IsAllDay
		}
	}

	if input.Start != nil {
		if t, err := time.Parse(time.RFC3339, *input.Start); err == nil {
			effectiveStart = t
		} else {
			return nil, fmt.Errorf("%w: invalid start time format: %v", ErrInvalidInput, err)
		}
	}

	if input.End != nil {
		if t, err := time.Parse(time.RFC3339, *input.End); err == nil {
			effectiveEnd = t
		} else {
			return nil, fmt.Errorf("%w: invalid end time format: %v", ErrInvalidInput, err)
		}
	}

	// Convert times to the named IANA timezone so go-ical produces TZID parameters.
	// An all-day event keeps its dates, those sent as they are written (#317) and
	// those stored; only a stored time that becomes a date is read in the zone.
	if input.Timezone != nil {
		if loc, ok := calendar.LoadEventLocation(*input.Timezone); ok {
			if !obj.IsAllDay || (input.Start == nil && !storedDates) {
				effectiveStart = effectiveStart.In(loc)
			}
			if !obj.IsAllDay || (input.End == nil && !storedDates) {
				effectiveEnd = effectiveEnd.In(loc)
			}
		}
	}
	// A time that is not in a named IANA zone (an RFC 3339 offset, the DB or
	// time.Now() fallback) is stored in UTC rather than with an empty TZID or
	// TZID=Local (F22). All-day values keep their wall-clock date.
	if !obj.IsAllDay {
		effectiveStart = icalDateTime(effectiveStart)
		effectiveEnd = icalDateTime(effectiveEnd)
		if effectiveEnd.Before(effectiveStart) {
			return nil, errEndBeforeStart
		}
	} else if effectiveEnd, err = allDayEnd(effectiveStart, effectiveEnd); err != nil {
		return nil, err
	}

	// Always set DTSTART and DTEND on targetEvent to ensure they match obj.IsAllDay format.
	// An event stored via DAV may carry DURATION instead of DTEND; DTEND and DURATION cannot
	// coexist (go-ical's encoder rejects it), so drop any DURATION before writing DTEND.
	targetEvent.Props.Del(ical.PropDuration)
	if obj.IsAllDay {
		targetEvent.Props.SetDate(ical.PropDateTimeStart, effectiveStart)
		targetEvent.Props.SetDate(ical.PropDateTimeEnd, effectiveEnd)
	} else {
		targetEvent.Props.SetDateTime(ical.PropDateTimeStart, effectiveStart)
		targetEvent.Props.SetDateTime(ical.PropDateTimeEnd, effectiveEnd)
	}

	if input.Recurrence != nil {
		// RRULE usually only makes sense on the master event. Render UNTIL here,
		// against the now-resolved effective all-day state (obj.IsAllDay), rather
		// than in the handler: a partial update from an API/MCP client may omit
		// all_day, so the handler can't know the series' value type. The raw
		// recurrence still carries the sender's RFC 3339 offset at this point, so
		// an all-day UNTIL renders as the correct bare DATE (issue #118) — a day
		// that would be lost if we re-derived it from an already-UTC'd string.
		if input.Scope == "all" {
			rendered := input.Recurrence.ToRRule(obj.IsAllDay)
			if rendered == "" {
				targetEvent.Props.Del(ical.PropRecurrenceRule)
			} else {
				if _, err := rrule.StrToRRule(rendered); err != nil {
					return nil, fmt.Errorf("%w: invalid recurrence rule: %v", ErrInvalidInput, err)
				}
				targetEvent.Props.Set(&ical.Prop{
					Name:  ical.PropRecurrenceRule,
					Value: rendered,
				})
			}
		}
	}

	// Reminders (#169, spec §7.5): after the field edits and after the relative
	// VALARMs were copied into a new override or master. The range rules apply
	// only to entries that match no existing VALARM, so a kept reminder is never
	// refused. Nothing has been written yet, so a 400 writes nothing.
	var appended []*ical.Component
	if input.Reminders != nil {
		desired := *input.Reminders
		if err := calendar.CheckReminderRanges(
			calendar.UnmatchedReminders(targetEvent.Component, desired, calendar.ReminderKindEvent), effectiveStart); err != nil {
			return nil, invalidInput(err)
		}
		var changed bool
		changed, appended = calendar.ApplyReminders(targetEvent.Component, desired, calendar.ReminderKindEvent)
		if !changed && !createdTarget && onlyReminders(input) {
			// The same reminders as stored and nothing else to edit: write
			// nothing, so the ETag stays.
			return obj, nil
		}
	}

	// All-day date shift (D23, spec §7.5 step 4): REST and MCP only, a DAV PUT
	// never comes through here. The reminders this request appended are written
	// as sent and are not shifted.
	if beforeAllDay {
		if afterDay, afterAllDay := calendar.DatePropDay(targetEvent.Props.Get(ical.PropDateTimeStart)); afterAllDay && afterDay != beforeDay {
			ownerLoc, err := ownerzone.Load(ctx, uc.zones, evCal.UserID)
			if err != nil {
				return nil, err
			}
			skip := map[*ical.Component]bool{}
			for _, a := range appended {
				skip[a] = true
			}
			calendar.ShiftAbsoluteTriggers(targetEvent.Component, afterDay-beforeDay, ownerLoc, skip)
		}
	}

	// Update DTSTAMP. It must be UTC (RFC 5545 §3.8.7.2); go-ical writes a
	// time.Local value as DTSTAMP;TZID=Local:… (F04).
	targetEvent.Props.SetDateTime(ical.PropDateTimeStamp, time.Now().UTC())

	// Give every TZID now in use its VTIMEZONE and drop the ones no longer used
	// (a timezone change, a split series), RFC 5545 §3.2.19.
	calendar.SyncVTimezones(cal)

	// Regenerate ICalData
	var sb strings.Builder
	if err := ical.NewEncoder(&sb).Encode(cal); err != nil {
		return nil, fmt.Errorf("failed to encode iCalendar: %w", err)
	}
	obj.ICalData = sb.String()
	// Rederive all denormalized columns (incl. recurrence_end_time) and bump the
	// ETag so DAV clients re-fetch the edited event.
	if err := obj.PopulateDenormFieldsFromICal(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	obj.ETag = calendar.NewETag()

	err = uc.calendarRepo.UpdateCalendarObject(ctx, obj)
	if err != nil {
		return nil, err
	}

	return obj, nil
}

// onlyReminders reports that the request edits nothing but the reminders.
func onlyReminders(in UpdateEventInput) bool {
	return in.Summary == nil && in.Description == nil && in.Location == nil &&
		in.Start == nil && in.End == nil && in.IsAllDay == nil &&
		in.Recurrence == nil && in.Timezone == nil
}

// formatUntilBoundary formats an RRULE UNTIL value with the value type that
// RFC 5545 requires: UNTIL must match the series' DTSTART type. An all-day
// (VALUE=DATE) series gets a DATE UNTIL (20060102); a timed series gets a UTC
// DATE-TIME (20060102T150405Z). A mismatched type makes strict clients (Apple,
// DAVx5) reject the whole RRULE.
func formatUntilBoundary(t time.Time, allDay bool) string {
	if allDay {
		return t.UTC().Format("20060102")
	}
	return t.UTC().Format("20060102T150405Z")
}

// masterEvent returns the recurrence master — the first VEVENT with no
// RECURRENCE-ID. A DAV-written object may list an override (a component *with*
// RECURRENCE-ID) before the master, so we must scan rather than assume
// events[0] (mirrors delete.go). Returns nil if every component is an override.
func masterEvent(events []ical.Event) *ical.Event {
	for i := range events {
		if events[i].Props.Get(ical.PropRecurrenceID) == nil {
			return &events[i]
		}
	}
	return nil
}

// seriesLocation returns the base timezone of a recurring series — the
// location of the first master's DTSTART — defaulting to UTC. RECURRENCE-ID /
// EXDATE values written without an explicit TZID are interpreted in this zone.
func seriesLocation(events []ical.Event) *time.Location {
	for i := range events {
		if events[i].Props.Get(ical.PropRecurrenceID) != nil {
			continue
		}
		if p := events[i].Props.Get(ical.PropDateTimeStart); p != nil {
			if t, err := p.DateTime(time.UTC); err == nil {
				return t.Location()
			}
		}
		break
	}
	return time.UTC
}

// copyRelativeAlarms deep-copies the relative VALARMs of from into to, in
// document order (#169, spec Q2/§7.5). An override uses only its own VALARMs,
// so a freshly built override or split master would otherwise lose the series'
// reminders. Absolute triggers stay with the master (they fire once for the
// series) and an unparseable trigger delivers nothing either way. Copies share
// no maps or slices with the source.
func copyRelativeAlarms(from, to *ical.Component) {
	if from == nil || to == nil {
		return
	}
	specs := calendar.ParseAlarms(from)
	idx := 0
	for _, child := range from.Children {
		if child == nil || child.Name != ical.CompAlarm {
			continue
		}
		if idx < len(specs) && specs[idx].Relative {
			to.Children = append(to.Children, cloneComponent(child))
		}
		idx++
	}
}

func cloneComponent(c *ical.Component) *ical.Component {
	out := &ical.Component{Name: c.Name}
	if c.Props != nil {
		out.Props = make(ical.Props, len(c.Props))
		for k, list := range c.Props {
			cp := make([]ical.Prop, len(list))
			for i, p := range list {
				cp[i] = ical.Prop{Name: p.Name, Value: p.Value}
				if p.Params != nil {
					cp[i].Params = make(ical.Params, len(p.Params))
					for pk, pv := range p.Params {
						cp[i].Params[pk] = append([]string(nil), pv...)
					}
				}
			}
			out.Props[k] = cp
		}
	}
	for _, ch := range c.Children {
		if ch != nil {
			out.Children = append(out.Children, cloneComponent(ch))
		}
	}
	return out
}
