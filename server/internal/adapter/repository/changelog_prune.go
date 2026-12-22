package repository

import (
	"context"
	"time"

	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/jherrma/caldav-server/internal/domain/calendar"
	"gorm.io/gorm"
)

// pruneChangeLog implements PruneChangeLog for one change-log table (#268,
// finding 6). Per collection it finds the newest row written before `before`
// and deletes every row before it, so whatever survives is a contiguous tail:
// a token whose row survives still finds every later change, whatever order
// the rows' timestamps are in. That newest old row itself stays: its token was
// current until the next change, which is younger than the cutoff, so a
// client that synced just before that change must keep a valid token. A
// token therefore expires one retention after it was superseded, not one
// retention after it was issued. The row of the collection's current sync token
// is never deleted, read in the same statement, so an idle collection keeps a
// valid token however old it is. A row whose collection is gone is left to
// the collection purge (the subquery is NULL and matches nothing).
func pruneChangeLog(ctx context.Context, db *gorm.DB, logModel interface{}, logTable, collectionColumn, collectionTable string, before time.Time) (int64, error) {
	var cutoffs []struct {
		CollectionID uint
		MaxID        uint
	}
	if err := db.WithContext(ctx).Model(logModel).
		Select(collectionColumn+" AS collection_id, MAX(id) AS max_id").
		Where("created_at < ?", before).
		Group(collectionColumn).
		Scan(&cutoffs).Error; err != nil {
		return 0, err
	}
	var deleted int64
	for _, c := range cutoffs {
		res := db.WithContext(ctx).
			Where(collectionColumn+" = ? AND id < ?", c.CollectionID, c.MaxID).
			Where(logTable+".sync_token <> (SELECT sync_token FROM "+collectionTable+" WHERE id = ?)", c.CollectionID).
			Delete(logModel)
		if res.Error != nil {
			return deleted, res.Error
		}
		deleted += res.RowsAffected
	}
	return deleted, nil
}

// PruneChangeLog deletes the calendar change-log rows older than before, but
// never a calendar's current-token row; see the interface.
func (r *CalendarRepository) PruneChangeLog(ctx context.Context, before time.Time) (int64, error) {
	return pruneChangeLog(ctx, r.db, &calendar.SyncChangeLog{}, "sync_change_logs", "calendar_id", "calendars", before)
}

// PruneChangeLog deletes the address-book change-log rows older than before,
// but never a book's current-token row.
func (r *AddressBookRepository) PruneChangeLog(ctx context.Context, before time.Time) (int64, error) {
	return pruneChangeLog(ctx, r.db, &addressbook.SyncChangeLog{}, "addressbook_sync_change_logs", "address_book_id", "address_books", before)
}

// changeLogRow answers the id of the change-log row carrying a collection's
// sync token, or gorm.ErrRecordNotFound (the 403 valid-sync-token). A delta
// calls it before AND after reading the changes: a prune between the two reads
// could have deleted changes the client has not seen. Pruning deletes a prefix
// of the log in one statement, so while the token's row is there, every change
// after it is too. (Only the current token's row can outlive later rows, and
// those are at most "collection" rows, which a delta never reports.)
func changeLogRow(ctx context.Context, db *gorm.DB, logModel interface{}, collectionColumn string, collectionID uint, token string) (uint, error) {
	var row struct{ ID uint }
	err := db.WithContext(ctx).Model(logModel).Select("id").
		Where(collectionColumn+" = ? AND sync_token = ?", collectionID, token).
		Order("id").Take(&row).Error
	return row.ID, err
}
