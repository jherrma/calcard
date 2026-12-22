package repository

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/emersion/go-vcard"
	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/jherrma/caldav-server/internal/domain/sharing"
	"gorm.io/gorm"
)

type AddressBookRepository struct {
	db *gorm.DB
	// birthdays is told after a commit which contacts' dates changed (#254; an
	// import tells it once per batch which users are affected), so the generated birthday calendars follow. Nil in most tests.
	birthdays addressbook.BirthdaySync
}

func NewAddressBookRepository(db *gorm.DB) addressbook.Repository {
	return &AddressBookRepository{db: db}
}

// SetBirthdaySync registers the listener told about contact-date changes
// after each commit (#254). Wired once in routes.go; nil turns it off.
func (r *AddressBookRepository) SetBirthdaySync(s addressbook.BirthdaySync) {
	r.birthdays = s
}

// contactDateChange is what one object write did to the contact's dates: the
// listener is only told when the birthday calendar could show something else.
type contactDateChange struct {
	birthday bool // the birthday (or, with one, the name) changed
}

// replaceContactDates re-derives the contact_dates rows of obj from its vCard
// inside tx (#254), the way PopulateDenormFieldsFromICal keeps the calendar
// columns: every write path of an address object goes through here
// (CreateObject, UpdateObject, MoveObject and the bulk ApplyImport), so the
// rows never drift from the vCard. A value that does not parse yields no row
// and never fails the write. oldName is the contact's name before the write
// ("" for a new contact). It reports whether the birthday calendar is
// affected: the birthday row changed, or the contact has one and its name
// changed.
func replaceContactDates(tx *gorm.DB, obj *addressbook.AddressObject, oldName string) (contactDateChange, error) {
	var old []addressbook.ContactDate
	if err := tx.Where("address_object_id = ?", obj.ID).Order("id").Find(&old).Error; err != nil {
		return contactDateChange{}, err
	}
	rows := addressbook.ParseContactDatesFromVCard(obj.VCardData)
	for i := range rows {
		rows[i].AddressObjectID = obj.ID
		rows[i].AddressBookID = obj.AddressBookID
	}
	// Most writes change no date: leave the rows alone then.
	if !addressbook.SameDates(old, rows) || (len(old) > 0 && old[0].AddressBookID != obj.AddressBookID) {
		if err := tx.Where("address_object_id = ?", obj.ID).Delete(&addressbook.ContactDate{}).Error; err != nil {
			return contactDateChange{}, err
		}
		if len(rows) > 0 {
			if err := tx.Create(&rows).Error; err != nil {
				return contactDateChange{}, err
			}
		}
	}
	oldBirthday, hadBirthday := addressbook.BirthdayOf(old)
	newBirthday, hasBirthday := addressbook.BirthdayOf(rows)
	changed := hadBirthday != hasBirthday ||
		(hasBirthday && (!oldBirthday.SameDate(newBirthday) || oldName != obj.FormattedName || oldBirthday.AddressBookID != obj.AddressBookID))
	return contactDateChange{birthday: changed}, nil
}

// deleteContactDates removes the contact_dates rows of one contact and
// reports whether it had a birthday.
func deleteContactDates(tx *gorm.DB, objectID uint) (bool, error) {
	var n int64
	if err := tx.Model(&addressbook.ContactDate{}).
		Where("address_object_id = ? AND kind = ?", objectID, addressbook.KindBirthday).
		Count(&n).Error; err != nil {
		return false, err
	}
	return n > 0, tx.Where("address_object_id = ?", objectID).Delete(&addressbook.ContactDate{}).Error
}

// notifyContact tells the birthday listener about one contact, after commit.
func (r *AddressBookRepository) notifyContact(ctx context.Context, change contactDateChange, contactUUID string, bookIDs ...uint) {
	if r.birthdays == nil || !change.birthday {
		return
	}
	r.birthdays.ContactChanged(ctx, contactUUID, bookIDs...)
}

func (r *AddressBookRepository) Create(ctx context.Context, ab *addressbook.AddressBook) error {
	// Mint the initial sync token and write a matching "collection" anchor row
	// in the same transaction, so the first sync-collection REPORT hands out a
	// token that corresponds to a real change-log row (avoids the 403
	// valid-sync-token full-resync loop on fresh address books).
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		token := addressbook.GenerateSyncToken()
		ab.SyncToken = token
		ab.CTag = token
		if err := tx.Create(ab).Error; err != nil {
			return err
		}
		return tx.Create(&addressbook.SyncChangeLog{
			AddressBookID: ab.ID,
			ResourcePath:  "",
			ChangeType:    "collection",
			SyncToken:     token,
		}).Error
	})
}

