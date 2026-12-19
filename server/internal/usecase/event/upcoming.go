package event

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/jherrma/caldav-server/internal/domain/calendar"
	calendaruc "github.com/jherrma/caldav-server/internal/usecase/calendar"
)

type upcomingRepository interface {
	UpcomingCandidates(context.Context, []uint, time.Time, int) ([]*calendar.CalendarObject, error)
}

type UpcomingUseCase struct {
	repo upcomingRepository
	list *calendaruc.ListCalendarsUseCase
}

func NewUpcomingUseCase(repo upcomingRepository, list *calendaruc.ListCalendarsUseCase) *UpcomingUseCase {
	return &UpcomingUseCase{repo: repo, list: list}
}

type UpcomingEvent struct {
	Instance      calendar.EventInstance
	CalendarUUID  string
	CalendarName  string
	CalendarColor string
}

func compareUpcoming(a, b UpcomingEvent) int {
	return cmp.Or(a.Instance.Start.Compare(b.Instance.Start),
		cmp.Compare(a.CalendarUUID, b.CalendarUUID),
		cmp.Compare(a.Instance.ID, b.Instance.ID),
		cmp.Compare(a.Instance.RecurrenceID, b.Instance.RecurrenceID))
}

func (uc *UpcomingUseCase) Execute(ctx context.Context, userID uint, from time.Time, limit int) ([]UpcomingEvent, bool, error) {
	readable, err := uc.list.Execute(ctx, userID)
	if err != nil || len(readable) == 0 {
		return nil, false, err
	}
	allowed := make(map[uint]*calendar.Calendar, len(readable))
	ids := make([]uint, 0, len(readable))
	for _, c := range readable {
		allowed[c.ID] = c.Calendar
		ids = append(ids, c.ID)
	}
	objects, err := uc.repo.UpcomingCandidates(ctx, ids, from, limit+1)
	if err != nil {
		return nil, false, err
	}

	// Keep one extra result to distinguish a full page from a truncated one.
	best := make([]UpcomingEvent, 0, limit+1)
	truncated := false
	for _, obj := range objects {
		cal := allowed[obj.CalendarID]
		if cal == nil {
			continue
		}
		incomplete, err := calendar.WalkUpcoming(obj, from, limit+1, func(inst calendar.EventInstance) bool {
			item := UpcomingEvent{inst, cal.UUID, cal.Name, cal.Color}
			pos, _ := slices.BinarySearchFunc(best, item, compareUpcoming)
			if pos > limit {
				return false
			}
			if len(best) > limit {
				best = best[:limit]
			}
			best = slices.Insert(best, pos, item)
			return true
		})
		if err != nil {
			return nil, false, err
		}
		truncated = truncated || incomplete
	}
	return best[:min(len(best), limit)], truncated || len(best) > limit, nil
}
