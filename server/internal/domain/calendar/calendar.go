package calendar

import (
	"crypto/rand"
	"fmt"
	"strings"
	"time"

	"github.com/jherrma/caldav-server/internal/domain/user"
	"gorm.io/gorm"
)

// CalendarPermission represents access level
type CalendarPermission int

const (
	PermissionNone CalendarPermission = iota
	PermissionRead
	PermissionReadWrite
	PermissionOwner
)

// Calendar represents a calendar collection
type Calendar struct {
	ID   uint   `gorm:"primaryKey" json:"id"`
	UUID string `gorm:"uniqueIndex;size:36;not null" json:"uuid"`
	// UserID is the owner's internal primary key. Never serialised (P03): API
	// clients address users by UUID, and a sharee must not learn the owner's
	// numeric id. The list endpoint exposes the owner via its `owner` block.
	UserID              uint       `gorm:"index;not null" json:"-"`
	Owner               user.User  `gorm:"foreignKey:UserID" json:"-"`
	Path                string     `gorm:"size:255;not null" json:"path"` // URL path component
	Name                string     `gorm:"size:255;not null" json:"name"`
	Description         string     `gorm:"size:1000" json:"description"`
	Color               string     `gorm:"size:7;not null" json:"color"` // #RRGGBB
	Timezone            string     `gorm:"size:50;not null" json:"timezone"`
	SupportedComponents string     `gorm:"size:100;not null" json:"supported_components"` // "VEVENT,VTODO"
	SyncToken           string     `gorm:"size:64;not null;default:''" json:"sync_token"`
	CTag                string     `gorm:"column:ctag;size:64;not null;default:''" json:"ctag"`
	PublicToken         *string    `gorm:"uniqueIndex;size:64" json:"-"`
	PublicEnabled       bool       `gorm:"default:false" json:"public_enabled"`
	PublicEnabledAt     *time.Time `json:"public_enabled_at,omitempty"`
	// Subscribed marks a calendar as the local mirror of a remote iCalendar
	// feed (story 100). Its details live in the CalendarSubscription sidecar.
	//
	// The flag makes the collection read-only to EVERY write path — REST,
	// CalDAV and MCP alike, and to the owner as much as to a sharee: the next
	// refresh replaces the collection's contents wholesale, so a write here
	// would be silently discarded, which is worse than being refused. The
	// owner keeps full control of the collection itself (rename, recolor,
	// share, delete) because those are ownership decisions, not object writes.
	Subscribed bool           `gorm:"not null;default:false" json:"subscribed"`
	CreatedAt  time.Time      `json:"created_at"`
	UpdatedAt  time.Time      `json:"updated_at"`
	DeletedAt  gorm.DeletedAt `gorm:"index" json:"-"`

	// Generated marks a calendar the server writes itself (#254): the
	// user's "Birthdays" calendar, regenerated from the birthdays of every
	// address book they can read. Like Subscribed it is read-only to every
	// object write (EffectivePermission), but it is not Subscribed: #169
	// alarms skip subscribed calendars and must fire for birthdays. The owner
	// may rename and recolour it and enable its public link; it cannot be
	// deleted or shared (the birthday use cases refuse it).
	Generated bool `gorm:"not null;default:false" json:"generated"`
}

// TableName specifies the table name for Calendar
func (Calendar) TableName() string {
	return "calendars"
}

// GenerateSyncToken generates a new sync token from timestamp + random
// component. RFC 6578 §6.4 requires the sync token to be a URI, so it carries
// the same "data:," scheme the addressbook domain already uses. Tokens are
// compared by exact string equality against stored change-log rows, so tokens
// clients already hold keep resolving; only newly minted ones gain the prefix.
func GenerateSyncToken() string {
	timestamp := time.Now().UnixNano()
	randomBytes := make([]byte, 8)
	rand.Read(randomBytes)
	return fmt.Sprintf("data:,%d-%x", timestamp, randomBytes)
}

// GenerateCTag generates a new CTag (same format as sync token). getctag is an
// opaque per-collection string to clients, so the "data:," prefix it inherits
// from GenerateSyncToken is harmless.
func GenerateCTag() string {
	return GenerateSyncToken()
}

// NewETag generates a new ETag value. The value is stored UNQUOTED; the
// transport layer (go-webdav, and the hand-rolled sync REPORT) adds the
// surrounding quotes when serializing. Never store a quoted ETag.
//
// Deliberately NOT the sync-token format: ETags travel in If-Match /
// If-None-Match headers, where a "data:," prefix (note the comma) invites naive
// header-list parsers to split the value.
func NewETag() string {
	randomBytes := make([]byte, 8)
	_, _ = rand.Read(randomBytes)
	return fmt.Sprintf("%d-%x", time.Now().UnixNano(), randomBytes)
}

// GenerateRandomColor generates a random hex color
func GenerateRandomColor() string {
	colors := []string{
		"#3788d8", // Blue
		"#ff5733", // Red-Orange
		"#28a745", // Green
		"#ffc107", // Yellow
		"#6f42c1", // Purple
		"#fd7e14", // Orange
		"#20c997", // Teal
		"#e83e8c", // Pink
	}
	randomBytes := make([]byte, 1)
	rand.Read(randomBytes)
	return colors[int(randomBytes[0])%len(colors)]
}

