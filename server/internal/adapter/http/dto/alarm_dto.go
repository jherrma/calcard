package dto

import (
	"strings"
	"time"

	"github.com/jherrma/caldav-server/internal/domain/calendar"
	alarmuc "github.com/jherrma/caldav-server/internal/usecase/alarm"
)

// UpcomingAlarmResponse is one alarm of GET /api/v1/alarms/upcoming (#169, spec
// §7.1). Every nullable key is always present. Events fill Start/End (UTC) or
// StartDate for an all-day occurrence; tasks fill Due or DueDate (the
// TaskResponse shapes).
type UpcomingAlarmResponse struct {
	Key           string     `json:"key"`
	TriggerAt     time.Time  `json:"trigger_at"`
	UID           string     `json:"uid"`
	RecurrenceID  *string    `json:"recurrence_id"`
	AlarmIndex    int        `json:"alarm_index"`
	Action        string     `json:"action"`
	Description   *string    `json:"description"`
	ObjectType    string     `json:"object_type"`
	ObjectID      string     `json:"object_id"`
	CalendarID    uint       `json:"calendar_id"`
	CalendarUUID  string     `json:"calendar_uuid"`
	CalendarName  string     `json:"calendar_name"`
	CalendarColor string     `json:"calendar_color"`
	Summary       string     `json:"summary"`
	Location      string     `json:"location"`
	AllDay        bool       `json:"all_day"`
	Start         *time.Time `json:"start"`
	StartDate     *string    `json:"start_date"`
	End           *time.Time `json:"end"`
	Due           *time.Time `json:"due"`
	DueDate       *string    `json:"due_date"`
	// AddressBookUUID is set for a contact-date reminder (#254, object_type
	// "contact_date", object_id the contact's id), null otherwise.
	AddressBookUUID *string `json:"address_book_uuid"`
}

// UpcomingAlarmsResponse is the body of GET /api/v1/alarms/upcoming.
type UpcomingAlarmsResponse struct {
	Alarms     []UpcomingAlarmResponse `json:"alarms"`
	Count      int                     `json:"count"`
	From       time.Time               `json:"from"`
	Until      time.Time               `json:"until"`
	ServerTime time.Time               `json:"server_time"`
	Truncated  bool                    `json:"truncated"`
}

// NewUpcomingAlarmsResponse renders the use case's answer.
func NewUpcomingAlarmsResponse(out *alarmuc.UpcomingOutput) UpcomingAlarmsResponse {
	alarms := make([]UpcomingAlarmResponse, 0, len(out.Alarms))
	for _, a := range out.Alarms {
		alarms = append(alarms, newUpcomingAlarmResponse(a))
	}
	return UpcomingAlarmsResponse{
		Alarms:     alarms,
		Count:      len(alarms),
		From:       out.From.UTC(),
		Until:      out.Until.UTC(),
		ServerTime: out.ServerTime.UTC(),
		Truncated:  out.Truncated,
	}
}

func newUpcomingAlarmResponse(a alarmuc.Upcoming) UpcomingAlarmResponse {
	if cd := a.ContactDate; cd != nil {
		// A contact date (#254) is in no calendar: the calendar keys are
		// zero, the date is an all-day start_date.
		book, date := cd.AddressBookUUID, cd.Date
		r := UpcomingAlarmResponse{
			Key:             a.Key,
			TriggerAt:       a.TriggerAt.UTC(),
			UID:             a.UID,
			AlarmIndex:      a.Index,
			Action:          strings.ToLower(a.Action),
			ObjectType:      "contact_date",
			ObjectID:        cd.ContactUUID,
			Summary:         a.Summary,
			AllDay:          true,
			StartDate:       &date,
			AddressBookUUID: &book,
		}
		if a.Description != "" {
			d := a.Description
			r.Description = &d
		}
		return r
	}
	obj := a.Object
	r := UpcomingAlarmResponse{
		Key:           a.Key,
		TriggerAt:     a.TriggerAt.UTC(),
		UID:           a.UID,
		AlarmIndex:    a.Index,
		Action:        strings.ToLower(a.Action),
		ObjectType:    "event",
		ObjectID:      obj.UUID,
		CalendarID:    a.Calendar.ID,
		CalendarUUID:  a.Calendar.UUID,
		CalendarName:  a.Calendar.Name,
		CalendarColor: a.Calendar.Color,
		Summary:       a.Summary,
		Location:      a.Location,
		AllDay:        obj.IsAllDay,
	}
	if a.RecurrenceID != "" {
		rid := a.RecurrenceID
		r.RecurrenceID = &rid
	}
	if a.Description != "" {
		d := a.Description
		r.Description = &d
	}
	if obj.ComponentType == calendar.ComponentToDo {
		r.ObjectType = "task"
		r.Due, r.DueDate = instantOrDate(obj.DueAt, obj.IsAllDay)
		return r
	}
	start, end := &a.Start, &a.End
	if a.Start.IsZero() {
		// Start is zero only when the expansion set no anchors. For an override
		// that has a master it always does, so this is the fallback for: an
		// alarm that is not a series alarm (a plain object's, or a master's
		// absolute one, recurrence_id empty), which reports the object's own
		// start and end; and an override with no master, no parseable
		// RECURRENCE-ID key or no DTSTART, which reports the occurrence the
		// RECURRENCE-ID names (end = start + the object's own duration).
		start, end = obj.StartTime, obj.EndTime
		if a.RecurrenceID == "" {
			// not a series alarm
		} else if t, err := calendar.ParseRecurrenceIDString(a.RecurrenceID); err == nil {
			start, end = &t, nil
			if obj.StartTime != nil && obj.EndTime != nil {
				e := t.Add(obj.EndTime.Sub(*obj.StartTime))
				end = &e
			}
		}
	} else if a.End.IsZero() {
		end = obj.EndTime
	}
	r.Start, r.StartDate = instantOrDate(nonZero(start), obj.IsAllDay)
	if !obj.IsAllDay {
		r.End = utcPtr(nonZero(end))
	}
	return r
}

func nonZero(t *time.Time) *time.Time {
	if t == nil || t.IsZero() {
		return nil
	}
	return t
}

// AcknowledgeAlarmsRequest is the body of POST /api/v1/alarms/acknowledge (#169).
type AcknowledgeAlarmsRequest struct {
	Keys []string `json:"keys"`
}
