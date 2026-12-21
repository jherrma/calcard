package webdav

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/emersion/go-ical"
	"github.com/emersion/go-webdav"
	"github.com/emersion/go-webdav/caldav"
	"github.com/google/uuid"
	"github.com/jherrma/caldav-server/internal/domain/calendar"
	"github.com/jherrma/caldav-server/internal/domain/sharing"
	"github.com/jherrma/caldav-server/internal/domain/user"
	"gorm.io/gorm"
)

// CalDAVBackend implements caldav.Backend
type CalDAVBackend struct {
	calendarRepo calendar.CalendarRepository
	userRepo     user.UserRepository
	shareRepo    sharing.CalendarShareRepository
	// subscriptionRepo is optional; see WithSubscriptions.
	subscriptionRepo calendar.CalendarSubscriptionRepository
	// birthdays is optional; see WithBirthdayCalendars.
	birthdays calendar.BirthdayCalendarEnsurer
}

// WithBirthdayCalendars makes the calendar-home listing create the user's
// generated birthday calendar on first need (#254), so a DAV client finds it
// on its first PROPFIND.
func (b *CalDAVBackend) WithBirthdayCalendars(e calendar.BirthdayCalendarEnsurer) *CalDAVBackend {
	b.birthdays = e
	return b
}

func NewCalDAVBackend(
	calendarRepo calendar.CalendarRepository,
	userRepo user.UserRepository,
	shareRepo sharing.CalendarShareRepository,
) *CalDAVBackend {
	return &CalDAVBackend{
		calendarRepo: calendarRepo,
		userRepo:     userRepo,
		shareRepo:    shareRepo,
	}
}

// WithSubscriptions lets the backend report a subscribed calendar's feed URL as
// the CalendarServer "source" property (story 100).
//
// It is a separate setter rather than a constructor parameter because the
// subscription surface is optional — an operator can turn it off entirely — and
// because the backend needs the repository for exactly one advisory property.
// With no repository set, a subscribed calendar simply omits the property.
func (b *CalDAVBackend) WithSubscriptions(repo calendar.CalendarSubscriptionRepository) *CalDAVBackend {
	b.subscriptionRepo = repo
	return b
}

// SubscriptionURL returns the feed URL behind a subscribed calendar, or "" if
// the calendar is not a subscription or the lookup fails. It never surfaces an
// error: the property is advisory, and a failed lookup must not turn a
// PROPFIND into a 500.
func (b *CalDAVBackend) SubscriptionURL(ctx context.Context, calendarID uint) string {
	if b.subscriptionRepo == nil {
		return ""
	}
	sub, err := b.subscriptionRepo.GetByCalendarID(ctx, calendarID)
	if err != nil || sub == nil {
		return ""
	}
	return sub.URL
}

// CurrentUserPrincipal returns the path to the current user's principal resource.
// Depth 1: /dav/username/
func (b *CalDAVBackend) CurrentUserPrincipal(ctx context.Context) (string, error) {
	u, ok := UserFromContext(ctx)
	if !ok {
		return "", webdav.NewHTTPError(http.StatusUnauthorized, nil)
	}
	return fmt.Sprintf("/dav/%s/", u.Username), nil
}

// CalendarHomeSetPath returns the path to the current user's calendar home set.
// Depth 2: /dav/username/calendars/
func (b *CalDAVBackend) CalendarHomeSetPath(ctx context.Context) (string, error) {
	u, ok := UserFromContext(ctx)
	if !ok {
		return "", webdav.NewHTTPError(http.StatusUnauthorized, nil)
	}
	return fmt.Sprintf("/dav/%s/calendars/", u.Username), nil
}

