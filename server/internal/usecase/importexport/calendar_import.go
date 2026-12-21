package importexport

import (
	"bytes"
	"context"
	"fmt"
	"sort"

	ical "github.com/emersion/go-ical"
	"github.com/google/uuid"
	"github.com/jherrma/caldav-server/internal/domain/calendar"
	calendaruc "github.com/jherrma/caldav-server/internal/usecase/calendar"
)

// CalendarImportUseCase handles calendar import from iCalendar format
type CalendarImportUseCase struct {
	calendarRepo calendar.CalendarRepository
}

// NewCalendarImportUseCase creates a new calendar import use case
func NewCalendarImportUseCase(calendarRepo calendar.CalendarRepository) *CalendarImportUseCase {
	return &CalendarImportUseCase{calendarRepo: calendarRepo}
}

// CheckTarget reports whether userID may import into the calendar, without
// looking at any data: calendar.ErrNotFound for a missing or not-owned
// calendar, an ErrInvalidInput error for a subscribed one. The handler calls it
// before reading the request body, so an unknown or foreign calendar is the
// same 404 whatever was uploaded (F28).
func (uc *CalendarImportUseCase) CheckTarget(ctx context.Context, userID uint, calendarUUID string) error {
	_, err := uc.target(ctx, userID, calendarUUID)
	return err
}

func (uc *CalendarImportUseCase) target(ctx context.Context, userID uint, calendarUUID string) (*calendar.Calendar, error) {
	// Not owned is the same error as missing, so the caller cannot tell
	// whether someone else's calendar exists.
	cal, err := calendaruc.LoadOwnedCalendar(ctx, uc.calendarRepo, userID, calendarUUID)
	if err != nil {
		return nil, err
	}
	// A subscribed calendar (story 100) mirrors a remote feed: anything
	// imported into it survives only until the next refresh, which replaces
	// the collection's contents wholesale. Accepting the import and reporting
	// "42 events imported" would be a lie with a delay on it.
	if cal.Subscribed {
		return nil, calendar.Invalidf("cannot import into a subscribed calendar: it mirrors a remote feed and is read-only")
	}
	// The birthday calendar (#254) is rebuilt from the contacts.
	if cal.Generated {
		return nil, calendar.Invalidf("cannot import into the birthday calendar: it is generated from your contacts and read-only")
	}
	return cal, nil
}