func (r *AddressBookRepository) GetByID(ctx context.Context, id uint) (*addressbook.AddressBook, error) {
	var ab addressbook.AddressBook
	if err := r.db.WithContext(ctx).First(&ab, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil // Or custom Not Found error
		}
		return nil, err
	}
	return &ab, nil
}

// GetUserPermission resolves the user's effective permission on an address
// book: ownership first, then the share table (#53). A missing book or a user
// with no share yields PermissionNone with a nil error — callers map that to a
// 404 rather than distinguishing "gone" from "not yours". Deliberately mirrors
// CalendarRepository.GetUserPermission, including reading the share's raw
// "read"/"read-write" string.
func (r *AddressBookRepository) GetUserPermission(ctx context.Context, addressBookID, userID uint) (addressbook.AddressBookPermission, error) {
	var ab addressbook.AddressBook
	if err := r.db.WithContext(ctx).First(&ab, addressBookID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return addressbook.PermissionNone, nil
		}
		return addressbook.PermissionNone, err
	}

	if ab.UserID == userID {
		return addressbook.PermissionOwner, nil
	}

	var share sharing.AddressBookShare
	err := r.db.WithContext(ctx).
		Where("address_book_id = ? AND shared_with_id = ?", addressBookID, userID).
		First(&share).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return addressbook.PermissionNone, nil
		}
		return addressbook.PermissionNone, err
	}

	if share.Permission == "read-write" {
		return addressbook.PermissionReadWrite, nil
	}
	return addressbook.PermissionRead, nil
}

func (r *AddressBookRepository) GetByUUID(ctx context.Context, uuid string) (*addressbook.AddressBook, error) {
	var ab addressbook.AddressBook
	if err := r.db.WithContext(ctx).Where("uuid = ?", uuid).First(&ab).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &ab, nil
}

func (r *AddressBookRepository) ListByUserID(ctx context.Context, userID uint) ([]addressbook.AddressBook, error) {
	var abs []addressbook.AddressBook
	if err := r.db.WithContext(ctx).Where("user_id = ?", userID).Find(&abs).Error; err != nil {
		return nil, err
	}
	return abs, nil
}

func (r *AddressBookRepository) Update(ctx context.Context, ab *addressbook.AddressBook) error {
	return r.db.WithContext(ctx).Save(ab).Error
}

// UpdateMetadata persists a rename and mints a new sync token atomically. It
// updates only the metadata columns via Select (so a Save of the whole struct
// can't write back the stale sync_token/c_tag the caller loaded at request
// start, clobbering a token a concurrent object PUT just committed) and records
// the collection change in the same transaction (so a mid-rename failure can't
// leave the CTag un-bumped, hiding the new displayname from clients).
func (r *AddressBookRepository) UpdateMetadata(ctx context.Context, ab *addressbook.AddressBook) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&addressbook.AddressBook{}).
			Where("id = ?", ab.ID).
			Select("name", "description").
			Updates(ab).Error; err != nil {
			return err
		}
		return r.recordAddressBookChange(tx, ab.ID, "", "", "collection")
	})
}

// Delete permanently removes an address book and everything in it, in one
// transaction: its contacts with their photos, its change log and its shares
// (purgeAddressBooks). Every delete path — REST, MCP, a DAV client's DELETE on
// the collection — ends here.
func (r *AddressBookRepository) Delete(ctx context.Context, id uint) error {
	// The owner and the readers lose the book's birthdays (#254): collect
	// them before the shares go.
	var affected []uint
	if r.birthdays != nil {
		var err error
		if affected, err = affectedUsers(r.db.WithContext(ctx), []uint{id}); err != nil {
			return err
		}
	}
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return purgeAddressBooks(tx, nil, id)
	})
	if err != nil {
		return err
	}
	if r.birthdays != nil && len(affected) > 0 {
		r.birthdays.UsersChanged(ctx, affected...)
	}
	return nil
}

func (r *AddressBookRepository) GetByUserAndPath(ctx context.Context, userID uint, path string) (*addressbook.AddressBook, error) {
	var ab addressbook.AddressBook
	if err := r.db.WithContext(ctx).Where("user_id = ? AND path = ?", userID, path).First(&ab).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &ab, nil
}

func (r *AddressBookRepository) GetObjectByPath(ctx context.Context, addressBookID uint, path string) (*addressbook.AddressObject, error) {
	var obj addressbook.AddressObject
	if err := r.db.WithContext(ctx).Where("address_book_id = ? AND path = ?", addressBookID, path).First(&obj).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	if err := r.hydrateObjects(ctx, []*addressbook.AddressObject{&obj}); err != nil {
		return nil, err
	}
	return &obj, nil
}