func (b *CalDAVBackend) ListCalendars(ctx context.Context) ([]caldav.Calendar, error) {
	u, ok := UserFromContext(ctx)
	if !ok {
		return nil, webdav.NewHTTPError(http.StatusUnauthorized, nil)
	}

	if b.birthdays != nil {
		if _, err := b.birthdays.EnsureCalendar(ctx, u.ID); err != nil {
			slog.Error("birthday calendar could not be created", slog.Uint64("user_id", uint64(u.ID)), slog.Any("error", err))
		}
	}

	// 1. Get owned calendars
	owned, err := b.calendarRepo.ListByUserID(ctx, u.ID)
	if err != nil {
		return nil, err
	}

	// 2. Get shared calendars
	shared, err := b.shareRepo.FindCalendarsSharedWithUser(ctx, u.ID)
	if err != nil {
		return nil, err
	}

	// The listing already holds every collection a member href can name;
	// seed the request's cache so resolving each one afterwards (the Depth 1
	// rewrite, the members' own lookups) costs no query (#268).
	cache := collectionCacheFrom(ctx)
	res := make([]caldav.Calendar, 0, len(owned)+len(shared))
	for _, c := range owned {
		cache.putCalendar(c.Path, c, calendar.PermissionOwner, true)
		res = append(res, *b.mapCalendar(u.Username, c, calendar.PermissionOwner))
	}
	for _, s := range shared {
		// Defense in depth: skip a share whose calendar no longer exists
		// (zero-valued preload) so it never surfaces as a blank ghost entry.
		if s.Calendar.ID == 0 {
			continue
		}
		perm := calendar.PermissionRead
		if s.Permission == "read-write" {
			perm = calendar.PermissionReadWrite
		}
		cache.putCalendar(s.Calendar.UUID, &s.Calendar, perm, true)
		res = append(res, *b.mapCalendar(u.Username, &s.Calendar, perm))
	}

	return res, nil
}

func (b *CalDAVBackend) GetCalendar(ctx context.Context, p string) (*caldav.Calendar, error) {
	// Single resolver so owned/shared resolution (and UUID-vs-legacy-path
	// matching) can never diverge between GetCalendar and ResolvePath.
	//
	// Uncapped on purpose: the permission only decides how mapCalendar
	// addresses the collection (owner path vs. share UUID), which is a matter
	// of ownership, not of write access. With the subscription cap an owned
	// subscription would be mapped as a share, and emersion lists a Depth 1
	// PROPFIND's members under the returned path — a UUID URL that does not
	// resolve for the owner, so the PROPFIND answered 404 (F21).
	c, u, perm, err := b.resolvePathUncapped(ctx, p)
	if err != nil {
		return nil, err
	}
	return b.mapCalendar(u.Username, c, perm), nil
}

func (b *CalDAVBackend) CreateCalendar(ctx context.Context, cal *caldav.Calendar) error {
	u, ok := UserFromContext(ctx)
	if !ok {
		return webdav.NewHTTPError(http.StatusUnauthorized, nil)
	}

	// Path: /dav/username/calendars/calname/
	parts := strings.Split(strings.Trim(cal.Path, "/"), "/")
	if len(parts) != 4 || parts[1] != u.Username || parts[2] != "calendars" {
		return webdav.NewHTTPError(http.StatusForbidden, nil)
	}

	// MKCOL/MKCALENDAR may only create a new resource (RFC 4918 §9.3.1, RFC
	// 4791 §5.3.1 DAV:resource-must-be-null). emersion never checks, and there
	// is no unique (user_id, path) index, so without this a repeat request
	// inserted a second calendar at the same path. Resolve the URL the way
	// every other DAV request does, so a shared calendar's URL counts too.
	if _, _, _, err := b.resolvePathUncapped(ctx, cal.Path); err == nil {
		return webdav.NewHTTPError(http.StatusMethodNotAllowed, errors.New("caldav: a collection already exists at this URL"))
	}

	calPath := parts[3]
	c := &calendar.Calendar{
		UUID:                uuid.New().String(),
		UserID:              u.ID,
		Path:                calPath,
		Name:                cal.Name,
		Description:         cal.Description,
		Color:               "#3788d8",
		Timezone:            "UTC",
		SupportedComponents: calendar.ComponentSetBoth,
	}
	// The MKCALENDAR / extended MKCOL properties go-webdav cannot carry
	// (validated beforehand by prepareCollectionMkcol, mkcol.go).
	if props, ok := mkcolCalendarPropsFrom(ctx); ok {
		props.applyTo(c)
	}
	// SyncToken/CTag are minted by Create together with a change-log anchor row.
	return b.calendarRepo.Create(ctx, c)
}

