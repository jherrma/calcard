package importexport

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jherrma/caldav-server/internal/domain/calendar"
)

// mockCalendarRepo is a minimal in-memory calendar.CalendarRepository used to
// exercise CalendarImportUseCase.Execute. It keeps a live object store so
// creates/deletes performed during a single import are observable, and counts
// GetCalendarObjects calls so we can assert the fetch is hoisted out of the
// per-event loop (was O(N*M), now O(1) per import).
type mockCalendarRepo struct {
	cal *calendar.Calendar

	objects []*calendar.CalendarObject

	getObjectsCalls int
	getObjectsErr   error

	created []*calendar.CalendarObject
	deleted []*calendar.CalendarObject

	nextID uint

	applyImportCalls int
	applyImportErr   error
	// createErr, when set, fails CreateCalendarObject for the UIDs it returns
	// true for.
	createErr func(uid string) error
	// deleteErr, when set, fails DeleteCalendarObject for the UUIDs it returns
	// an error for.
	deleteErr func(uuid string) error
}

func (m *mockCalendarRepo) GetByUUID(_ context.Context, _ string) (*calendar.Calendar, error) {
	return m.cal, nil
}

func (m *mockCalendarRepo) GetCalendarObjects(_ context.Context, _ uint) ([]*calendar.CalendarObject, error) {
	m.getObjectsCalls++
	if m.getObjectsErr != nil {
		return nil, m.getObjectsErr
	}
	// Return a snapshot copy, matching a real repository (callers must not
	// mutate the backing store through the returned slice).
	out := make([]*calendar.CalendarObject, len(m.objects))
	copy(out, m.objects)
	return out, nil
}

func (m *mockCalendarRepo) CreateCalendarObject(_ context.Context, obj *calendar.CalendarObject) error {
	if m.createErr != nil {
		if err := m.createErr(obj.UID); err != nil {
			return err
		}
	}
	m.nextID++
	obj.ID = m.nextID
	m.objects = append(m.objects, obj)
	m.created = append(m.created, obj)
	return nil
}

func (m *mockCalendarRepo) DeleteCalendarObject(_ context.Context, obj *calendar.CalendarObject) error {
	if m.deleteErr != nil {
		if err := m.deleteErr(obj.UUID); err != nil {
			return err
		}
	}
	for i, o := range m.objects {
		if o == obj {
			m.objects = append(m.objects[:i], m.objects[i+1:]...)
			break
		}
	}
	m.deleted = append(m.deleted, obj)
	return nil
}

// HardDeleteCalendarObject is never called by the import (its replace mode
// uses DeleteCalendarObject); it only completes the interface.
func (m *mockCalendarRepo) HardDeleteCalendarObject(context.Context, *calendar.CalendarObject) error {
	panic("the calendar import does not hard-delete objects")
}

// Unused interface methods — stubs to satisfy calendar.CalendarRepository.
func (m *mockCalendarRepo) Create(context.Context, *calendar.Calendar) error { return nil }
func (m *mockCalendarRepo) GetByID(context.Context, uint) (*calendar.Calendar, error) {
	return nil, nil
}
func (m *mockCalendarRepo) ListByUserID(context.Context, uint) ([]*calendar.Calendar, error) {
	return nil, nil
}
func (m *mockCalendarRepo) Update(context.Context, *calendar.Calendar) error         { return nil }
func (m *mockCalendarRepo) UpdateMetadata(context.Context, *calendar.Calendar) error { return nil }
func (m *mockCalendarRepo) Delete(context.Context, uint) error                       { return nil }
func (m *mockCalendarRepo) CountByUserID(context.Context, uint) (int64, error)       { return 0, nil }
func (m *mockCalendarRepo) GetEventCount(context.Context, uint) (int64, error)       { return 0, nil }
func (m *mockCalendarRepo) GetByPath(context.Context, uint, string) (*calendar.Calendar, error) {
	return nil, nil
}
func (m *mockCalendarRepo) UpdateSupportedComponents(context.Context, uint, string) error {
	return nil
}
func (m *mockCalendarRepo) GetCalendarObjectByPath(context.Context, uint, string) (*calendar.CalendarObject, error) {
	return nil, nil
}
func (m *mockCalendarRepo) UpdateCalendarObject(context.Context, *calendar.CalendarObject) error {
	return nil
}
func (m *mockCalendarRepo) UpdateCalendarObjectIfETag(context.Context, *calendar.CalendarObject, string) error {
	return nil
}
func (m *mockCalendarRepo) MoveCalendarObject(context.Context, *calendar.CalendarObject, uint) error {
	return nil
}
func (m *mockCalendarRepo) GetChangesSinceToken(context.Context, uint, string) ([]*calendar.SyncChangeLog, error) {
	return nil, nil
}
func (m *mockCalendarRepo) RecordChange(context.Context, uint, string, string, string) error {
	return nil
}
func (m *mockCalendarRepo) ListEvents(context.Context, uint, time.Time, time.Time) ([]*calendar.CalendarObject, error) {
	return nil, nil
}
func (m *mockCalendarRepo) ListAlarmCandidates(context.Context, []uint, time.Time, time.Time) ([]*calendar.CalendarObject, error) {
	return nil, nil
}

