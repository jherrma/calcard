package mcp

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/jherrma/caldav-server/internal/domain/calendar"
	eventuc "github.com/jherrma/caldav-server/internal/usecase/event"
	searchuc "github.com/jherrma/caldav-server/internal/usecase/search"
)

// maxEventResults caps how many occurrences a single tool call returns.
//
// A model pays for every token it reads, and an unbounded expansion of a daily
// series over a five-year window is both useless to it and a way to exhaust the
// server. Truncation is always reported in the payload (`truncated`), never
// silent — a silently short list reads as "that's everything".
const maxEventResults = 200

// calendarView is how a calendar is rendered to the model.
type calendarView struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Color       string `json:"color,omitempty"`
	Timezone    string `json:"timezone,omitempty"`
	// EventCount is always present in a listing (where 0 means empty). It is a
	// pointer so the collection tools can leave it out: update_calendar's use
	// case does not count events, and reporting 0 there would be false.
	EventCount *int64 `json:"event_count,omitempty"`
	// Kind is "events" (a calendar), "tasks" (a task list, which stores no
	// events) or "both" — the same derived value the REST calendar list
	// reports (#170). Without it a task list reads like an empty calendar.
	Kind string `json:"kind"`
	// Permission is "owner", "read" or "read-write". The model needs it to
	// know a write will be refused before attempting it.
	Permission string `json:"permission"`
	Shared     bool   `json:"shared"`
	OwnerName  string `json:"owner_name,omitempty"`
}