func (b *CalDAVBackend) GetCalendarObject(ctx context.Context, p string, req *caldav.CalendarCompRequest) (*caldav.CalendarObject, error) {
	c, _, perm, err := b.ResolvePath(ctx, p)
	if err != nil {
		return nil, err
	}

	// A request without an object segment ("/dav/{user}/calendars/{cal}/")
	// targets the collection, not an object — there is no object to GET.
	parts := strings.Split(strings.Trim(p, "/"), "/")
	if len(parts) < 5 {
		return nil, webdav.NewHTTPError(http.StatusNotFound, nil)
	}
	objPath := parts[4]

	obj, err := b.calendarRepo.GetCalendarObjectByPath(ctx, c.ID, objPath)
	if err != nil || obj == nil {
		return nil, webdav.NewHTTPError(http.StatusNotFound, nil)
	}

	// Build ACL based on perm
	// Permission check happens before mapping the object.

	if perm == calendar.PermissionNone {
		return nil, webdav.NewHTTPError(http.StatusForbidden, nil)
	}

	return b.mapCalendarObject(ctx, p, obj)
}

func (b *CalDAVBackend) ListCalendarObjects(ctx context.Context, p string, req *caldav.CalendarCompRequest) ([]caldav.CalendarObject, error) {
	members, err := b.collectionMembers(ctx, p, nil)
	if err != nil {
		return nil, err
	}
	objects := make([]caldav.CalendarObject, 0, len(members))
	for _, member := range members {
		objects = append(objects, member.object)
	}
	return objects, nil
}

// collectionMembers resolves the calendar collection at p and returns its
// objects, decoded, together with their denormalised series end (which the
// VTODO time-range matcher needs). An object whose stored iCalendar does not
// decode is left out, as it always was.
//
// Two shortcuts keep the work proportional to what is asked (#268, finding 5):
// a request that serves no calendar-data (calendarDataSkipped: a Depth 1
// PROPFIND for ETags) reads no bodies and decodes nothing, and a VEVENT
// time-range query (window non-nil) reads only the objects the indexed times
// do not rule out, a superset the caller still filters exactly.
func (b *CalDAVBackend) collectionMembers(ctx context.Context, p string, window *eventWindow) ([]queryCandidate, error) {
	c, _, perm, err := b.ResolvePath(ctx, p)
	if err != nil {
		return nil, err
	}

	if perm == calendar.PermissionNone {
		return nil, webdav.NewHTTPError(http.StatusForbidden, nil)
	}

	var objects []*calendar.CalendarObject
	switch {
	case calendarDataSkipped(ctx):
		objects, err = b.calendarRepo.GetCalendarObjectsMeta(ctx, c.ID)
	case window != nil:
		objects, err = b.calendarRepo.GetCalendarObjectsOverlapping(ctx, c.ID, window.start, window.end)
	default:
		objects, err = b.calendarRepo.GetCalendarObjects(ctx, c.ID)
	}
	if err != nil {
		return nil, err
	}

	members := make([]queryCandidate, 0, len(objects))
	for _, obj := range objects {
		co, err := b.mapCalendarObject(ctx, path.Join(p, obj.Path), obj)
		if err == nil {
			members = append(members, queryCandidate{object: *co, recurrenceEnd: obj.RecurrenceEndTime})
		}
	}
	return members, nil
}

