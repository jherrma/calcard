package repository

import (
	"context"

	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/jherrma/caldav-server/internal/domain/sharing"
	"github.com/jherrma/caldav-server/internal/domain/user"
	"gorm.io/gorm"
)

// ContactDateRepository reads the contact_dates rows (#254). The rows
// themselves are written by AddressBookRepository, inside the transaction of
// every contact write, and by Rebuild (the backfill).
type ContactDateRepository struct {
	db *gorm.DB
}

// NewContactDateRepository builds the repository.
func NewContactDateRepository(db *gorm.DB) *ContactDateRepository {
	return &ContactDateRepository{db: db}
}

var _ addressbook.ContactDateRepository = (*ContactDateRepository)(nil)

// datedContacts is the join every read shares: a date row with its live
// contact and live address book.
func (r *ContactDateRepository) datedContacts(ctx context.Context) *gorm.DB {
	return r.db.WithContext(ctx).
		Table("contact_dates").
		Select("contact_dates.*, address_objects.uuid AS contact_uuid, address_objects.uid AS contact_uid, " +
			"address_objects.formatted_name AS formatted_name, address_books.uuid AS address_book_uuid, " +
			"address_books.name AS address_book_name").
		Joins("JOIN address_objects ON address_objects.id = contact_dates.address_object_id AND address_objects.deleted_at IS NULL").
		Joins("JOIN address_books ON address_books.id = contact_dates.address_book_id AND address_books.deleted_at IS NULL")
}

// ListBirthdaysForUser implements addressbook.ContactDateRepository. The books
// are resolved first: with the owner-or-shared condition inside the join,
// SQLite walked every live contact of the instance for each user (#283).
func (r *ContactDateRepository) ListBirthdaysForUser(ctx context.Context, userID uint, contactUUID string) ([]addressbook.DatedContact, error) {
	out := []addressbook.DatedContact{}
	shown := r.db.WithContext(ctx).
		Model(&sharing.AddressBookShare{}).
		Select("address_book_id").
		Where("shared_with_id = ? AND hide_birthdays = ?", userID, false)
	var bookIDs []uint
	if err := r.db.WithContext(ctx).Model(&addressbook.AddressBook{}).
		Where("user_id = ? OR id IN (?)", userID, shown).
		Pluck("id", &bookIDs).Error; err != nil {
		return nil, err
	}
	if len(bookIDs) == 0 {
		return out, nil
	}
	q := r.datedContacts(ctx).
		Where("contact_dates.kind = ?", addressbook.KindBirthday).
		Where("contact_dates.address_book_id IN ?", bookIDs)
	if contactUUID != "" {
		q = q.Where("address_objects.uuid = ?", contactUUID)
	}
	err := q.Order("address_objects.uuid, contact_dates.id").Scan(&out).Error
	return out, err
}

// ListDates implements addressbook.ContactDateRepository.
func (r *ContactDateRepository) ListDates(ctx context.Context, addressBookIDs []uint, months []int) ([]addressbook.DatedContact, error) {
	out := []addressbook.DatedContact{}
	if len(addressBookIDs) == 0 {
		return out, nil
	}
	q := r.datedContacts(ctx).Where("contact_dates.address_book_id IN ?", addressBookIDs)
	if months != nil {
		if len(months) == 0 {
			return out, nil
		}
		q = q.Where("contact_dates.month IN ?", months)
	}
	err := q.Order("contact_dates.month, contact_dates.day, address_objects.uuid, contact_dates.id").Scan(&out).Error
	return out, err
}

// affectedUsers returns the owners of bookIDs and every user they are shared
// with (live shares), without duplicates.
func affectedUsers(db *gorm.DB, bookIDs []uint) ([]uint, error) {
	if len(bookIDs) == 0 {
		return nil, nil
	}
	var owners, readers []uint
	if err := db.Model(&addressbook.AddressBook{}).Unscoped().Where("id IN ?", bookIDs).Pluck("user_id", &owners).Error; err != nil {
		return nil, err
	}
	if err := db.Model(&sharing.AddressBookShare{}).Where("address_book_id IN ?", bookIDs).Pluck("shared_with_id", &readers).Error; err != nil {
		return nil, err
	}
	seen := map[uint]bool{}
	var out []uint
	for _, id := range append(owners, readers...) {
		if id != 0 && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out, nil
}

// AffectedUsers implements addressbook.ContactDateRepository.
func (r *ContactDateRepository) AffectedUsers(ctx context.Context, addressBookIDs []uint) ([]uint, error) {
	return affectedUsers(r.db.WithContext(ctx), addressBookIDs)
}

// ListActiveUserIDs implements addressbook.ContactDateRepository.
func (r *ContactDateRepository) ListActiveUserIDs(ctx context.Context) ([]uint, error) {
	var ids []uint
	err := r.db.WithContext(ctx).Model(&user.User{}).Order("id").Pluck("id", &ids).Error
	return ids, err
}

// SetBirthdaysHidden implements addressbook.ContactDateRepository.
func (r *ContactDateRepository) SetBirthdaysHidden(ctx context.Context, addressBookID, userID uint, hidden bool) error {
	var share sharing.AddressBookShare
	err := r.db.WithContext(ctx).
		Where("address_book_id = ? AND shared_with_id = ?", addressBookID, userID).
		First(&share).Error
	if err == gorm.ErrRecordNotFound {
		return addressbook.ErrShareNotFound
	}
	if err != nil {
		return err
	}
	return r.db.WithContext(ctx).Model(&sharing.AddressBookShare{}).
		Where("id = ?", share.ID).
		Update("hide_birthdays", hidden).Error
}

// Rebuild implements addressbook.ContactDateRepository: the rows of one
// contact are re-derived from its stored vCard, in one transaction.
func (r *ContactDateRepository) Rebuild(ctx context.Context, obj *addressbook.AddressObject) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		_, err := replaceContactDates(tx, obj, obj.FormattedName)
		return err
	})
}

// RebuildContactDates re-derives the contact_dates rows of obj inside tx. The
// backfill data migration (#254) calls it for every live contact.
func RebuildContactDates(tx *gorm.DB, obj *addressbook.AddressObject) error {
	_, err := replaceContactDates(tx, obj, obj.FormattedName)
	return err
}