// GetObjectByUID looks up an address object by its vCard UID within a specific
// address book (used for RFC 6352 no-uid-conflict detection on PUT). Returns
// (nil, nil) when not found.
func (r *AddressBookRepository) GetObjectByUID(ctx context.Context, addressBookID uint, uid string) (*addressbook.AddressObject, error) {
	var obj addressbook.AddressObject
	if err := r.db.WithContext(ctx).Where("address_book_id = ? AND uid = ?", addressBookID, uid).First(&obj).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &obj, nil
}

// QueryObjects performs database-level filtering based on CardDAV query parameters.
// It maps vCard property names to database columns.
func (r *AddressBookRepository) QueryObjects(ctx context.Context, addressBookID uint, query *addressbook.ObjectQuery) ([]addressbook.AddressObject, error) {
	var objs []addressbook.AddressObject

	db := r.db.WithContext(ctx).Model(&addressbook.AddressObject{}).Where("address_book_id = ?", addressBookID)

	// Apply filters
	for _, filter := range query.Filters {
		db = r.applyFilter(db, filter)
	}

	// Apply limit
	if query.Limit > 0 {
		db = db.Limit(query.Limit)
	}

	if err := db.Find(&objs).Error; err != nil {
		return nil, err
	}

	if err := r.hydrateObjectSlice(ctx, objs); err != nil {
		return nil, err
	}

	return objs, nil
}

// applyFilter applies a single filter to the query.
func (r *AddressBookRepository) applyFilter(db *gorm.DB, filter addressbook.ObjectQueryFilter) *gorm.DB {
	// Map vCard property names to database columns
	column := r.propertyToColumn(filter.PropertyName)
	if column == "" {
		// Unknown property - can't filter at DB level, skip
		return db
	}

	if filter.IsNotDefined {
		if filter.NegateCondition {
			return db.Where(column + " IS NOT NULL AND " + column + " != ''")
		}
		return db.Where(column + " IS NULL OR " + column + " = ''")
	}

	searchText := strings.ToLower(filter.SearchText)

	var condition string
	var value interface{}

	switch filter.MatchType {
	case "equals":
		condition = "LOWER(" + column + ") = ?"
		value = searchText
	case "starts-with":
		condition = "LOWER(" + column + ") LIKE ? ESCAPE '\\'"
		value = escapeLike(searchText) + "%"
	case "ends-with":
		condition = "LOWER(" + column + ") LIKE ? ESCAPE '\\'"
		value = "%" + escapeLike(searchText)
	case "contains":
		fallthrough
	default:
		condition = "LOWER(" + column + ") LIKE ? ESCAPE '\\'"
		value = "%" + escapeLike(searchText) + "%"
	}

	if filter.NegateCondition {
		return db.Where("NOT ("+condition+")", value)
	}
	return db.Where(condition, value)
}

// escapeLike escapes LIKE wildcards so user input matches literally. Pair with
// `ESCAPE '\'` in the query, and apply BEFORE adding the surrounding %.
func escapeLike(s string) string {
	s = strings.ReplaceAll(s, "\\", "\\\\")
	s = strings.ReplaceAll(s, "%", "\\%")
	s = strings.ReplaceAll(s, "_", "\\_")
	return s
}

// foldedLike builds a case-insensitive "text occurs in any of these columns"
// predicate plus its arguments (F26). A plain LIKE is not portable: SQLite's
// folds ASCII case, PostgreSQL's folds none, so the same search found
// "McpSmith" for "mcpsmith" on one driver and nothing on the other. Both sides
// are lower-cased instead — the column by LOWER(), which is Unicode-aware on
// PostgreSQL and on our SQLite connections (database.NewSQLite replaces the
// ASCII-only built-in), the text in Go, so no untyped parameter is passed to
// LOWER() on PostgreSQL.
func foldedLike(text string, columns ...string) (string, []interface{}) {
	pattern := "%" + escapeLike(strings.ToLower(text)) + "%"
	conds := make([]string, len(columns))
	args := make([]interface{}, len(columns))
	for i, column := range columns {
		conds[i] = "LOWER(" + column + ") LIKE ? ESCAPE '\\'"
		args[i] = pattern
	}
	return strings.Join(conds, " OR "), args
}

// propertyToColumn maps vCard property names to database columns.
func (r *AddressBookRepository) propertyToColumn(property string) string {
	// Normalize property name to uppercase
	prop := strings.ToUpper(property)
	switch prop {
	case "FN":
		return "formatted_name"
	case "N":
		return "family_name" // For N, we primarily match on family_name
	case "EMAIL":
		return "email"
	case "TEL":
		return "phone"
	case "ORG":
		return "organization"
	case "GIVEN-NAME":
		return "given_name"
	case "FAMILY-NAME":
		return "family_name"
	case "UID":
		return "uid"
	default:
		return ""
	}
}