func (b *CalDAVBackend) QueryCalendarObjects(ctx context.Context, p string, query *caldav.CalendarQuery) ([]caldav.CalendarObject, error) {
	members, err := b.collectionMembers(ctx, p, eventQueryWindow(query))
	if err != nil {
		return nil, err
	}
	// Apply the query's CompFilter (e.g. VEVENT time-range) so that clients
	// like Apple Calendar / Thunderbird / DAVx5 only see the objects that fall
	// inside the window they requested. Without this, every calendar-query
	// REPORT effectively behaves like an unfiltered list. A VTODO time-range
	// is matched in caldav_vtodo_filter.go (#170); everything else by go-webdav.
	return filterCalendarQuery(query, members)
}

func (b *CalDAVBackend) PutCalendarObject(ctx context.Context, p string, icalCal *ical.Calendar, opts *caldav.PutCalendarObjectOptions) (*caldav.CalendarObject, error) {
	c, _, perm, err := b.ResolvePath(ctx, p)
	if err != nil {
		return nil, err
	}

	// Check Write Permission
	if perm != calendar.PermissionOwner && perm != calendar.PermissionReadWrite {
		return nil, webdav.NewHTTPError(http.StatusForbidden, nil)
	}

	// A PUT without an object segment ("/dav/{user}/calendars/{cal}/")
	// targets the collection itself, which is not a writable resource.
	parts := strings.Split(strings.Trim(p, "/"), "/")
	if len(parts) < 5 {
		return nil, webdav.NewHTTPError(http.StatusMethodNotAllowed, nil)
	}
	objPath := parts[4]

	if err := checkSupportedComponents(icalCal, calendarComponentSet(c.SupportedComponents)); err != nil {
		return nil, err
	}

	// A calendar object resource must hold one UID and one component type
	// (RFC 4791 §4.1). That is the client's mistake: answer with the
	// valid-calendar-object-resource precondition, not a 500. The library
	// check passes an object without any calendar component (an empty
	// VCALENDAR, only VTIMEZONEs) or without a UID, so reject those here.
	compType, uid, err := caldav.ValidateCalendarObject(icalCal)
	if err != nil || compType == "" || uid == "" {
		return nil, caldav.NewPreconditionError(caldav.PreconditionValidCalendarObjectResource)
	}

	// Fix up missing required properties
	if icalCal.Props.Get(ical.PropProductID) == nil {
		icalCal.Props.SetText(ical.PropProductID, calendar.ProductID)
	}
	if icalCal.Props.Get(ical.PropVersion) == nil {
		icalCal.Props.SetText(ical.PropVersion, "2.0")
	}

	for _, comp := range icalCal.Children {
		if comp.Name == ical.CompEvent || comp.Name == ical.CompToDo {
			if comp.Props.Get(ical.PropDateTimeStamp) == nil {
				// UTC, or go-ical writes DTSTAMP;TZID=Local:… (RFC 5545 §3.8.7.2, F04).
				comp.Props.SetDateTime(ical.PropDateTimeStamp, time.Now().UTC())
			}
		}
	}

	// The encoder enforces RFC 5545 (exactly one UID, at most one SUMMARY,
	// not both DTEND and DURATION, …). Writing into a strings.Builder cannot
	// fail, so an error here means the body is not valid iCalendar:
	// valid-calendar-data (RFC 4791 §5.3.2.1), checked before any lookup.
	var icalData strings.Builder
	if err := ical.NewEncoder(&icalData).Encode(icalCal); err != nil {
		return nil, caldav.NewPreconditionError(caldav.PreconditionValidCalendarData)
	}
	data := icalData.String()

	// A swallowed lookup error would make a transient DB failure look like a
	// missing object, turning what should be an update into a create (and
	// skipping the UID-change / no-uid-conflict checks below). Only a genuine
	// "not found" means we should proceed as a create.
	existing, err := b.calendarRepo.GetCalendarObjectByPath(ctx, c.ID, objPath)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	// Honor If-Match / If-None-Match preconditions (RFC 4791 §5.3.4). Without
	// these, two concurrent clients would silently overwrite each other.
	if opts != nil {
		if opts.IfNoneMatch.IsSet() && existing != nil {
			// If-None-Match: * (or any) with an existing resource → 412.
			return nil, webdav.NewHTTPError(http.StatusPreconditionFailed, nil)
		}
		if opts.IfMatch.IsSet() {
			if existing == nil {
				return nil, webdav.NewHTTPError(http.StatusPreconditionFailed, nil)
			}
			ok, _ := opts.IfMatch.MatchETag(existing.ETag)
			if !ok {
				return nil, webdav.NewHTTPError(http.StatusPreconditionFailed, nil)
			}
		}
	}

	// A PUT must not change an existing resource's UID. RFC 4791 binds the UID
	// to the resource for its lifetime; silently accepting a different UID would
	// leave the stored uid column, the no-uid-conflict lookup, and the sync log
	// stale, letting a later resource legitimately reuse the old UID and produce
	// two objects with the same UID. Reject rather than silently rename.
	if existing != nil && existing.UID != uid {
		return nil, caldav.NewPreconditionError(caldav.PreconditionNoUIDConflict)
	}

	// no-uid-conflict (RFC 4791 §5.3.2): a different resource in this calendar
	// must not already own this UID.
	other, err := b.calendarRepo.GetCalendarObjectByUID(ctx, c.ID, uid)
	if err != nil {
		return nil, err
	}
	if other != nil && other.Path != objPath {
		return nil, caldav.NewPreconditionError(caldav.PreconditionNoUIDConflict)
	}

	etag := calendar.NewETag()

	var obj *calendar.CalendarObject
	if existing != nil {
		existing.ICalData = data
		existing.ETag = etag
		// Rederive all denormalized columns (component type, times,
		// recurrence_end_time, content length) from the stored data.
		if err := existing.PopulateDenormFieldsFromICal(); err != nil {
			return nil, webdav.NewHTTPError(http.StatusBadRequest, err)
		}
		if err := b.calendarRepo.UpdateCalendarObject(ctx, existing); err != nil {
			return nil, err
		}
		obj = existing
	} else {
		newObj := &calendar.CalendarObject{
			UUID:       uuid.New().String(),
			CalendarID: c.ID,
			Path:       objPath,
			UID:        uid,
			ETag:       etag,
			ICalData:   data,
		}
		if err := newObj.PopulateDenormFieldsFromICal(); err != nil {
			return nil, webdav.NewHTTPError(http.StatusBadRequest, err)
		}
		if err := b.calendarRepo.CreateCalendarObject(ctx, newObj); err != nil {
			return nil, err
		}
		obj = newObj
	}

	// The calendar go-webdav parsed (and the fix-ups above completed) is what
	// was stored, so it is handed back as is instead of decoding data again
	// (#268); go-webdav's PUT only reads the ETag and times anyway.
	return &caldav.CalendarObject{
		Path:          p,
		Data:          icalCal,
		ETag:          obj.ETag,
		ContentLength: int64(obj.ContentLength),
		ModTime:       obj.UpdatedAt,
	}, nil
}

