package addressbook

import (
	"context"
	"time"
)

// ObjectQueryFilter defines filters for querying address objects at database level
type ObjectQueryFilter struct {
	PropertyName    string // vCard property to filter on (e.g., "FN", "EMAIL")
	MatchType       string // "equals", "contains", "starts-with", "ends-with"
	SearchText      string // The text to match
	IsNotDefined    bool   // True if filtering for missing property
	NegateCondition bool   // True to invert the match
}

// ObjectQuery contains query parameters for address object filtering
type ObjectQuery struct {
	Filters []ObjectQueryFilter
	Limit   int
}

type Repository interface {
	Create(ctx context.Context, addressBook *AddressBook) error
	GetByID(ctx context.Context, id uint) (*AddressBook, error)
	GetByUUID(ctx context.Context, uuid string) (*AddressBook, error)
	GetByUserAndPath(ctx context.Context, userID uint, path string) (*AddressBook, error)
	ListByUserID(ctx context.Context, userID uint) ([]AddressBook, error)
	Update(ctx context.Context, addressBook *AddressBook) error
	// UpdateMetadata persists an address-book rename (name/description only) and
	// advances the sync token via a change-log anchor row, atomically in a single
	// transaction. It updates only the named columns (never sync_token/c_tag from
	// the possibly-stale passed struct) and mints a fresh token in the same tx.
	UpdateMetadata(ctx context.Context, addressBook *AddressBook) error
	// Delete permanently removes an address book by ID together with everything
	// in it — contacts, their photos, change log, shares — in one transaction.
	// Callers need not (and should not) clean up after it.
	Delete(ctx context.Context, id uint) error
	CreateObject(ctx context.Context, object *AddressObject) error
	GetObjectByID(ctx context.Context, id uint) (*AddressObject, error)
	GetObjectByPath(ctx context.Context, addressBookID uint, path string) (*AddressObject, error)
	GetObjectByUID(ctx context.Context, addressBookID uint, uid string) (*AddressObject, error)
	ListObjects(ctx context.Context, addressBookID uint, limit, offset int, sort, order string) ([]AddressObject, int64, error)
	QueryObjects(ctx context.Context, addressBookID uint, query *ObjectQuery) ([]AddressObject, error)
	GetObjectByUUID(ctx context.Context, uuid string) (*AddressObject, error)
	UpdateObject(ctx context.Context, object *AddressObject) error
	// MoveObject reassigns an object to a new address book (object.AddressBookID
	// must already be set to the target) and, atomically in a single
	// transaction, records a "modified" change on the target book and a
	// "deleted" change on the source book so both collections' sync clients
	// converge. Used by the cross-book contact move use case.
	MoveObject(ctx context.Context, object *AddressObject, sourceAddressBookID uint) error
	DeleteObjectByUUID(ctx context.Context, uuid string) error

	// SearchObjectsInBooks searches contacts across an explicit set of address
	// books. The caller resolves which books it may read — including books merely
	// shared with it (#53) — and this is the ONLY contact-search entry point, so
	// that resolution can't be bypassed. The owner-scoped predecessor
	// (SearchObjects, filtered on address_books.user_id) was removed in #162: it
	// could not reach a shared book, so a contact the caller could see and edit
	// disappeared as soon as they searched for it. An empty slice matches nothing
	// rather than everything. query is a case-insensitive substring of the name,
	// e-mail, phone or organization columns, with LIKE wildcards matched literally.
	SearchObjectsInBooks(ctx context.Context, addressBookIDs []uint, query string, limit, offset int) ([]AddressObject, error)

	// GetUserPermission resolves a user's effective permission on an address
	// book, accounting for both ownership and shares (#53). Returns
	// PermissionNone — never an error — when the book is missing or the user
	// has no share on it, so callers can treat "no access" and "not found"
	// identically without leaking existence. Mirrors
	// calendar.CalendarRepository.GetUserPermission.
	GetUserPermission(ctx context.Context, addressBookID, userID uint) (AddressBookPermission, error)

	// CountContactsByUserID counts all contacts across all address books for a user
	CountContactsByUserID(ctx context.Context, userID uint) (int64, error)

	// Sync-related methods for WebDAV-Sync (RFC 6578)
	GetChangesSinceToken(ctx context.Context, addressBookID uint, token string) ([]*SyncChangeLog, error)
	// GetObjectETags is the address-book twin of
	// calendar.CalendarRepository.GetObjectETags: path -> ETag of the live
	// contacts at paths (nil = all), never touching vCard bodies or photos.
	GetObjectETags(ctx context.Context, addressBookID uint, paths []string) (map[string]string, error)
	// PruneChangeLog is calendar.CalendarRepository.PruneChangeLog for the
	// address-book change log.
	PruneChangeLog(ctx context.Context, before time.Time) (int64, error)
	// ListObjectKeys returns ID, UUID, UID and Path of every live contact of
	// the book, in id order, without bodies or photos: what an import checks
	// duplicates and free paths against (#268).
	ListObjectKeys(ctx context.Context, addressBookID uint) ([]AddressObject, error)
	// ApplyImport stores a batch of imported contacts in ONE transaction
	// (#268), as CreateObject and DeleteObjectByUUID would one by one: for each
	// write the Replace contact (if set) is soft-deleted with its photo row and
	// logged "deleted", then Create (its PHOTO moved to the photo table) is
	// inserted and logged "created". Every change-log row gets its own sync
	// token; the book's token and ctag are written once. All or nothing.
	// birthdays reports whether a stored or replaced contact has a birthday: the
	// caller then calls RebuildBirthdays once, after its last batch (#283).
	ApplyImport(ctx context.Context, addressBookID uint, writes []ImportWrite) (birthdays bool, err error)
	// RebuildBirthdays rebuilds the birthday calendars of the book's owner and
	// readers (BirthdaySync.UsersChanged). A failure is only logged.
	RebuildBirthdays(ctx context.Context, addressBookID uint)
	RecordChange(ctx context.Context, addressBookID uint, path, uid, changeType string) error
}

// ImportWrite is one contact a bulk import stores through ApplyImport: Create,
// after deleting Replace (an existing contact of the same book) when the
// import replaces a duplicate.
type ImportWrite struct {
	Replace *AddressObject
	Create  *AddressObject
}