// eventView is how an occurrence is rendered to the model.
type eventView struct {
	ID          string `json:"id"`
	CalendarID  string `json:"calendar_id"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Location    string `json:"location,omitempty"`
	Start       string `json:"start"`
	End         string `json:"end"`
	AllDay      bool   `json:"all_day"`
	// RecurrenceID identifies WHICH occurrence of a recurring series this is.
	// Editing or deleting a single occurrence requires passing it back, so it
	// is surfaced rather than hidden.
	RecurrenceID string `json:"recurrence_id,omitempty"`
	Recurring    bool   `json:"recurring"`
}

func (s *Server) registerCalendarTools() {
	s.register(Tool{
		Name: "list_calendars",
		Description: "List the calendars the signed-in user can see, including calendars shared " +
			"with them. Returns each calendar's id (a UUID, required by every other calendar " +
			"tool), name, colour, timezone, event count, kind (events, tasks for a task list " +
			"that holds no events, or both) and the caller's permission on it. The tasks of the " +
			"task lists (kind tasks or both) are read with list_tasks.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`),
	}, s.toolListCalendars)

	s.register(Tool{
		Name: "get_events",
		Description: "List events in one calendar. Recurring series are expanded into their " +
			"individual occurrences within the window. The end of an event is exclusive: an " +
			"all-day event of one day ends on the next day. start and end are optional and independent: " +
			"leaving one out leaves that side open, leaving out both reads the whole calendar. " +
			"At most 200 occurrences are returned, the earliest first; truncated is true when " +
			"there are more, which is always so for a series that never ends when end is left out. " +
			"Pass a window whenever the question has one; for what comes next pass start. Tasks " +
			"are never returned: a task list (kind tasks) has no events, use list_tasks.",
		InputSchema: json.RawMessage(`{
  "type": "object",
  "properties": {
    "calendar_id": {"type": "string", "description": "Calendar UUID from list_calendars"},
    "start": {"type": "string", "description": "Window start, RFC 3339 (e.g. 2026-03-01T00:00:00Z) or YYYY-MM-DD. Omit for no lower limit"},
    "end": {"type": "string", "description": "Window end (exclusive), RFC 3339 or YYYY-MM-DD. Omit for no upper limit"}
  },
  "required": ["calendar_id"],
  "additionalProperties": false
}`),
	}, s.toolGetEvents)

	s.register(Tool{
		Name: "create_event",
		Description: "Create an event in a calendar. Times are RFC 3339; include an offset or a " +
			"trailing Z so the event lands in the intended zone. For an all-day event set " +
			"all_day true and pass dates; its end is exclusive, the day after the last day: " +
			"start 2026-03-06 with end 2026-03-07 lasts one day, and so does an end equal to " +
			"start. The dates of an all-day event are kept as written, whatever the offset or " +
			"timezone. Only a calendar of kind events or both takes events: a " +
			"task list (kind tasks) refuses events; to-dos go there with create_task.",
		InputSchema: json.RawMessage(`{
  "type": "object",
  "properties": {
    "calendar_id": {"type": "string", "description": "Calendar UUID from list_calendars"},
    "title": {"type": "string", "description": "Event title (iCalendar SUMMARY)"},
    "start": {"type": "string", "description": "Start, RFC 3339 or YYYY-MM-DD for all-day"},
    "end": {"type": "string", "description": "End, RFC 3339 or YYYY-MM-DD for all-day. Exclusive: for all-day the day after the last day (the start date itself also means one day)"},
    "description": {"type": "string"},
    "location": {"type": "string"},
    "all_day": {"type": "boolean", "description": "Defaults to false"},
    "timezone": {"type": "string", "description": "IANA timezone, e.g. Europe/Berlin. Defaults to the calendar's timezone. Does not affect the dates of an all-day event"}
  },
  "required": ["calendar_id", "title", "start", "end"],
  "additionalProperties": false
}`),
	}, s.toolCreateEvent)

	s.register(Tool{
		Name: "update_event",
		Description: "Update an event. Only the fields you pass are changed; omitted fields keep " +
			"their stored value. For an all-day event pass start and end as dates (YYYY-MM-DD); " +
			"they are kept as written, whatever the offset or timezone. For one occurrence of a recurring series pass its recurrence_id " +
			"and scope \"this\".",
		InputSchema: json.RawMessage(`{
  "type": "object",
  "properties": {
    "event_id": {"type": "string", "description": "Event UUID from get_events or search_events"},
    "title": {"type": "string"},
    "description": {"type": "string"},
    "location": {"type": "string"},
    "start": {"type": "string", "description": "RFC 3339, or YYYY-MM-DD for an all-day event"},
    "end": {"type": "string", "description": "RFC 3339, or YYYY-MM-DD for an all-day event. Exclusive: for an all-day event the day after its last day (the start date itself also means one day)"},
    "all_day": {"type": "boolean"},
    "timezone": {"type": "string", "description": "IANA timezone. Does not affect the dates of an all-day event"},
    "recurrence_id": {"type": "string", "description": "Occurrence to edit, from get_events"},
    "scope": {"type": "string", "enum": ["this", "this_and_future", "all"], "description": "Which occurrences the edit applies to. Defaults to all"}
  },
  "required": ["event_id"],
  "additionalProperties": false
}`),
	}, s.toolUpdateEvent)

	s.register(Tool{
		Name: "delete_event",
		Description: "Delete an event. For a recurring series, deleting without a recurrence_id " +
			"removes the whole series; pass recurrence_id with scope \"this\" to remove a single " +
			"occurrence.",
		InputSchema: json.RawMessage(`{
  "type": "object",
  "properties": {
    "event_id": {"type": "string", "description": "Event UUID"},
    "recurrence_id": {"type": "string", "description": "Occurrence to delete, from get_events"},
    "scope": {"type": "string", "enum": ["this", "all"], "description": "Defaults to all"}
  },
  "required": ["event_id"],
  "additionalProperties": false
}`),
	}, s.toolDeleteEvent)

	s.register(Tool{
		Name: "search_events",
		Description: "Full-text search over the title, location and description of events in every " +
			"calendar the user can read, owned and shared. There is no implicit date bound, so " +
			"past events are found too; pass start/end only to restrict the window. Each matching " +
			"recurring series is returned once.",
		InputSchema: json.RawMessage(`{
  "type": "object",
  "properties": {
    "query": {"type": "string", "description": "Search text, at least 2 characters"},
    "start": {"type": "string", "description": "Optional lower bound, RFC 3339"},
    "end": {"type": "string", "description": "Optional upper bound, RFC 3339"},
    "limit": {"type": "integer", "description": "Maximum matches, default 20, max 100"}
  },
  "required": ["query"],
  "additionalProperties": false
}`),
	}, s.toolSearchEvents)
}

// permissionLabel renders a calendar permission the way the REST list endpoint
// does, so a model comparing the two surfaces sees one vocabulary.
func permissionLabel(p calendar.CalendarPermission) string {
	switch p {
	case calendar.PermissionOwner:
		return "owner"
	case calendar.PermissionReadWrite:
		return "read-write"
	case calendar.PermissionRead:
		return "read"
	default:
		return "none"
	}
}