// Execute imports calendar events from iCalendar data
func (uc *CalendarImportUseCase) Execute(ctx context.Context, userID uint, calendarUUID string, data []byte, opts ImportOptions) (*ImportResult, error) {
	cal, err := uc.target(ctx, userID, calendarUUID)
	if err != nil {
		return nil, err
	}

	// Default options
	if opts.DuplicateHandling == "" {
		opts.DuplicateHandling = "skip"
	}

	// Parse iCalendar
	decoder := ical.NewDecoder(bytes.NewReader(data))
	parsedCal, err := decoder.Decode()
	if err != nil {
		return nil, calendar.Invalidf("invalid iCalendar format: %w", err)
	}

	result := &ImportResult{}

	// Fetch the calendar's existing objects ONCE and index them by UID, rather
	// than re-materializing the whole object list on every imported event
	// (which made import O(N*M)). The map is kept coherent as the loop mutates
	// the calendar below (see create/replace handling) so duplicate UIDs within
	// the same file behave exactly as a fresh per-event fetch would.
	existingObjects, err := uc.calendarRepo.GetCalendarObjects(ctx, cal.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch calendar objects: %w", err)
	}
	byUID := make(map[string]*calendar.CalendarObject, len(existingObjects))
	for _, obj := range existingObjects {
		byUID[obj.UID] = obj
	}
	paths := newObjectPaths(existingObjects)

	// VTIMEZONEs are declared once per file; each object below gets a copy of
	// the ones it references.
	timezones := vtimezonesByID(parsedCal)

	// Objects are stored in batches, one transaction each (#268): see
	// calendarImportBatch.
	batch := &calendarImportBatch{uc: uc, ctx: ctx, calendarID: cal.ID, result: result, byUID: byUID, paths: paths}

	// One calendar object per UID: a recurring master and its RECURRENCE-ID
	// overrides are sibling components in the file, but CalDAV requires them in
	// ONE resource (RFC 4791 §4.1). Every count in the result is per object.
	for _, item := range groupImportItems(parsedCal.Children) {
		result.Total++

		// Get UID
		if !item.hasUID {
			result.Failed++
			result.Errors = append(result.Errors, ImportError{
				Index: result.Total - 1,
				Error: "Missing UID property",
			})
			continue
		}
		uid := item.uid

		// Get Summary for error reporting
		summary := item.summary()

		// One component-set rule on every write path (#170): an item the
		// calendar does not store (VEVENTs into a task list, VTODOs into an
		// event calendar) is skipped and listed with the reason, e.g. "This
		// calendar does not store events". Checked before the duplicate
		// handling, so "replace" never deletes an object for an item that
		// cannot take its place.
		if err := calendar.RequireComponent(cal, item.compName); err != nil {
			result.Skipped++
			result.Errors = append(result.Errors, ImportError{
				Index:   result.Total - 1,
				UID:     uid,
				Summary: summary,
				Error:   err.Error(),
			})
			continue
		}

		// Check for existing event by UID (indexed once, above the loop). One
		// this import has not stored yet is stored first, so the decision
		// below sees what a fresh fetch would.
		existing := batch.existing(uid)
		// A replaced object keeps its path, so DAV clients see an update.
		preferredPath := ""
		var replace *calendar.CalendarObject

		if existing != nil {
			switch opts.DuplicateHandling {
			case "skip":
				result.Skipped++
				continue
			case "replace":
				// Deleted together with the create of its replacement. Drop it
				// from the index now so a subsequent event with the same UID
				// sees the same state a fresh re-fetch would.
				replace = existing
				delete(byUID, uid)
				delete(paths, existing.Path)
				preferredPath = existing.Path
			case "duplicate":
				// Generate new UID
				uid = uuid.New().String() + "@imported"
				for _, comp := range item.comps {
					comp.Props.SetText(ical.PropUID, uid)
				}
			}
		}

		for _, comp := range item.comps {
			ensureDTStamp(comp)
		}

		// Convert component back to iCalendar string. The encoder insists on
		// a PRODID/VERSION pair on the outer VCALENDAR, so set them before
		// calling Encode — the original parent `parsedCal` may have been
		// anonymous (no props) depending on where the .ics came from.
		var buf bytes.Buffer
		encoder := ical.NewEncoder(&buf)
		wrapperCal := ical.NewCalendar()
		wrapperCal.Props.SetText(ical.PropProductID, calendar.ProductID)
		wrapperCal.Props.SetText(ical.PropVersion, "2.0")
		wrapperCal.Children = append(wrapperCal.Children, referencedVTimezones(timezones, item.comps...)...)
		wrapperCal.Children = append(wrapperCal.Children, item.comps...)
		if err := encoder.Encode(wrapperCal); err != nil {
			result.Failed++
			result.Errors = append(result.Errors, ImportError{
				Index:   result.Total - 1,
				UID:     uid,
				Summary: summary,
				Error:   fmt.Sprintf("failed to encode: %v", err),
			})
			batch.keep(replace)
			continue
		}

		// Store the full VCALENDAR (matching every other write path). The DB
		// UUID must be unique/non-empty (unique index, NOT NULL) — otherwise the
		// second event in a multi-event import collides on uuid="".
		obj := &calendar.CalendarObject{
			UUID:       uuid.New().String(),
			CalendarID: cal.ID,
			UID:        uid,
			Path:       paths.assign(uid, preferredPath),
			ETag:       calendar.NewETag(),
			ICalData:   buf.String(),
		}
		// Derive all denormalized columns (component type, times, recurrence
		// end, etc.) from the stored data — single source of truth.
		if err := obj.PopulateDenormFieldsFromICal(); err != nil {
			result.Failed++
			result.Errors = append(result.Errors, ImportError{
				Index:   result.Total - 1,
				UID:     uid,
				Summary: summary,
				Error:   fmt.Sprintf("failed to parse: %v", err),
			})
			batch.keep(replace)
			continue
		}

		// Keep the index in sync with the calendar we're mutating so a later
		// event carrying the same UID resolves against this object.
		batch.add(calendar.ImportWrite{Replace: replace, Create: obj}, ImportError{Index: result.Total - 1, UID: uid, Summary: summary})
	}
	batch.flush()
	sortImportErrors(result)

	// ApplyImport advanced the calendar's sync_token/ctag (and wrote the
	// change-log rows) inside its transactions. Do NOT re-Save the stale `cal`
	// struct here — that would clobber those tokens with the pre-import values
	// and desync the change log from the calendar row.

	return result, nil
}

// importBatchSize is how many objects one import transaction stores.
const importBatchSize = 200

// calendarImportBatch collects the objects an import stores and writes them
// in transactions of importBatchSize through ApplyImport (#268, finding 7),
// instead of one transaction (three statements and a calendar-row update) per
// object. byUID and paths are the import's index of the calendar, kept as if
// every planned write had already happened.
//
// When a batch fails, it is retried object by object with the old per-object
// calls, so the result reports exactly the objects that fail and why, as
// before. The index is then repaired for those objects; a decision that
// depends on an object not yet stored waits for its batch (existing).
type calendarImportBatch struct {
	uc         *CalendarImportUseCase
	ctx        context.Context
	calendarID uint
	result     *ImportResult
	byUID      map[string]*calendar.CalendarObject
	paths      objectPaths

	writes []calendar.ImportWrite
	items  []ImportError // Index, UID and Summary of each write, for errors
}

