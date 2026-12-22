package repository

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/jherrma/caldav-server/internal/domain/calendar"
	"gorm.io/gorm"
)

// importInsertBatch is the number of rows of one multi-row INSERT: the widest
// row (address_objects, 18 columns) stays far below SQLite's 32,766 bound
// variables.
const importInsertBatch = 100

// ApplyImport stores a batch of imported calendar objects in one transaction
// (#268, finding 7); see the interface. The change-log bookkeeping is
// ReplaceFeedObjects': one token per change-log row (two rows sharing a token
// would make a resuming client replay the batch), the calendar row written
// once, to the last token. The calendar row is written BEFORE the change-log
// rows, as in recordChange: its row lock is what makes PostgreSQL commit the
// log ids of one collection in order. Otherwise a concurrent write could
// commit a higher log id first, and a client that synced in between would
// never be told about the import.
func (r *CalendarRepository) ApplyImport(ctx context.Context, calendarID uint, writes []calendar.ImportWrite) error {
	if len(writes) == 0 {
		return nil
	}
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var logRows []calendar.SyncChangeLog
		record := func(path, uid, changeType string) {
			logRows = append(logRows, calendar.SyncChangeLog{CalendarID: calendarID, ResourcePath: path, ResourceUID: uid, ChangeType: changeType, SyncToken: calendar.GenerateSyncToken()})
		}
		creates := make([]*calendar.CalendarObject, 0, len(writes))
		for _, w := range writes {
			if w.Replace != nil {
				if err := tx.Delete(&calendar.CalendarObject{}, w.Replace.ID).Error; err != nil {
					return err
				}
				record(w.Replace.Path, w.Replace.UID, "deleted")
			}
			w.Create.CalendarID = calendarID
			creates = append(creates, w.Create)
			record(w.Create.Path, w.Create.UID, "created")
		}
		// Multi-row INSERTs: the objects in write order, then the log rows in
		// the order the changes happen (each replace's "deleted" before its
		// "created").
		if err := tx.CreateInBatches(creates, importInsertBatch).Error; err != nil {
			return err
		}
		lastToken := logRows[len(logRows)-1].SyncToken
		if err := tx.Model(&calendar.Calendar{}).Where("id = ?", calendarID).Updates(map[string]interface{}{
			"sync_token": lastToken,
			"ctag":       lastToken,
		}).Error; err != nil {
			return err
		}
		return tx.CreateInBatches(logRows, importInsertBatch).Error
	})
	if err != nil {
		// Rolled back: no object got the id the INSERT gave it, so a caller
		// retrying them one by one inserts fresh rows.
		for _, w := range writes {
			w.Create.ID = 0
		}
	}
	return err
}

// ListObjectKeys returns the identity columns of the book's live contacts in
// id order; see the interface.
func (r *AddressBookRepository) ListObjectKeys(ctx context.Context, addressBookID uint) ([]addressbook.AddressObject, error) {
	var objs []addressbook.AddressObject
	err := r.db.WithContext(ctx).
		Select("id", "uuid", "uid", "path", "address_book_id").
		Where("address_book_id = ?", addressBookID).
		Order("id").
		Find(&objs).Error
	return objs, err
}