func (b *CalDAVBackend) DeleteCalendarObject(ctx context.Context, p string) error {
	c, u, perm, err := b.ResolvePath(ctx, p)
	if err != nil {
		return err
	}

	// emersion/go-webdav dispatches every DELETE through this method,
	// including DELETE on the calendar collection itself. Detect that
	// case by path shape ("/dav/{user}/calendars/{cal}/" has no object
	// segment) and delete the whole calendar. Only the owner may.
	//
	// This is checked BEFORE the object-write permission below, and against
	// ownership rather than PermissionOwner: ResolvePath caps a subscribed
	// calendar at read-only, and testing perm here would leave its owner
	// unable to delete their own subscription from a DAV client.
	parts := strings.Split(strings.Trim(p, "/"), "/")
	if len(parts) < 5 {
		if c.UserID != u.ID {
			return webdav.NewHTTPError(http.StatusForbidden, nil)
		}
		// The generated birthday calendar (#254) cannot be deleted; it would
		// come back on the next rebuild.
		if c.Generated {
			return webdav.NewHTTPError(http.StatusForbidden, nil)
		}
		// The same cascade as the REST delete: events, change log, shares,
		// subscription and public link go with the calendar, in one
		// transaction.
		return b.calendarRepo.Delete(ctx, c.ID)
	}

	// Check Write Permission for the object delete.
	if perm != calendar.PermissionOwner && perm != calendar.PermissionReadWrite {
		return webdav.NewHTTPError(http.StatusForbidden, nil)
	}

	objPath := parts[4]

	obj, err := b.calendarRepo.GetCalendarObjectByPath(ctx, c.ID, objPath)
	if err != nil || obj == nil {
		return webdav.NewHTTPError(http.StatusNotFound, nil)
	}

	return b.deleteObject(ctx, obj)
}