// Address Object methods
// Helpers for Photo Management
func (r *AddressBookRepository) extractPhoto(vcardData string) (string, string, string, error) {
	dec := vcard.NewDecoder(strings.NewReader(vcardData))
	card, err := dec.Decode()
	if err != nil {
		return "", "", "", err
	}

	photoField := card.Get(vcard.FieldPhoto)
	if photoField == nil {
		return vcardData, "", "", nil // No photo, return original
	}

	// Extract photo data
	photoData := photoField.Value

	// Extract type
	photoType := "JPEG" // Default
	if photoField.Params != nil {
		types := photoField.Params.Types()
		if len(types) > 0 {
			photoType = strings.ToUpper(types[0])
		} else {
			// Try "TYPE" param explicitly if Types() helper doesn't catch it
			t := photoField.Params.Get("TYPE")
			if t != "" {
				photoType = strings.ToUpper(t)
			}
		}
	}

	// Remove photo from card
	delete(card, vcard.FieldPhoto)

	// Re-encode card without photo
	var buf bytes.Buffer
	enc := vcard.NewEncoder(&buf)
	if err := enc.Encode(card); err != nil {
		return "", "", "", err
	}

	return buf.String(), photoData, photoType, nil
}

func (r *AddressBookRepository) injectPhoto(vcardData string, photoData string, photoType string) (string, error) {
	if photoData == "" {
		return vcardData, nil
	}

	dec := vcard.NewDecoder(strings.NewReader(vcardData))
	card, err := dec.Decode()
	if err != nil {
		return "", err
	}

	// Add photo back
	params := make(vcard.Params)
	params.Set("ENCODING", "b")
	if photoType == "" {
		photoType = "JPEG"
	}
	params.Set("TYPE", photoType)

	card.Add(vcard.FieldPhoto, &vcard.Field{Value: photoData, Params: params})

	var buf bytes.Buffer
	enc := vcard.NewEncoder(&buf)
	if err := enc.Encode(card); err != nil {
		return "", err
	}

	return buf.String(), nil
}

// hydrateObjects re-injects each object's stored PHOTO into its vCard body and
// recomputes ContentLength, using a single photo query for the whole batch.
// Every DAV read path must call this so served vCards include photos and the
// Content-Length header matches the body (otherwise clients hang or delete the
// photo on the next sync). Mutates the objects in place.
func (r *AddressBookRepository) hydrateObjects(ctx context.Context, objs []*addressbook.AddressObject) error {
	if len(objs) == 0 {
		return nil
	}
	ids := make([]uint, 0, len(objs))
	for _, o := range objs {
		ids = append(ids, o.ID)
	}
	var photos []addressbook.ContactPhoto
	if err := r.db.WithContext(ctx).Where("address_object_id IN ?", ids).Find(&photos).Error; err != nil {
		return err
	}
	byObj := make(map[uint]addressbook.ContactPhoto, len(photos))
	for _, p := range photos {
		byObj[p.AddressObjectID] = p
	}
	for _, o := range objs {
		if p, ok := byObj[o.ID]; ok && p.PhotoData != "" {
			full, err := r.injectPhoto(o.VCardData, p.PhotoData, p.PhotoType)
			if err != nil {
				return fmt.Errorf("failed to inject photo: %w", err)
			}
			o.VCardData = full
		}
		// Always fix ContentLength to match the (possibly photo-injected) body.
		o.ContentLength = len(o.VCardData)
	}
	return nil
}

func (r *AddressBookRepository) CreateObject(ctx context.Context, object *addressbook.AddressObject) error {
	// Extract photo from vCardData
	strippedVCard, photoData, photoType, err := r.extractPhoto(object.VCardData)
	if err != nil {
		return fmt.Errorf("failed to process vcard: %w", err)
	}

	// Use stripped data for main object
	object.VCardData = strippedVCard
	object.ContentLength = len(strippedVCard)

	var change contactDateChange
	err = r.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.WithContext(ctx).Create(object).Error; err != nil {
			return err
		}

		if photoData != "" {
			photo := &addressbook.ContactPhoto{
				AddressObjectID: object.ID,
				PhotoData:       photoData,
				PhotoType:       photoType,
			}
			if err := tx.WithContext(ctx).Create(photo).Error; err != nil {
				return err
			}
		}
		var err error
		if change, err = replaceContactDates(tx.WithContext(ctx), object, ""); err != nil {
			return err
		}
		return r.recordAddressBookChange(tx, object.AddressBookID, object.Path, object.UID, "created")
	})
	if err != nil {
		return err
	}
	r.notifyContact(ctx, change, object.UUID, object.AddressBookID)
	return nil
}