// ApplyImport stores a batch of imported contacts in one transaction (#268,
// finding 7); see the interface. The PHOTOs are split off before the
// transaction opens, so no vCard is decoded while it holds the write lock. The
// book row is written before the change-log rows, for the reason given above.
//
// The contact_dates rows are derived as in every other write path (#254), but
// the birthday listener is not told: the rebuild covers whole calendars, so one
// per batch would cost more with every batch. The caller does it once, with
// RebuildBirthdays (#283).
func (r *AddressBookRepository) ApplyImport(ctx context.Context, addressBookID uint, writes []addressbook.ImportWrite) (bool, error) {
	if len(writes) == 0 {
		return false, nil
	}
	type photo struct{ data, typ string }
	photos := make([]photo, len(writes))
	type original struct {
		data   string
		length int
	}
	originals := make([]original, len(writes))
	// On any failure the objects are handed back as they came (full vCard, no
	// id), so a caller retrying them one by one through CreateObject loses no
	// PHOTO and inserts fresh rows.
	restore := func() {
		for i, w := range writes {
			w.Create.ID = 0
			w.Create.VCardData, w.Create.ContentLength = originals[i].data, originals[i].length
		}
	}
	for i, w := range writes {
		originals[i] = original{w.Create.VCardData, w.Create.ContentLength}
	}
	for i, w := range writes {
		stripped, data, typ, err := r.extractPhoto(w.Create.VCardData)
		if err != nil {
			restore()
			return false, fmt.Errorf("failed to process vcard: %w", err)
		}
		w.Create.VCardData = stripped
		w.Create.ContentLength = len(stripped)
		photos[i] = photo{data, typ}
	}
	birthdays := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var logRows []addressbook.SyncChangeLog
		record := func(path, uid, changeType string) {
			logRows = append(logRows, addressbook.SyncChangeLog{AddressBookID: addressBookID, ResourcePath: path, ResourceUID: uid, ChangeType: changeType, SyncToken: addressbook.GenerateSyncToken()})
		}
		creates := make([]*addressbook.AddressObject, 0, len(writes))
		for _, w := range writes {
			if w.Replace != nil {
				if err := tx.Delete(&addressbook.AddressObject{}, w.Replace.ID).Error; err != nil {
					return err
				}
				if err := tx.Where("address_object_id = ?", w.Replace.ID).Delete(&addressbook.ContactPhoto{}).Error; err != nil {
					return err
				}
				hadBirthday, err := deleteContactDates(tx, w.Replace.ID)
				if err != nil {
					return err
				}
				birthdays = birthdays || hadBirthday
				record(w.Replace.Path, w.Replace.UID, "deleted")
			}
			w.Create.AddressBookID = addressBookID
			creates = append(creates, w.Create)
			record(w.Create.Path, w.Create.UID, "created")
		}
		if err := tx.Omit("AddressBook").CreateInBatches(creates, importInsertBatch).Error; err != nil {
			return err
		}
		var photoRows []addressbook.ContactPhoto
		for i, w := range writes {
			if photos[i].data != "" {
				photoRows = append(photoRows, addressbook.ContactPhoto{AddressObjectID: w.Create.ID, PhotoData: photos[i].data, PhotoType: photos[i].typ})
			}
		}
		if len(photoRows) > 0 {
			if err := tx.CreateInBatches(photoRows, importInsertBatch).Error; err != nil {
				return err
			}
		}
		for _, w := range writes {
			change, err := replaceContactDates(tx, w.Create, "")
			if err != nil {
				return err
			}
			birthdays = birthdays || change.birthday
		}
		lastToken := logRows[len(logRows)-1].SyncToken
		if err := tx.Model(&addressbook.AddressBook{}).Where("id = ?", addressBookID).Updates(map[string]interface{}{
			"sync_token": lastToken,
			"c_tag":      lastToken,
		}).Error; err != nil {
			return err
		}
		return tx.CreateInBatches(logRows, importInsertBatch).Error
	})
	if err != nil {
		restore()
		return false, err
	}
	return birthdays, nil
}

// RebuildBirthdays tells the birthday listener that many contacts of a book
// changed: the whole calendars of its owner and readers are rebuilt. A failure
// is only logged, because the contacts are already stored.
func (r *AddressBookRepository) RebuildBirthdays(ctx context.Context, addressBookID uint) {
	if r.birthdays == nil {
		return
	}
	users, err := affectedUsers(r.db.WithContext(ctx), []uint{addressBookID})
	if err != nil {
		slog.Error("birthday calendar: could not resolve the users of an address book",
			slog.Uint64("address_book_id", uint64(addressBookID)), slog.Any("error", err))
		return
	}
	if len(users) > 0 {
		r.birthdays.UsersChanged(ctx, users...)
	}
}