func (m *mockCalendarRepo) ListTasks(context.Context, calendar.TaskQuery) ([]*calendar.CalendarObject, int64, error) {
	return nil, 0, nil
}
func (m *mockCalendarRepo) ListReadableCalendarIDs(context.Context, uint) ([]calendar.ReadableCalendar, error) {
	return nil, nil
}
func (m *mockCalendarRepo) CountTasks(context.Context, []uint, time.Time) (calendar.TaskCounts, error) {
	return calendar.TaskCounts{}, nil
}
func (m *mockCalendarRepo) SearchEvents(context.Context, calendar.EventSearchQuery) ([]*calendar.CalendarObject, error) {
	return nil, nil
}
func (m *mockCalendarRepo) GetCalendarObjectByUUID(context.Context, string) (*calendar.CalendarObject, error) {
	return nil, nil
}
func (m *mockCalendarRepo) GetCalendarObjectByUID(context.Context, uint, string) (*calendar.CalendarObject, error) {
	return nil, nil
}
func (m *mockCalendarRepo) GetUserPermission(context.Context, uint, uint) (calendar.CalendarPermission, error) {
	return calendar.PermissionNone, nil
}
func (m *mockCalendarRepo) FindByPublicToken(context.Context, string) (*calendar.Calendar, error) {
	return nil, nil
}
func (m *mockCalendarRepo) ReplaceFeedObjects(context.Context, uint, []*calendar.CalendarObject) (calendar.FeedSyncStats, error) {
	return calendar.FeedSyncStats{}, nil
}

// icalWithDuplicateUID builds a VCALENDAR carrying `count` VEVENTs that all
// share the same UID (a duplicate-in-file scenario).
func icalWithDuplicateUID(uid string, count int) []byte {
	out := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Test//EN\r\n"
	for i := 0; i < count; i++ {
		out += "BEGIN:VEVENT\r\n"
		out += "UID:" + uid + "\r\n"
		out += "DTSTAMP:20251231T000000Z\r\n"
		out += fmt.Sprintf("SUMMARY:Event %d\r\n", i)
		out += "DTSTART:20260101T120000Z\r\n"
		out += "DTEND:20260101T130000Z\r\n"
		out += "END:VEVENT\r\n"
	}
	out += "END:VCALENDAR\r\n"
	return []byte(out)
}

func newImportFixture() (*CalendarImportUseCase, *mockCalendarRepo) {
	repo := &mockCalendarRepo{cal: &calendar.Calendar{ID: 1, UUID: "cal-uuid", UserID: 42}}
	return NewCalendarImportUseCase(repo), repo
}