func (r *AddressBookRepository) GetObjectByID(ctx context.Context, id uint) (*addressbook.AddressObject, error) {
	var obj addressbook.AddressObject
	if err := r.db.WithContext(ctx).First(&obj, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	if err := r.hydrateObjects(ctx, []*addressbook.AddressObject{&obj}); err != nil {
		return nil, err
	}
	return &obj, nil
}

func (r *AddressBookRepository) ListObjects(ctx context.Context, addressBookID uint, limit, offset int, sortField, order string) ([]addressbook.AddressObject, int64, error) {
	var objs []addressbook.AddressObject
	var total int64

	db := r.db.WithContext(ctx).Model(&addressbook.AddressObject{}).Where("address_book_id = ?", addressBookID)

	if err := db.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	// Sorting
	// Map allowed sort fields to DB columns
	// "name" -> "given_name", "family_name"
	// "email" -> "email"
	// "updated_at" -> "updated_at"

	dbOrder := "ASC"
	if strings.ToUpper(order) == "DESC" {
		dbOrder = "DESC"
	}

	query := db
	switch sortField {
	case "email":
		query = query.Order(fmt.Sprintf("email %s", dbOrder))
	case "updated_at":
		query = query.Order(fmt.Sprintf("updated_at %s", dbOrder))
	case "name":
		fallthrough
	default:
		// Sort by First Name then Last Name
		query = query.Order(fmt.Sprintf("given_name %s", dbOrder)).Order(fmt.Sprintf("family_name %s", dbOrder))
	}
	// Unique tiebreaker so offset paging over rows tied on the sort key is
	// deterministic (no duplicated or dropped contacts across page boundaries).
	// dbOrder is sanitized to ASC/DESC above, so this Sprintf stays injection-safe.
	query = query.Order(fmt.Sprintf("id %s", dbOrder))

	// Preload AddressBook so the DTO mapper can build the UUID-based photo URL (#52).
	if err := query.Preload("AddressBook").Limit(limit).Offset(offset).Find(&objs).Error; err != nil {
		return nil, 0, err
	}

	// An ETag-only PROPFIND poll (flagged via context) doesn't serialize vCard
	// bodies, so skip re-injecting every contact's PHOTO blob — otherwise a
	// large book pulls hundreds of MB of blob reads per poll just to serve ETags.
	if err := r.photosFor(ctx, objs); err != nil {
		return nil, 0, err
	}

	return objs, total, nil
}

// photosFor completes a listing's contacts the way ctx asks: hydrated with
// their PHOTO (the default), only HasPhoto set (PhotoPresenceOnly, one query
// on the photo table, no vCard decoded, #268), or neither
// (SkipPhotoHydration).
func (r *AddressBookRepository) photosFor(ctx context.Context, objs []addressbook.AddressObject) error {
	if addressbook.PhotoPresenceOnly(ctx) {
		return r.markPhotos(ctx, objs)
	}
	if addressbook.SkipPhotoHydration(ctx) {
		return nil
	}
	return r.hydrateObjectSlice(ctx, objs)
}

// markPhotos sets HasPhoto on each contact that has a non-empty photo row,
// reading only the ids of those rows (one query per 500 contacts).
func (r *AddressBookRepository) markPhotos(ctx context.Context, objs []addressbook.AddressObject) error {
	index := make(map[uint]int, len(objs))
	ids := make([]uint, 0, len(objs))
	for i := range objs {
		index[objs[i].ID] = i
		ids = append(ids, objs[i].ID)
	}
	for start := 0; start < len(ids); start += etagLookupChunk {
		end := min(start+etagLookupChunk, len(ids))
		var with []uint
		if err := r.db.WithContext(ctx).Model(&addressbook.ContactPhoto{}).
			Where("address_object_id IN ? AND photo_data <> ''", ids[start:end]).
			Pluck("address_object_id", &with).Error; err != nil {
			return err
		}
		for _, id := range with {
			objs[index[id]].HasPhoto = true
		}
	}
	return nil
}

// hydrateObjectSlice is the value-slice convenience wrapper around
// hydrateObjects (mutates the slice elements in place).
func (r *AddressBookRepository) hydrateObjectSlice(ctx context.Context, objs []addressbook.AddressObject) error {
	if len(objs) == 0 {
		return nil
	}
	ptrs := make([]*addressbook.AddressObject, len(objs))
	for i := range objs {
		ptrs[i] = &objs[i]
	}
	return r.hydrateObjects(ctx, ptrs)
}

func (r *AddressBookRepository) GetObjectByUUID(ctx context.Context, uuid string) (*addressbook.AddressObject, error) {
	var obj addressbook.AddressObject
	// NOTE: deliberately no Preload("AddressBook") here — this getter feeds the
	// contact move path, which saves the returned object back, and a populated
	// association would make GORM cascade-write it (duplicating rows). Callers
	// that expose the DTO photo URL populate the association themselves: List/
	// Search preload it, and MoveUseCase sets it from the book it already loaded.
	if err := r.db.WithContext(ctx).Where("uuid = ?", uuid).First(&obj).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	if err := r.hydrateObjects(ctx, []*addressbook.AddressObject{&obj}); err != nil {
		return nil, err
	}
	return &obj, nil
}

func (r *AddressBookRepository) UpdateObject(ctx context.Context, object *addressbook.AddressObject) error {
	// Extract photo from vCardData
	strippedVCard, photoData, photoType, err := r.extractPhoto(object.VCardData)
	if err != nil {
		return fmt.Errorf("failed to process vcard: %w", err)
	}

	// Use stripped data for main object
	object.VCardData = strippedVCard
	object.ContentLength = len(strippedVCard)

	// The name before the write, read OUTSIDE the transaction: a read as the
	// first statement of a SQLite (WAL) transaction makes its first write fail
	// at once with "database is locked" when another connection wrote in
	// between, instead of waiting for the busy timeout. It only decides whether
	// the birthday calendar is told (#254).
	oldName, err := storedName(r.db.WithContext(ctx), object.ID)
	if err != nil {
		return err
	}
	var change contactDateChange
	err = r.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.WithContext(ctx).Save(object).Error; err != nil {
			return err
		}

		// Upsert (or clear) the PHOTO side-table row to match the vCard.
		if err := r.upsertPhoto(ctx, tx, object.ID, photoData, photoType); err != nil {
			return err
		}
		var err error
		if change, err = replaceContactDates(tx.WithContext(ctx), object, oldName); err != nil {
			return err
		}
		return r.recordAddressBookChange(tx, object.AddressBookID, object.Path, object.UID, "modified")
	})
	if err != nil {
		return err
	}
	r.notifyContact(ctx, change, object.UUID, object.AddressBookID)
	return nil
}