// UpdateSyncTokens updates both sync token and ctag
func (c *Calendar) UpdateSyncTokens() {
	c.SyncToken = GenerateSyncToken()
	c.CTag = GenerateCTag()
}

// EffectivePermission caps a resolved permission at read-only for a subscribed
// calendar (story 100).
//
// It is the single place the "a subscription is read-only" rule is expressed,
// and every adapter that resolves a permission — REST, CalDAV, MCP — funnels
// through it, so the rule cannot hold on one protocol and not another. Capping
// the PERMISSION rather than adding a separate check at each write site is
// what makes that work: a write path that already refuses PermissionRead needs
// no new code and cannot be forgotten.
//
// It caps only object-level access. Ownership of the collection is unaffected,
// so the owner can still rename, recolour, share and delete a subscribed
// calendar; those sites check cal.UserID directly.
//
// The generated birthday calendar (#254, Generated) is capped the same way:
// the server rewrites it from the contacts, so a client's write would be lost.
func EffectivePermission(cal *Calendar, perm CalendarPermission) CalendarPermission {
	if cal != nil && (cal.Subscribed || cal.Generated) && perm > PermissionRead {
		return PermissionRead
	}
	return perm
}

// SupportsComponent reports whether cal stores calendar objects of
// componentType (ComponentEvent or ComponentToDo). It is the one component-set
// rule (#170): the CalDAV supported-calendar-component-set is built from it
// (webdav calendarComponentSet, which DAV PUT also enforces), and the REST event
// writes and move, the task writes and the calendar import check it (through
// RequireComponent). Feed sync is exempt: subscribed calendars are mixed.
//
// SupportedComponents is the comma list MKCALENDAR stores ("VEVENT", "VTODO",
// "VEVENT,VTODO"). An empty value is a legacy row and means both components, as
// an absent supported-calendar-component-set does (RFC 4791 §5.2.3). Names
// compare exactly: they are stored upper-case, and go-ical upper-cases the
// component names it decodes. A nil calendar stores nothing.
func SupportsComponent(cal *Calendar, componentType string) bool {
	if cal == nil {
		return false
	}
	listed := false
	for _, comp := range strings.Split(cal.SupportedComponents, ",") {
		comp = strings.TrimSpace(comp)
		if comp == "" {
			continue
		}
		if comp == componentType {
			return true
		}
		listed = true
	}
	return !listed && (componentType == ComponentEvent || componentType == ComponentToDo)
}

// RequireComponent returns nil when cal stores componentType (SupportsComponent)
// and otherwise the refusal every write path reports: an error matching
// ErrComponentNotStored and ErrInvalidInput whose message is
// "This calendar does not store events" for a VEVENT and
// "This calendar does not store tasks" for a VTODO.
func RequireComponent(cal *Calendar, componentType string) error {
	if SupportsComponent(cal, componentType) {
		return nil
	}
	return componentNotStoredError(componentType)
}

// Calendar kinds (#170): what a calendar collection is for, in the words of
// the REST API. A kind is not stored; it is another name for the
// SupportedComponents value, so it can never drift from what CalDAV
// advertises. POST /api/v1/calendars takes one (closed enum, see
// SupportedComponentsForKind) and every calendar response reports one,
// read-only, next to supported_components (KindOf).
const (
	// KindEvents is a calendar: it stores VEVENT only ("VEVENT").
	KindEvents = "events"
	// KindTasks is a task list: it stores VTODO only ("VTODO").
	KindTasks = "tasks"
	// KindBoth is a mixed collection storing VEVENT and VTODO
	// ("VEVENT,VTODO"): every calendar created before #170, a subscription,
	// a MKCALENDAR naming both components or none, or a deliberate choice.
	KindBoth = "both"
)

// SupportedComponentsForKind returns the SupportedComponents value a calendar
// of the given kind stores. The kinds are a closed enum compared exactly
// (lower case, no trimming); anything else, the empty string included, is an
// ErrInvalidInput the caller can correct (REST 400). Applying a default for an
// absent kind is the caller's decision, not this function's.
func SupportedComponentsForKind(kind string) (string, error) {
	switch kind {
	case KindEvents:
		return ComponentEvent, nil
	case KindTasks:
		return ComponentToDo, nil
	case KindBoth:
		return ComponentSetBoth, nil
	}
	return "", Invalidf(`kind must be "events", "tasks" or "both"`)
}

// KindOf derives a calendar's kind from what it stores (SupportsComponent):
// both components is KindBoth (so a legacy "" row is KindBoth, as it
// advertises both over CalDAV), VTODO alone is KindTasks, VEVENT alone is
// KindEvents. A calendar storing neither (no code path writes one; nil
// included) reports KindEvents, the default kind.
func KindOf(cal *Calendar) string {
	events := SupportsComponent(cal, ComponentEvent)
	tasks := SupportsComponent(cal, ComponentToDo)
	switch {
	case events && tasks:
		return KindBoth
	case tasks:
		return KindTasks
	}
	return KindEvents
}