// TestImport_DuplicateInFile_Skip: two VEVENTs sharing a UID with skip handling
// must import the first and skip the second — identical to the pre-fix
// per-iteration re-fetch — while fetching the object list only once.
func TestImport_DuplicateInFile_Skip(t *testing.T) {
	uc, repo := newImportFixture()

	res, err := uc.Execute(context.Background(), 42, "cal-uuid",
		icalWithDuplicateUID("dup@test", 2), ImportOptions{DuplicateHandling: "skip"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if res.Total != 2 || res.Imported != 1 || res.Skipped != 1 || res.Failed != 0 {
		t.Fatalf("unexpected result: %+v", res)
	}
	if len(repo.created) != 1 {
		t.Fatalf("expected 1 create, got %d", len(repo.created))
	}
	if len(repo.deleted) != 0 {
		t.Fatalf("expected 0 deletes, got %d", len(repo.deleted))
	}
	if repo.getObjectsCalls != 1 {
		t.Fatalf("GetCalendarObjects should be called once, got %d", repo.getObjectsCalls)
	}
}

// TestImport_DuplicateInFile_Replace: two VEVENTs sharing a UID with replace
// handling. The second replaces the first: both count as imported, the first
// is deleted, and exactly one object remains — identical to the pre-fix
// re-fetch behavior — while fetching the object list only once.
func TestImport_DuplicateInFile_Replace(t *testing.T) {
	uc, repo := newImportFixture()

	res, err := uc.Execute(context.Background(), 42, "cal-uuid",
		icalWithDuplicateUID("dup@test", 2), ImportOptions{DuplicateHandling: "replace"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if res.Total != 2 || res.Imported != 2 || res.Skipped != 0 || res.Failed != 0 {
		t.Fatalf("unexpected result: %+v", res)
	}
	if len(repo.created) != 2 {
		t.Fatalf("expected 2 creates, got %d", len(repo.created))
	}
	if len(repo.deleted) != 1 {
		t.Fatalf("expected 1 delete, got %d", len(repo.deleted))
	}
	if len(repo.objects) != 1 {
		t.Fatalf("expected 1 surviving object, got %d", len(repo.objects))
	}
	// The survivor must be the second (last-wins) create.
	if repo.objects[0] != repo.created[1] {
		t.Fatalf("expected the last created object to survive")
	}
	if repo.getObjectsCalls != 1 {
		t.Fatalf("GetCalendarObjects should be called once, got %d", repo.getObjectsCalls)
	}
}

// TestImport_GetCalendarObjectsErrorSurfaced: a failing duplicate-check fetch
// must abort the import with the error instead of being silently discarded
// (which previously degraded into duplicate creation).
func TestImport_GetCalendarObjectsErrorSurfaced(t *testing.T) {
	uc, repo := newImportFixture()
	sentinel := errors.New("db exploded")
	repo.getObjectsErr = sentinel

	res, err := uc.Execute(context.Background(), 42, "cal-uuid",
		icalWithDuplicateUID("dup@test", 2), ImportOptions{DuplicateHandling: "skip"})
	if err == nil {
		t.Fatalf("expected error to be surfaced, got nil (result: %+v)", res)
	}
	if !errors.Is(err, sentinel) {
		t.Fatalf("expected sentinel error, got %v", err)
	}
	if res != nil {
		t.Fatalf("expected nil result on error, got %+v", res)
	}
	if len(repo.created) != 0 {
		t.Fatalf("no objects should be created when the fetch fails, got %d", len(repo.created))
	}
}

// icalSeriesWithOverride builds a VCALENDAR with a daily series and one
// RECURRENCE-ID override moving its second instance. With overrideFirst the
// override is listed before its master, which RFC 5545 allows.
func icalSeriesWithOverride(uid string, overrideFirst bool) []byte {
	master := "BEGIN:VEVENT\r\nUID:" + uid + "\r\nDTSTAMP:20251231T000000Z\r\n" +
		"DTSTART:20260101T100000Z\r\nDTEND:20260101T110000Z\r\nRRULE:FREQ=DAILY;COUNT=3\r\n" +
		"SUMMARY:Series\r\nEND:VEVENT\r\n"
	override := "BEGIN:VEVENT\r\nUID:" + uid + "\r\nDTSTAMP:20251231T000000Z\r\n" +
		"RECURRENCE-ID:20260102T100000Z\r\nDTSTART:20260102T150000Z\r\nDTEND:20260102T160000Z\r\n" +
		"SUMMARY:Series (moved)\r\nEND:VEVENT\r\n"
	body := master + override
	if overrideFirst {
		body = override + master
	}
	return []byte("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Test//EN\r\n" + body + "END:VCALENDAR\r\n")
}

// assertSeriesObject checks that obj holds the whole series: both VEVENTs, the
// master's summary in the denormalized column.
func assertSeriesObject(t *testing.T, obj *calendar.CalendarObject, uid string) {
	t.Helper()
	if obj.UID != uid {
		t.Fatalf("object UID = %q, want %q", obj.UID, uid)
	}
	if n := strings.Count(obj.ICalData, "BEGIN:VEVENT"); n != 2 {
		t.Fatalf("object must hold master and override, got %d VEVENTs:\n%s", n, obj.ICalData)
	}
	if !strings.Contains(obj.ICalData, "RECURRENCE-ID:20260102T100000Z") {
		t.Fatalf("override lost:\n%s", obj.ICalData)
	}
	if obj.Summary != "Series" {
		t.Fatalf("denormalized summary = %q, want the master's", obj.Summary)
	}
}

// TestImport_RecurrenceOverrideKept (F14): a master and its RECURRENCE-ID
// override share a UID and must be stored as ONE calendar object (RFC 4791
// §4.1), counted once — not two objects, the second skipped as a duplicate.
func TestImport_RecurrenceOverrideKept(t *testing.T) {
	for _, overrideFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("overrideFirst=%v", overrideFirst), func(t *testing.T) {
			uc, repo := newImportFixture()

			res, err := uc.Execute(context.Background(), 42, "cal-uuid",
				icalSeriesWithOverride("series@test", overrideFirst), ImportOptions{})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if res.Total != 1 || res.Imported != 1 || res.Skipped != 0 || res.Failed != 0 {
				t.Fatalf("unexpected result: %+v", res)
			}
			if len(repo.created) != 1 {
				t.Fatalf("expected 1 create, got %d", len(repo.created))
			}
			assertSeriesObject(t, repo.created[0], "series@test")
		})
	}
}

// TestImport_RecurrenceOverrideReplace (F14): replace swaps the whole series —
// one delete, one create holding master and override.
func TestImport_RecurrenceOverrideReplace(t *testing.T) {
	uc, repo := newImportFixture()
	old := &calendar.CalendarObject{ID: 99, CalendarID: 1, UID: "series@test"}
	repo.objects = []*calendar.CalendarObject{old}

	res, err := uc.Execute(context.Background(), 42, "cal-uuid",
		icalSeriesWithOverride("series@test", false), ImportOptions{DuplicateHandling: "replace"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Total != 1 || res.Imported != 1 || res.Skipped != 0 || res.Failed != 0 {
		t.Fatalf("unexpected result: %+v", res)
	}
	if len(repo.deleted) != 1 || repo.deleted[0] != old {
		t.Fatalf("expected the old object to be deleted once, got %d deletes", len(repo.deleted))
	}
	if len(repo.objects) != 1 {
		t.Fatalf("expected 1 surviving object, got %d", len(repo.objects))
	}
	assertSeriesObject(t, repo.objects[0], "series@test")
}

// TestImport_RecurrenceOverrideDuplicate (F14): duplicate gives the series a
// new UID on EVERY component, so the override stays attached to its master.
func TestImport_RecurrenceOverrideDuplicate(t *testing.T) {
	uc, repo := newImportFixture()
	repo.objects = []*calendar.CalendarObject{{ID: 99, CalendarID: 1, UID: "series@test"}}

	res, err := uc.Execute(context.Background(), 42, "cal-uuid",
		icalSeriesWithOverride("series@test", false), ImportOptions{DuplicateHandling: "duplicate"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Total != 1 || res.Imported != 1 || res.Failed != 0 {
		t.Fatalf("unexpected result: %+v", res)
	}
	if len(repo.created) != 1 {
		t.Fatalf("expected 1 create, got %d", len(repo.created))
	}
	obj := repo.created[0]
	if obj.UID == "series@test" {
		t.Fatalf("duplicate must get a new UID")
	}
	assertSeriesObject(t, obj, obj.UID)
	if n := strings.Count(obj.ICalData, "UID:"+obj.UID); n != 2 {
		t.Fatalf("both components must carry the new UID, %d do:\n%s", n, obj.ICalData)
	}
}

func (m *mockCalendarRepo) GetObjectETags(context.Context, uint, []string) (map[string]string, error) {
	return map[string]string{}, nil
}

func (m *mockCalendarRepo) GetCalendarObjectsMeta(context.Context, uint) ([]*calendar.CalendarObject, error) {
	return nil, nil
}

func (m *mockCalendarRepo) GetCalendarObjectsOverlapping(context.Context, uint, time.Time, time.Time) ([]*calendar.CalendarObject, error) {
	return nil, nil
}

func (m *mockCalendarRepo) PruneChangeLog(context.Context, time.Time) (int64, error) {
	return 0, nil
}

// ApplyImport stores a batch the way the repository does, through the
// per-object methods, and counts the batches. applyImportErr makes every batch
// fail before anything is stored, so the use case's object-by-object retry
// runs.
func (m *mockCalendarRepo) ApplyImport(ctx context.Context, _ uint, writes []calendar.ImportWrite) error {
	m.applyImportCalls++
	if m.applyImportErr != nil {
		return m.applyImportErr
	}
	for _, w := range writes {
		if w.Replace != nil {
			if err := m.DeleteCalendarObject(ctx, w.Replace); err != nil {
				return err
			}
		}
		if err := m.CreateCalendarObject(ctx, w.Create); err != nil {
			return err
		}
	}
	return nil
}

func (m *mockCalendarRepo) GetEventCounts(context.Context, []uint) (map[uint]int64, error) {
	return map[uint]int64{}, nil
}
