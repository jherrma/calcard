package event

import (
	"context"
	"time"

	"github.com/jherrma/caldav-server/internal/domain/calendar"
)

type ListEventsInput struct {
	CalendarID uint
	Start      time.Time
	End        time.Time
	Expand     bool
}

type ListEventsUseCase struct {
	calendarRepo calendar.CalendarRepository
}

func NewListEventsUseCase(calendarRepo calendar.CalendarRepository) *ListEventsUseCase {
	return &ListEventsUseCase{calendarRepo: calendarRepo}
}

// Execute lists every event of the window [Start, End). A zero Start means from
// the beginning. A window without an End is empty: an open-ended series has no
// last occurrence, so there is no complete list to return. REST
// GET /calendars/:id/events answers that way when `end` is missing (story 016
// requires both bounds); ExecuteFirst serves a window without an end.
func (uc *ListEventsUseCase) Execute(ctx context.Context, input ListEventsInput) ([]calendar.EventInstance, error) {
	if input.End.IsZero() {
		return nil, nil
	}
	objects, err := uc.calendarRepo.ListEvents(ctx, input.CalendarID, input.Start, input.End)
	if err != nil {
		return nil, err
	}

	var result []calendar.EventInstance
	for _, obj := range objects {
		if input.Expand {
			instances, err := calendar.ExpandRecurringEvent(obj, input.Start, input.End)
			if err != nil {
				// Log error and continue or return?
				// For now, let's return error but maybe we should skip problematic events
				return nil, err
			}
			result = append(result, instances...)
		} else {
			if obj.StartTime != nil && obj.EndTime != nil {
				inst := calendar.ToEventInstance(obj, *obj.StartTime, *obj.EndTime, "", nil, nil)
				inst.Alarms = obj.EventAlarms()
				result = append(result, inst)
			}
		}
	}

	return result, nil
}

// ExecuteFirst returns the first limit occurrences of the window, ordered by
// start, and whether more exist or a recurrence safety cap may have hidden one
// (truncated). A zero Start or End leaves that side unbounded (#293). Series
// are always expanded; without an End each one is walked for at most limit+1
// generated occurrences, so an endless series costs no more than a short one.
func (uc *ListEventsUseCase) ExecuteFirst(ctx context.Context, input ListEventsInput, limit int) ([]calendar.EventInstance, bool, error) {
	objects, err := uc.calendarRepo.ListEvents(ctx, input.CalendarID, input.Start, input.End)
	if err != nil {
		return nil, false, err
	}

	page := &upcomingPage{limit: limit}
	add := func(inst calendar.EventInstance) bool { return page.add(UpcomingEvent{Instance: inst}) }
	for _, obj := range objects {
		// Only an override can start before its object's start_time, so once
		// the page is settled the other objects need no parsing.
		if !obj.HasOverrides && page.rankedBefore(*obj.StartTime) {
			continue
		}
		if input.End.IsZero() {
			incomplete, err := calendar.WalkUpcoming(obj, input.Start, limit+1, add)
			if err != nil {
				return nil, false, err
			}
			page.truncated = page.truncated || incomplete
			continue
		}
		instances, err := calendar.ExpandRecurringEvent(obj, input.Start, input.End)
		if err != nil {
			return nil, false, err
		}
		for _, inst := range instances {
			add(inst)
		}
	}

	count := min(len(page.best), limit)
	result := make([]calendar.EventInstance, 0, count)
	for _, item := range page.best[:count] {
		result = append(result, item.Instance)
	}
	return result, page.truncated || len(page.best) > limit, nil
}