// deleteObject deletes one calendar object by its kind. A task (VTODO) is
// deleted for good, exactly like the REST task DELETE (#170, user decision
// after story 23): no deleted_at tombstone, and the "deleted" change-log row
// with the calendar's new sync token is written in the same transaction. A
// row that is already gone when the delete runs (a concurrent DELETE won) is
// a 404 with nothing recorded, as over REST. Every other object (an event)
// keeps the soft delete.
func (b *CalDAVBackend) deleteObject(ctx context.Context, obj *calendar.CalendarObject) error {
	if !obj.IsTask() {
		return b.calendarRepo.DeleteCalendarObject(ctx, obj)
	}
	err := b.calendarRepo.HardDeleteCalendarObject(ctx, obj)
	if errors.Is(err, calendar.ErrNotFound) {
		return webdav.NewHTTPError(http.StatusNotFound, nil)
	}
	return err
}

func (b *CalDAVBackend) GetCalendarObjectByPath(ctx context.Context, calendarID uint, path string) (*calendar.CalendarObject, error) {
	return b.calendarRepo.GetCalendarObjectByPath(ctx, calendarID, path)
}

// ResolvePath resolves a path to a calendar, user, and permission.
//
// The permission is capped at read-only for a subscribed calendar (story 100),
// which is what makes PUT and DELETE on its objects return 403 to a DAV client
// without either of those handlers knowing subscriptions exist. Collection-
// level operations that are the OWNER's prerogative — deleting the collection,
// PROPPATCHing its displayname — must therefore compare c.UserID against the
// authenticated user rather than testing for PermissionOwner, or they would
// lock the owner out of their own subscription.
func (b *CalDAVBackend) ResolvePath(ctx context.Context, p string) (*calendar.Calendar, *user.User, calendar.CalendarPermission, error) {
	c, u, perm, err := b.resolvePathUncapped(ctx, p)
	if err != nil {
		return c, u, perm, err
	}
	return c, u, calendar.EffectivePermission(c, perm), nil
}

