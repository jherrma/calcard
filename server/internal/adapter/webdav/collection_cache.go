package webdav

import (
	"context"
	"sync"

	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/jherrma/caldav-server/internal/domain/calendar"
)

// collectionCache memoizes, for ONE request, which collection a URL segment
// of the caller's home names and with which permission (#268, finding 4).
// go-webdav resolves the collection again for every href of a multiget and
// every member of a listing, and a shared collection cost a miss on the owned
// path plus a load of all the caller's shares each time; a 200-href multiget
// on a shared calendar ran about 800 collection queries.
//
// It lives in the request context (Handler.Handler attaches a fresh one), so
// nothing outlives the request: a share revoked or a collection renamed or
// deleted by another request is seen by the next one, exactly as before. Only
// successful resolutions are kept, so a MKCOL that finds the URL free and then
// creates the collection never reads a stale miss. Entries are copies, so a
// caller cannot change what the next lookup in the request sees. A backend
// used without the handler (unit tests) has no cache and resolves every time.
type collectionCache struct {
	mu        sync.Mutex
	calendars map[string]cachedCalendar
	books     map[string]cachedAddressBook
}

type cachedCalendar struct {
	cal  calendar.Calendar
	perm calendar.CalendarPermission
}

type cachedAddressBook struct {
	book addressbook.AddressBook
	perm string
}

const collectionCacheKey contextKey = "collection-cache"

// withCollectionCache returns ctx with a fresh, empty collection cache.
func withCollectionCache(ctx context.Context) context.Context {
	return context.WithValue(ctx, collectionCacheKey, &collectionCache{
		calendars: map[string]cachedCalendar{},
		books:     map[string]cachedAddressBook{},
	})
}

func collectionCacheFrom(ctx context.Context) *collectionCache {
	c, _ := ctx.Value(collectionCacheKey).(*collectionCache)
	return c
}

// calendar answers a copy of the calendar cached for segment.
func (c *collectionCache) calendar(segment string) (*calendar.Calendar, calendar.CalendarPermission, bool) {
	if c == nil {
		return nil, calendar.PermissionNone, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.calendars[segment]
	if !ok {
		return nil, calendar.PermissionNone, false
	}
	cal := e.cal
	return &cal, e.perm, true
}

// putCalendar caches a copy of cal under segment. With onlyNew an existing
// entry is kept: a listing seeds owned calendars first, and an owned calendar
// shadows a share on the same segment, as resolvePathUncapped decides.
func (c *collectionCache) putCalendar(segment string, cal *calendar.Calendar, perm calendar.CalendarPermission, onlyNew bool) {
	if c == nil || cal == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.calendars[segment]; exists && onlyNew {
		return
	}
	c.calendars[segment] = cachedCalendar{cal: *cal, perm: perm}
}

// addressBook answers a copy of the address book cached for segment.
func (c *collectionCache) addressBook(segment string) (*addressbook.AddressBook, string, bool) {
	if c == nil {
		return nil, "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.books[segment]
	if !ok {
		return nil, "", false
	}
	ab := e.book
	return &ab, e.perm, true
}

// putAddressBook caches a copy of ab under segment; onlyNew as putCalendar.
func (c *collectionCache) putAddressBook(segment string, ab *addressbook.AddressBook, perm string, onlyNew bool) {
	if c == nil || ab == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.books[segment]; exists && onlyNew {
		return
	}
	c.books[segment] = cachedAddressBook{book: *ab, perm: perm}
}