func (s *Server) toolListCalendars(cc *callContext, args json.RawMessage) (*toolCallResult, *RPCError) {
	if bad := decodeArgs(args, &struct{}{}); bad != nil {
		return bad, nil
	}
	listing, err := s.calendarListing(cc)
	if err != nil {
		return toolInternalError("list_calendars", err), nil
	}
	return jsonText(listing)
}

// calendarListing is the payload of list_calendars and of the calendars://list
// resource alike, so the two can never drift apart.
func (s *Server) calendarListing(cc *callContext) (map[string]interface{}, error) {
	cals, err := s.deps.CalendarList.Execute(cc.ctx, cc.userID)
	if err != nil {
		return nil, err
	}

	views := make([]calendarView, 0, len(cals))
	for _, c := range cals {
		count := c.EventCount
		v := calendarView{
			ID:          c.UUID,
			Name:        c.Name,
			Description: c.Description,
			Color:       c.Color,
			Timezone:    c.Timezone,
			EventCount:  &count,
			Kind:        c.Kind,
			Permission:  c.Permission,
			Shared:      c.Shared,
		}
		if c.Owner != nil {
			v.OwnerName = c.Owner.DisplayName
		}
		views = append(views, v)
	}
	return map[string]interface{}{"calendars": views, "count": len(views)}, nil
}

func (s *Server) toolGetEvents(cc *callContext, args json.RawMessage) (*toolCallResult, *RPCError) {
	var in struct {
		CalendarID string `json:"calendar_id"`
		Start      string `json:"start"`
		End        string `json:"end"`
	}
	if bad := decodeArgs(args, &in); bad != nil {
		return bad, nil
	}

	calID, perm := s.resolveCalendar(cc, in.CalendarID)
	if perm == calendar.PermissionNone {
		return calendarNotReadable(in.CalendarID), nil
	}

	var start, end time.Time
	if in.Start != "" {
		t, err := parseTime("start", in.Start)
		if err != nil {
			return errorResult(err.Error()), nil
		}
		start = t
	}
	if in.End != "" {
		t, err := parseTime("end", in.End)
		if err != nil {
			return errorResult(err.Error()), nil
		}
		end = t
	}
	if !start.IsZero() && !end.IsZero() && end.Before(start) {
		return errorResult("end must not be before start."), nil
	}

	instances, truncated, err := s.deps.EventList.ExecuteFirst(cc.ctx, eventuc.ListEventsInput{
		CalendarID: calID,
		Start:      start,
		End:        end,
	}, maxEventResults)
	if err != nil {
		return toolInternalError("get_events", err), nil
	}

	views := make([]eventView, 0, len(instances))
	for _, inst := range instances {
		views = append(views, eventViewFromInstance(inst, in.CalendarID))
	}
	out := map[string]interface{}{
		"events":      views,
		"count":       len(views),
		"calendar_id": in.CalendarID,
	}
	if truncated {
		out["truncated"] = true
		out["note"] = "More events exist than were returned (the earliest come first); pass a later start or a narrower window for the rest."
	}
	return jsonText(out)
}

// eventViewFromInstance renders one expanded occurrence. calendarUUID is passed
// in because EventInstance carries only the numeric calendar id, and the model
// must never be handed an identifier it cannot pass back.
func eventViewFromInstance(inst calendar.EventInstance, calendarUUID string) eventView {
	v := eventView{
		ID:           inst.ID,
		CalendarID:   calendarUUID,
		Title:        inst.Summary,
		Description:  inst.Description,
		Location:     inst.Location,
		Start:        inst.Start.Format(time.RFC3339),
		End:          inst.End.Format(time.RFC3339),
		AllDay:       inst.IsAllDay,
		RecurrenceID: inst.RecurrenceID,
	}
	if inst.Event != nil {
		v.Recurring = inst.Event.RecurrenceEndTime != nil
	}
	return v
}

// eventViewFromObject renders a stored event (the shape a write returns).
func eventViewFromObject(obj *calendar.CalendarObject, calendarUUID string) eventView {
	v := eventView{
		ID:          obj.UUID,
		CalendarID:  calendarUUID,
		Title:       obj.Summary,
		Description: obj.Description,
		Location:    obj.Location,
		AllDay:      obj.IsAllDay,
		Recurring:   obj.RecurrenceEndTime != nil,
	}
	if obj.StartTime != nil {
		v.Start = obj.StartTime.Format(time.RFC3339)
	}
	if obj.EndTime != nil {
		v.End = obj.EndTime.Format(time.RFC3339)
	}
	return v
}

