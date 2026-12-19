package event

import (
	"cmp"
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/jherrma/caldav-server/internal/domain/calendar"
)

type upcomingRepository interface {
	ListReadableCalendarIDs(ctx context.Context, userID uint) ([]calendar.ReadableCalendar, error)
	UpcomingSeries(ctx context.Context, ids []uint, from time.Time) ([]*calendar.CalendarObject, error)
	UpcomingSingles(ctx context.Context, ids []uint, from time.Time, offset, limit int) ([]*calendar.CalendarObject, error)
}

// UpcomingUseCase lists the next occurrences across every calendar a user can
// read (GET /api/v1/events/upcoming, #159).
type UpcomingUseCase struct {
	repo upcomingRepository
}

func NewUpcomingUseCase(repo upcomingRepository) *UpcomingUseCase {
	return &UpcomingUseCase{repo: repo}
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

// Execute returns the first limit occurrences that end after from, ordered by
// start (then calendar UUID, object UUID, recurrence id), and whether more
// exist or a recurrence safety cap may have hidden one (truncated).
//
// The calendars are the ones the user can read (owned, subscribed, shared),
// resolved with one query and no counts. Objects come in two groups:
//
//   - UpcomingSeries: recurring and overridden objects. Each yields any number
//     of occurrences, so all of them are expanded, each up to limit+1
//     generated beats and stopped as soon as a beat ranks past the page.
//   - UpcomingSingles: every other object, ordered by start_time and read in
//     pages of limit+1. Every occurrence of such an object starts at or after
//     its start_time, so paging stops once the page holds limit+1 results and
//     the last row read starts after the (limit+1)-th; a row that yields
//     nothing (an object that no longer decodes) only costs another page, and
//     the page is never under-filled.
//
// An object that does not decode is skipped and logged, as the unified
// search and the alarm expansion do: one bad object must not fail the
// dashboard of everyone who can read its calendar. It does not set
// truncated, because it has no occurrence to show.
func (uc *UpcomingUseCase) Execute(ctx context.Context, userID uint, from time.Time, limit int) ([]UpcomingEvent, bool, error) {
	readable, err := uc.repo.ListReadableCalendarIDs(ctx, userID)
	if err != nil || len(readable) == 0 {
		return nil, false, err
	}
	calendars := make(map[uint]calendar.ReadableCalendar, len(readable))
	ids := make([]uint, 0, len(readable))
	for _, c := range readable {
		calendars[c.ID] = c
		ids = append(ids, c.ID)
	}
	page := &upcomingPage{from: from, limit: limit, calendars: calendars}

	series, err := uc.repo.UpcomingSeries(ctx, ids, from)
	if err != nil {
		return nil, false, err
	}
	for _, obj := range series {
		page.walk(obj)
	}

	batch := limit + 1
	for offset := 0; ; offset += batch {
		singles, err := uc.repo.UpcomingSingles(ctx, ids, from, offset, batch)
		if err != nil {
			return nil, false, err
		}
		for _, obj := range singles {
			page.walk(obj)
		}
		if len(singles) < batch || page.rankedBefore(*singles[len(singles)-1].StartTime) {
			break
		}
	}

	best := page.best
	return best[:min(len(best), limit)], page.truncated || len(best) > limit, nil
}

// upcomingPage collects the best limit+1 occurrences; the extra one tells a
// full page from a truncated one.
type upcomingPage struct {
	from      time.Time
	limit     int
	calendars map[uint]calendar.ReadableCalendar
	best      []UpcomingEvent
	truncated bool
}

// walk adds obj's occurrences to the page.
func (p *upcomingPage) walk(obj *calendar.CalendarObject) {
	cal, ok := p.calendars[obj.CalendarID]
	if !ok {
		return
	}
	incomplete, err := calendar.WalkUpcoming(obj, p.from, p.limit+1, func(inst calendar.EventInstance) bool {
		return p.add(UpcomingEvent{inst, cal.UUID, cal.Name, cal.Color})
	})
	if err != nil {
		slog.Warn("upcoming events skipped an undecodable object",
			slog.String("object_uuid", obj.UUID), slog.String("calendar_uuid", cal.UUID), slog.Any("error", err))
		return
	}
	p.truncated = p.truncated || incomplete
}

// add inserts item in rank order and reports whether it made the page (one of
// the best limit+1). The threshold only tightens, so an item refused now
// would be refused later too.
func (p *upcomingPage) add(item UpcomingEvent) bool {
	pos, _ := slices.BinarySearchFunc(p.best, item, compareUpcoming)
	if pos > p.limit {
		return false
	}
	if len(p.best) > p.limit {
		p.best = p.best[:p.limit]
	}
	p.best = slices.Insert(p.best, pos, item)
	return true
}

// rankedBefore reports whether the page is settled for every occurrence that
// starts at or after t: it already holds limit+1 results and the last of them
// starts strictly before t, so no such occurrence can enter it.
func (p *upcomingPage) rankedBefore(t time.Time) bool {
	return len(p.best) > p.limit && p.best[p.limit].Instance.Start.Before(t)
}