// existing returns the indexed object with uid, storing the pending batch
// first when that object is in it, so the caller decides on stored state.
func (b *calendarImportBatch) existing(uid string) *calendar.CalendarObject {
	if obj := b.byUID[uid]; obj != nil && obj.ID == 0 {
		b.flush()
	}
	return b.byUID[uid]
}

// keep puts back in the index an object whose replacement failed before it
// was planned (it could not be encoded): the object stays in the calendar.
// (Before #268 it was deleted first and lost along with its replacement.)
func (b *calendarImportBatch) keep(obj *calendar.CalendarObject) {
	if obj != nil {
		b.byUID[obj.UID] = obj
		b.paths[obj.Path] = true
	}
}

func (b *calendarImportBatch) add(w calendar.ImportWrite, item ImportError) {
	b.writes = append(b.writes, w)
	b.items = append(b.items, item)
	b.byUID[w.Create.UID] = w.Create
	if len(b.writes) >= importBatchSize {
		b.flush()
	}
}

func (b *calendarImportBatch) flush() {
	if len(b.writes) == 0 {
		return
	}
	writes, items := b.writes, b.items
	b.writes, b.items = nil, nil
	if err := b.uc.calendarRepo.ApplyImport(b.ctx, b.calendarID, writes); err == nil {
		b.result.Imported += len(writes)
		return
	}
	repo := b.uc.calendarRepo
	for i, w := range writes {
		fail := func(msg string) {
			b.result.Failed++
			item := items[i]
			item.Error = msg
			b.result.Errors = append(b.result.Errors, item)
			if b.byUID[w.Create.UID] == w.Create {
				delete(b.byUID, w.Create.UID)
			}
		}
		if w.Replace != nil {
			if err := repo.DeleteCalendarObject(b.ctx, w.Replace); err != nil {
				fail(fmt.Sprintf("failed to delete existing: %v", err))
				// The old object stays, as if it had never been replaced.
				b.byUID[w.Replace.UID] = w.Replace
				b.paths[w.Replace.Path] = true
				continue
			}
		}
		if err := repo.CreateCalendarObject(b.ctx, w.Create); err != nil {
			fail(fmt.Sprintf("failed to create: %v", err))
			continue
		}
		b.result.Imported++
	}
}

// sortImportErrors puts the errors in item order: a batch retried object by
// object reports its failures after errors found later in the file.
func sortImportErrors(result *ImportResult) {
	sort.SliceStable(result.Errors, func(i, j int) bool { return result.Errors[i].Index < result.Errors[j].Index })
}

// importItem is one calendar object to be imported: every component of one UID
// that belongs in the same resource (the master plus its RECURRENCE-ID
// overrides), in file order.
type importItem struct {
	uid       string
	hasUID    bool
	compName  string
	comps     []*ical.Component
	instances map[string]bool // RECURRENCE-ID values held; "" is the master
}

// summary returns the master's SUMMARY (the first component without a
// RECURRENCE-ID), falling back to the first component's, for error reporting.
func (it *importItem) summary() string {
	primary := it.comps[0]
	for _, comp := range it.comps {
		if comp.Props.Get(ical.PropRecurrenceID) == nil {
			primary = comp
			break
		}
	}
	return calendar.TextPropValue(primary, ical.PropSummary)
}

// groupImportItems groups the VEVENT/VTODO children of a VCALENDAR into calendar
// objects, ordered by their first component in the file. Components sharing a
// UID go into one object (RFC 4791 §4.1), whatever their order in the file.
//
// A component only starts a second object for a UID already seen when it could
// not share the first one's resource: a second master, the same RECURRENCE-ID
// twice, or a different component type. Such a file is not one valid series, so
// the extra object goes through the duplicate handling like a re-imported event
// would. Components without a UID are an item each, so each one is reported.
func groupImportItems(children []*ical.Component) []*importItem {
	var items []*importItem
	latest := map[string]*importItem{}
	for _, child := range children {
		if child.Name != ical.CompEvent && child.Name != ical.CompToDo {
			continue
		}
		uidProp := child.Props.Get(ical.PropUID)
		if uidProp == nil {
			items = append(items, &importItem{comps: []*ical.Component{child}})
			continue
		}
		instance := ""
		if rid := child.Props.Get(ical.PropRecurrenceID); rid != nil {
			instance = rid.Value
		}
		it := latest[uidProp.Value]
		if it == nil || it.compName != child.Name || it.instances[instance] {
			it = &importItem{
				uid:       uidProp.Value,
				hasUID:    true,
				compName:  child.Name,
				instances: map[string]bool{},
			}
			items = append(items, it)
			latest[uidProp.Value] = it
		}
		it.comps = append(it.comps, child)
		it.instances[instance] = true
	}
	return items
}