func (s *Server) toolCreateEvent(cc *callContext, args json.RawMessage) (*toolCallResult, *RPCError) {
	var in struct {
		CalendarID  string `json:"calendar_id"`
		Title       string `json:"title"`
		Start       string `json:"start"`
		End         string `json:"end"`
		Description string `json:"description"`
		Location    string `json:"location"`
		AllDay      bool   `json:"all_day"`
		Timezone    string `json:"timezone"`
	}
	if bad := decodeArgs(args, &in); bad != nil {
		return bad, nil
	}
	if in.Title == "" {
		return errorResult("title is required."), nil
	}

	calID, perm := s.resolveCalendar(cc, in.CalendarID)
	if perm == calendar.PermissionNone {
		return calendarNotReadable(in.CalendarID), nil
	}
	if !canWriteCalendar(perm) {
		return errorResult("You have read-only access to that calendar, so events cannot be created in it."), nil
	}

	start, err := parseTime("start", in.Start)
	if err != nil {
		return errorResult(err.Error()), nil
	}
	end, err := parseTime("end", in.End)
	if err != nil {
		return errorResult(err.Error()), nil
	}

	obj, err := s.deps.EventCreate.Execute(cc.ctx, eventuc.CreateEventInput{
		CalendarID:  calID,
		Summary:     in.Title,
		Description: in.Description,
		Location:    in.Location,
		Start:       start,
		End:         end,
		IsAllDay:    in.AllDay,
		Timezone:    in.Timezone,
	})
	if err != nil {
		if errors.Is(err, eventuc.ErrInvalidInput) {
			return errorResult(err.Error()), nil
		}
		return toolInternalError("create_event", err), nil
	}

	return jsonText(map[string]interface{}{
		"created": true,
		"event":   eventViewFromObject(obj, in.CalendarID),
	})
}

func (s *Server) toolUpdateEvent(cc *callContext, args json.RawMessage) (*toolCallResult, *RPCError) {
	var in struct {
		EventID      string  `json:"event_id"`
		Title        *string `json:"title"`
		Description  *string `json:"description"`
		Location     *string `json:"location"`
		Start        *string `json:"start"`
		End          *string `json:"end"`
		AllDay       *bool   `json:"all_day"`
		Timezone     *string `json:"timezone"`
		RecurrenceID string  `json:"recurrence_id"`
		Scope        string  `json:"scope"`
	}
	if bad := decodeArgs(args, &in); bad != nil {
		return bad, nil
	}

	obj, perm := s.eventPermission(cc, in.EventID)
	if perm == calendar.PermissionNone {
		return eventNotReadable(in.EventID), nil
	}
	if !canWriteCalendar(perm) {
		return errorResult("You have read-only access to the calendar holding that event."), nil
	}

	scope := in.Scope
	if scope == "" {
		scope = "all"
	}
	// As in the use case: all_day applies to the whole series only.
	allDay := obj.IsAllDay
	if in.AllDay != nil && scope == "all" {
		allDay = *in.AllDay
	}

	// Validate the timestamps here rather than letting them through as opaque
	// strings: the use case takes ISO strings, so a typo would otherwise
	// surface as a generic parse failure with no indication of which field.
	// A plain date is for all-day events: a timed one would silently move to
	// midnight UTC.
	for field, value := range map[string]*string{"start": in.Start, "end": in.End} {
		if value == nil || *value == "" {
			continue
		}
		if _, err := time.Parse(time.RFC3339, *value); err == nil {
			continue
		}
		if !allDay {
			return errorResult(field + " must be an RFC 3339 timestamp (a plain date is only for an all-day event), got " + *value), nil
		}
		t, err := parseTime(field, *value)
		if err != nil {
			return errorResult(err.Error()), nil
		}
		*value = t.Format(time.RFC3339)
	}

	updated, err := s.deps.EventUpdate.Execute(cc.ctx, eventuc.UpdateEventInput{
		UUID:         in.EventID,
		Summary:      in.Title,
		Description:  in.Description,
		Location:     in.Location,
		Start:        in.Start,
		End:          in.End,
		IsAllDay:     in.AllDay,
		Timezone:     in.Timezone,
		RecurrenceID: in.RecurrenceID,
		Scope:        scope,
	})
	if err != nil {
		// The object became a task after eventPermission looked (a CalDAV
		// PUT keeps the UUID): still an unknown event (#170).
		if errors.Is(err, eventuc.ErrNotFound) {
			return eventNotReadable(in.EventID), nil
		}
		if errors.Is(err, eventuc.ErrInvalidInput) {
			return errorResult(err.Error()), nil
		}
		return toolInternalError("update_event", err), nil
	}

	calUUID := s.calendarUUID(cc, obj.CalendarID)
	return jsonText(map[string]interface{}{
		"updated": true,
		"event":   eventViewFromObject(updated, calUUID),
	})
}