// storedName is the formatted name the contact had before a write.
func storedName(tx *gorm.DB, objectID uint) (string, error) {
	var names []string
	if err := tx.Model(&addressbook.AddressObject{}).Where("id = ?", objectID).Pluck("formatted_name", &names).Error; err != nil {
		return "", err
	}
	if len(names) == 0 {
		return "", nil
	}
	return names[0], nil
}

// MoveObject reassigns an object to a new address book and records both the
// target "modified" change and the source "deleted" change in a single
// transaction. object.AddressBookID must already point at the target book.
//
// The caller (MoveUseCase) loads the object via GetObjectByUUID, which
// *hydrates* the stored PHOTO back into VCardData. If we saved that body
// verbatim the PHOTO would live inline in address_objects AND in the
// contact_photos side table, so every later read would inject a second copy
// (and each further move would add another). We therefore re-strip the photo
// the same way CreateObject/UpdateObject do before persisting. Doing the
// strip, the reassign, and both sync-log writes atomically also prevents the
// permanent sync ghost that occurs if the source "deleted" change is lost
// after the reassign has already committed.
func (r *AddressBookRepository) MoveObject(ctx context.Context, object *addressbook.AddressObject, sourceAddressBookID uint) error {
	strippedVCard, photoData, photoType, err := r.extractPhoto(object.VCardData)
	if err != nil {
		return fmt.Errorf("failed to process vcard: %w", err)
	}
	object.VCardData = strippedVCard
	object.ContentLength = len(strippedVCard)

	// Read outside the transaction, see UpdateObject.
	oldName, err := storedName(r.db.WithContext(ctx), object.ID)
	if err != nil {
		return err
	}
	var change contactDateChange
	err = r.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.WithContext(ctx).Save(object).Error; err != nil {
			return err
		}
		if err := r.upsertPhoto(ctx, tx, object.ID, photoData, photoType); err != nil {
			return err
		}
		// The dates move with the contact (their book id changes).
		var err error
		if change, err = replaceContactDates(tx.WithContext(ctx), object, oldName); err != nil {
			return err
		}
		// Target book sees the object arrive.
		if err := r.recordAddressBookChange(tx, object.AddressBookID, object.Path, object.UID, "modified"); err != nil {
			return err
		}
		// Source book sees the object leave.
		return r.recordAddressBookChange(tx, sourceAddressBookID, object.Path, object.UID, "deleted")
	})
	if err != nil {
		return err
	}
	r.notifyContact(ctx, change, object.UUID, sourceAddressBookID, object.AddressBookID)
	return nil
}