// resolvePathUncapped does the actual lookup, reporting the permission the
// ownership/share model grants before the subscription cap is applied.
func (b *CalDAVBackend) resolvePathUncapped(ctx context.Context, p string) (*calendar.Calendar, *user.User, calendar.CalendarPermission, error) {
	u, ok := UserFromContext(ctx)
	if !ok {
		return nil, nil, calendar.PermissionNone, webdav.NewHTTPError(http.StatusUnauthorized, nil)
	}

	parts := strings.Split(strings.Trim(p, "/"), "/")
	if len(parts) < 4 || parts[0] != "dav" || parts[1] != u.Username || parts[2] != "calendars" {
		return nil, nil, calendar.PermissionNone, webdav.NewHTTPError(http.StatusNotFound, nil)
	}

	calPath := parts[3]

	// The request already resolved this segment (a multiget resolves it once
	// per href, a listing once per member): reuse it (#268).
	cache := collectionCacheFrom(ctx)
	if c, perm, ok := cache.calendar(calPath); ok {
		return c, u, perm, nil
	}

	// 1. An owned calendar at this path. It shadows a share whose UUID or
	// legacy path collides with it.
	c, err := b.calendarRepo.GetByPath(ctx, u.ID, calPath)
	if err == nil && c != nil {
		cache.putCalendar(calPath, c, calendar.PermissionOwner, false)
		return c, u, calendar.PermissionOwner, nil
	}

	// 2. A calendar shared with the user, matched by its UUID (the path shares
	// are advertised under) or by the owner's legacy path, so clients still
	// connected to the old URL don't 404 mid-flight. One join (#268).
	s, err := b.shareRepo.FindCalendarShareForUser(ctx, u.ID, calPath)
	if err != nil || s == nil {
		return nil, nil, calendar.PermissionNone, webdav.NewHTTPError(http.StatusNotFound, nil)
	}
	perm := calendar.PermissionRead
	if s.Permission == "read-write" {
		perm = calendar.PermissionReadWrite
	}
	cache.putCalendar(calPath, &s.Calendar, perm, false)
	return &s.Calendar, u, perm, nil
}

func (b *CalDAVBackend) GetSyncChanges(ctx context.Context, calendarPath, token string) ([]*calendar.SyncChangeLog, string, error) {
	c, _, perm, err := b.ResolvePath(ctx, calendarPath)
	if err != nil {
		return nil, "", err
	}

	if perm == calendar.PermissionNone {
		return nil, "", webdav.NewHTTPError(http.StatusForbidden, nil)
	}

	changes, err := b.calendarRepo.GetChangesSinceToken(ctx, c.ID, token)
	if err != nil {
		return nil, "", err
	}

	return changes, c.SyncToken, nil
}

func (b *CalDAVBackend) mapCalendar(username string, c *calendar.Calendar, permission calendar.CalendarPermission) *caldav.Calendar {
	// Set Description
	desc := c.Description
	if desc == "" {
		if permission == calendar.PermissionOwner {
			desc = "My Calendar"
		} else {
			desc = "Shared Calendar"
			if c.Owner.Username != "" {
				desc = fmt.Sprintf("Shared Calendar (%s)", c.Owner.Username)
			}
		}
	}

	pathSeg := c.Path
	if permission != calendar.PermissionOwner {
		// Shared calendars are addressed by UUID: the owner's path segment can
		// collide with one of the recipient's own paths (or another share's),
		// and both would then occupy the same DAV URL — making the share
		// unreachable and misrouting writes into the owned calendar. UUIDs are
		// globally unique, so collisions become impossible.
		pathSeg = c.UUID
	}

	return &caldav.Calendar{
		Path:                  fmt.Sprintf("/dav/%s/calendars/%s/", username, pathSeg),
		Name:                  c.Name,
		Description:           desc,
		SupportedComponentSet: calendarComponentSet(c.SupportedComponents),
	}
}

// mapCalendarObject converts a stored object for go-webdav. Data is the
// decoded iCalendar, except on a request that serves no calendar-data
// (calendarDataSkipped), where it stays nil and nothing is decoded (#268).
func (b *CalDAVBackend) mapCalendarObject(ctx context.Context, p string, obj *calendar.CalendarObject) (*caldav.CalendarObject, error) {
	co := &caldav.CalendarObject{
		Path:          p,
		ETag:          obj.ETag,
		ContentLength: int64(obj.ContentLength),
		ModTime:       obj.UpdatedAt,
	}
	if calendarDataSkipped(ctx) {
		return co, nil
	}
	cal, err := ical.NewDecoder(strings.NewReader(obj.ICalData)).Decode()
	if err != nil {
		return nil, err
	}
	co.Data = cal
	return co, nil
}