func (s *Server) toolDeleteEvent(cc *callContext, args json.RawMessage) (*toolCallResult, *RPCError) {
	var in struct {
		EventID      string `json:"event_id"`
		RecurrenceID string `json:"recurrence_id"`
		Scope        string `json:"scope"`
	}
	if bad := decodeArgs(args, &in); bad != nil {
		return bad, nil
	}

	_, perm := s.eventPermission(cc, in.EventID)
	if perm == calendar.PermissionNone {
		return eventNotReadable(in.EventID), nil
	}
	if !canWriteCalendar(perm) {
		return errorResult("You have read-only access to the calendar holding that event."), nil
	}

	scope := in.Scope
	if scope == "" {
		scope = "all"
	}

	if err := s.deps.EventDelete.Execute(cc.ctx, in.EventID, scope, in.RecurrenceID); err != nil {
		if errors.Is(err, eventuc.ErrNotFound) {
			return eventNotReadable(in.EventID), nil
		}
		if errors.Is(err, eventuc.ErrInvalidInput) {
			return errorResult(err.Error()), nil
		}
		return toolInternalError("delete_event", err), nil
	}

	return jsonText(map[string]interface{}{
		"deleted":  true,
		"event_id": in.EventID,
		"scope":    scope,
	})
}

func (s *Server) toolSearchEvents(cc *callContext, args json.RawMessage) (*toolCallResult, *RPCError) {
	var in struct {
		Query string `json:"query"`
		Start string `json:"start"`
		End   string `json:"end"`
		Limit int    `json:"limit"`
	}
	if bad := decodeArgs(args, &in); bad != nil {
		return bad, nil
	}
	if len(in.Query) < searchuc.MinQueryLength {
		return errorResult("query must be at least 2 characters."), nil
	}

	input := searchuc.Input{
		UserID: cc.userID,
		Query:  in.Query,
		Types:  []string{searchuc.TypeEvents},
		Limit:  in.Limit,
		Now:    cc.now,
	}
	if in.Start != "" {
		t, err := parseTime("start", in.Start)
		if err != nil {
			return errorResult(err.Error()), nil
		}
		input.Start = &t
	}
	if in.End != "" {
		t, err := parseTime("end", in.End)
		if err != nil {
			return errorResult(err.Error()), nil
		}
		input.End = &t
	}

	out, err := s.deps.Search.Execute(cc.ctx, input)
	if err != nil {
		return toolInternalError("search_events", err), nil
	}

	views := make([]map[string]interface{}, 0, len(out.Events.Items))
	for _, hit := range out.Events.Items {
		views = append(views, map[string]interface{}{
			"event":          eventViewFromInstance(hit.Instance, hit.CalendarUUID),
			"calendar_name":  hit.CalendarName,
			"calendar_id":    hit.CalendarUUID,
			"calendar_color": hit.CalendarColor,
		})
	}

	return jsonText(map[string]interface{}{
		"query":    out.Query,
		"matches":  views,
		"count":    out.Events.Count,
		"has_more": out.Events.HasMore,
	})
}

// calendarUUID maps a numeric calendar id back to the UUID the model uses.
// A lookup failure yields "" rather than an error: the write it accompanies has
// already succeeded, and failing the call at that point would tell the model
// the opposite of what happened.
func (s *Server) calendarUUID(cc *callContext, calendarID uint) string {
	cal, err := s.deps.CalendarRepo.GetByID(cc.ctx, calendarID)
	if err != nil || cal == nil {
		return ""
	}
	return cal.UUID
}