// upsertPhoto persists the extracted PHOTO for an address object: it inserts or
// updates the contact_photos row when photoData is non-empty, and deletes any
// existing row when the vCard carries no photo. Callers pass the values
// returned by extractPhoto after saving the stripped object.
func (r *AddressBookRepository) upsertPhoto(ctx context.Context, tx *gorm.DB, objectID uint, photoData, photoType string) error {
	if photoData == "" {
		// vCard has no photo; ensure no stale photo record survives.
		return tx.WithContext(ctx).Where("address_object_id = ?", objectID).Delete(&addressbook.ContactPhoto{}).Error
	}
	var photo addressbook.ContactPhoto
	err := tx.WithContext(ctx).Where("address_object_id = ?", objectID).First(&photo).Error
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		photo = addressbook.ContactPhoto{
			AddressObjectID: objectID,
			PhotoData:       photoData,
			PhotoType:       photoType,
		}
		return tx.WithContext(ctx).Create(&photo).Error
	}
	if photo.PhotoData == photoData && photo.PhotoType == photoType {
		// Unchanged (a contact edit that did not touch the photo): do not
		// rewrite the blob (#268).
		return nil
	}
	photo.PhotoData = photoData
	photo.PhotoType = photoType
	return tx.WithContext(ctx).Save(&photo).Error
}

func (r *AddressBookRepository) DeleteObjectByUUID(ctx context.Context, uuid string) error {
	var change contactDateChange
	var bookID uint
	err := r.db.Transaction(func(tx *gorm.DB) error {
		// Look up the object first so we still have its AddressBookID /
		// Path / UID after the soft-delete — we need them for the change
		// log entry below.
		var obj addressbook.AddressObject
		if err := tx.WithContext(ctx).Where("uuid = ?", uuid).First(&obj).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil // nothing to delete, nothing to log
			}
			return err
		}
		if err := tx.WithContext(ctx).Delete(&obj).Error; err != nil {
			return err
		}
		// Drop the PHOTO side-table row too. The address object is soft-deleted
		// (AddressObject has a DeletedAt), so without this the contact_photos row
		// — keyed on the object's primary key — is orphaned forever, retaining
		// the deleted contact's (often large, base64) photo blob. Every other
		// write path (Create/Update/Move) keeps this side table in lockstep with
		// the object inside its transaction; delete must do the same.
		if err := r.upsertPhoto(ctx, tx, obj.ID, "", ""); err != nil {
			return err
		}
		// The parsed dates (#254) go with the contact.
		hadBirthday, err := deleteContactDates(tx.WithContext(ctx), obj.ID)
		if err != nil {
			return err
		}
		change, bookID = contactDateChange{birthday: hadBirthday}, obj.AddressBookID
		return r.recordAddressBookChange(tx, obj.AddressBookID, obj.Path, obj.UID, "deleted")
	})
	if err != nil {
		return err
	}
	r.notifyContact(ctx, change, uuid, bookID)
	return nil
}

// recordAddressBookChange advances the address book's sync token and writes
// a matching entry to the sync change log, so subsequent sync-collection
// REPORTs can compute the delta. Without this, the DAV sync-token returned
// by the initial sync won't correspond to any SyncChangeLog row, and every
// incremental sync is rejected with "valid-sync-token" 403 — forcing real
// clients to re-download the entire collection on every refresh.
func (r *AddressBookRepository) recordAddressBookChange(tx *gorm.DB, addressBookID uint, path, uid, changeType string) error {
	newToken := addressbook.GenerateSyncToken()
	if err := tx.Model(&addressbook.AddressBook{}).
		Where("id = ?", addressBookID).
		Updates(map[string]interface{}{
			"sync_token": newToken,
			"c_tag":      newToken,
		}).Error; err != nil {
		return err
	}
	return tx.Create(&addressbook.SyncChangeLog{
		AddressBookID: addressBookID,
		ResourcePath:  path,
		ResourceUID:   uid,
		ChangeType:    changeType,
		SyncToken:     newToken,
	}).Error
}

// SearchObjectsInBooks searches the denormalized contact columns over an
// explicit set of address books — the caller has already resolved which ones it
// may read, so books merely shared with it are included (#156, #162). It is the
// only contact search: the owner-scoped variant it replaced silently excluded
// shared books. The result is deterministically ordered (name, then id) so
// paging is stable.
func (r *AddressBookRepository) SearchObjectsInBooks(ctx context.Context, addressBookIDs []uint, query string, limit, offset int) ([]addressbook.AddressObject, error) {
	if len(addressBookIDs) == 0 || strings.TrimSpace(query) == "" || limit <= 0 {
		return nil, nil
	}
	if offset < 0 {
		offset = 0
	}

	var objs []addressbook.AddressObject
	where, args := foldedLike(query,
		"address_objects.formatted_name", "address_objects.email", "address_objects.phone",
		"address_objects.organization", "address_objects.given_name", "address_objects.family_name")

	err := r.db.WithContext(ctx).
		// GORM auto-applies the soft-delete scope to the primary model
		// (address_objects) but NOT to a raw-joined table, so without this
		// `deleted_at IS NULL` the contacts of a soft-deleted address book would
		// still surface here (M7). Soft delete does not cascade to the objects.
		Joins("JOIN address_books ON address_books.id = address_objects.address_book_id AND address_books.deleted_at IS NULL").
		Where("address_objects.address_book_id IN ?", addressBookIDs).
		Where(where, args...).
		// Preload AddressBook so the DTO mapper can build the UUID-based photo URL (#52).
		Preload("AddressBook").
		Order("address_objects.formatted_name ASC, address_objects.id ASC").
		Limit(limit).
		Offset(offset).
		Find(&objs).Error
	if err != nil {
		return nil, err
	}
	if err := r.photosFor(ctx, objs); err != nil {
		return nil, err
	}
	return objs, nil
}

// GetChangesSinceToken returns all changes since the given sync token.
// If token is empty, returns all current objects as "created".
func (r *AddressBookRepository) GetChangesSinceToken(ctx context.Context, addressBookID uint, token string) ([]*addressbook.SyncChangeLog, error) {
	var changes []*addressbook.SyncChangeLog

	if token == "" {
		// Initial sync: return all objects as "created"
		// Only the two columns the member list needs, never the bodies (#268).
		var objs []struct {
			Path string
			UID  string
		}
		if err := r.db.WithContext(ctx).Model(&addressbook.AddressObject{}).Select("path", "uid").
			Where("address_book_id = ?", addressBookID).Order("id").Find(&objs).Error; err != nil {
			return nil, err
		}

		// Get current sync token from address book
		var ab addressbook.AddressBook
		if err := r.db.WithContext(ctx).First(&ab, addressBookID).Error; err != nil {
			return nil, err
		}

		for _, obj := range objs {
			changes = append(changes, &addressbook.SyncChangeLog{
				AddressBookID: addressBookID,
				ResourcePath:  obj.Path,
				ResourceUID:   obj.UID,
				ChangeType:    "created",
				SyncToken:     ab.SyncToken,
			})
		}
		return changes, nil
	}

	// Incremental sync: validate token exists
	since, err := changeLogRow(ctx, r.db, &addressbook.SyncChangeLog{}, "address_book_id", addressBookID, token)
	if err != nil {
		return nil, err // ErrRecordNotFound: invalid token
	}

	// Get all changes after the token's row, ordered by ID (not created_at):
	// two rows written in the same timestamp tick would otherwise be skipped.
	// "collection" anchor rows are excluded — they exist only to validate
	// freshly minted tokens.
	if err := r.db.WithContext(ctx).
		Where("address_book_id = ? AND id > ? AND change_type <> ?", addressBookID, since, "collection").
		Order("id ASC").
		Find(&changes).Error; err != nil {
		return nil, err
	}
	// A prune may have run in between, see changeLogRow.
	if _, err := changeLogRow(ctx, r.db, &addressbook.SyncChangeLog{}, "address_book_id", addressBookID, token); err != nil {
		return nil, err
	}

	return changes, nil
}

// GetObjectETags returns path -> ETag of the book's live contacts at paths
// (nil = all) in one query per 500 paths, without vCard bodies or photos.
func (r *AddressBookRepository) GetObjectETags(ctx context.Context, addressBookID uint, paths []string) (map[string]string, error) {
	return objectETags(ctx, r.db, &addressbook.AddressObject{}, "address_book_id", addressBookID, paths)
}

// CountContactsByUserID counts all contacts across all address books for a user.
func (r *AddressBookRepository) CountContactsByUserID(ctx context.Context, userID uint) (int64, error) {
	var count int64
	err := r.db.WithContext(ctx).
		Model(&addressbook.AddressObject{}).
		// GORM auto-applies the soft-delete scope to the primary model
		// (address_objects) but NOT to a raw-joined table, so without this
		// `deleted_at IS NULL` the contacts of a soft-deleted address book would
		// still surface here (M7). Soft delete does not cascade to the objects.
		Joins("JOIN address_books ON address_books.id = address_objects.address_book_id AND address_books.deleted_at IS NULL").
		Where("address_books.user_id = ?", userID).
		Count(&count).Error
	return count, err
}

// RecordChange advances the address book sync token and writes a matching
// change-log row atomically (for mutations outside the object CRUD methods):
// collection rename (change type "collection") and the source side of a
// cross-book contact move (change type "deleted").
func (r *AddressBookRepository) RecordChange(ctx context.Context, addressBookID uint, path, uid, changeType string) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return r.recordAddressBookChange(tx, addressBookID, path, uid, changeType)
	})
}
