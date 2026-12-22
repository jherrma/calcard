package repository_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/jherrma/caldav-server/internal/adapter/repository"
	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/jherrma/caldav-server/internal/domain/calendar"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// TestCalendarApplyImport (#268, finding 7): a batch replaces and creates in
// one transaction, logs a row with its own token per change, in order, and
// leaves the calendar on the last token.
func TestCalendarApplyImport(t *testing.T) {
	db := perfDB(t)
	ctx := context.Background()
	repo := repository.NewCalendarRepository(db)
	cal, tokens := calendarLog(t, db, repo, "imp", 1)
	var old calendar.CalendarObject
	require.NoError(t, db.Where("calendar_id = ?", cal.ID).First(&old).Error)

	mk := func(i int) *calendar.CalendarObject {
		o := &calendar.CalendarObject{UUID: fmt.Sprintf("imp-new-%d", i), Path: fmt.Sprintf("new-%d.ics", i), UID: fmt.Sprintf("new-%d", i), ETag: "e", ICalData: perfEvent(i)}
		require.NoError(t, o.PopulateDenormFieldsFromICal())
		return o
	}
	writes := []calendar.ImportWrite{{Replace: &old, Create: mk(0)}, {Create: mk(1)}}
	require.NoError(t, repo.ApplyImport(ctx, cal.ID, writes))

	var live []calendar.CalendarObject
	require.NoError(t, db.Where("calendar_id = ?", cal.ID).Order("id").Find(&live).Error)
	require.Len(t, live, 2)
	assert.Equal(t, "new-0.ics", live[0].Path)

	var log []calendar.SyncChangeLog
	require.NoError(t, db.Where("calendar_id = ? AND id > (SELECT id FROM sync_change_logs WHERE sync_token = ?)", cal.ID, tokens[1]).Order("id").Find(&log).Error)
	require.Len(t, log, 3)
	assert.Equal(t, []string{"deleted", "created", "created"}, []string{log[0].ChangeType, log[1].ChangeType, log[2].ChangeType})
	assert.Equal(t, old.Path, log[0].ResourcePath)
	seen := map[string]bool{}
	for _, l := range log {
		assert.False(t, seen[l.SyncToken], "one token per row")
		seen[l.SyncToken] = true
	}
	var after calendar.Calendar
	require.NoError(t, db.First(&after, cal.ID).Error)
	assert.Equal(t, log[2].SyncToken, after.SyncToken)
	assert.Equal(t, log[2].SyncToken, after.CTag)
	changes, err := repo.GetChangesSinceToken(ctx, cal.ID, tokens[1])
	require.NoError(t, err)
	assert.Len(t, changes, 3)

	// A batch that fails stores nothing and hands its objects back unsaved.
	dup := mk(2)
	dup.UUID = live[1].UUID // unique index violation
	fresh := mk(3)
	err = repo.ApplyImport(ctx, cal.ID, []calendar.ImportWrite{{Create: fresh}, {Create: dup}})
	require.Error(t, err)
	assert.Zero(t, fresh.ID)
	var count int64
	require.NoError(t, db.Model(&calendar.CalendarObject{}).Where("calendar_id = ?", cal.ID).Count(&count).Error)
	assert.Equal(t, int64(2), count)
}

// TestAddressBookApplyImport: contacts land with their PHOTO in the photo
// table, a replaced contact goes with its photo row, and a failed batch hands
// every card back whole.
func TestAddressBookApplyImport(t *testing.T) {
	db := perfDB(t)
	ctx := context.Background()
	repo := repository.NewAddressBookRepository(db)
	ab := &addressbook.AddressBook{UUID: "imp-ab", UserID: 1, Path: "imp-ab", Name: "ab"}
	require.NoError(t, repo.Create(ctx, ab))
	withPhoto := func(uid string) string {
		return "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:" + uid + "\r\nFN:" + uid + "\r\nPHOTO;ENCODING=b;TYPE=JPEG:aGVsbG8=\r\nEND:VCARD\r\n"
	}
	old := &addressbook.AddressObject{UUID: "old", AddressBookID: ab.ID, Path: "old.vcf", UID: "old", ETag: "e", VCardData: withPhoto("old"), VCardVersion: "3.0"}
	require.NoError(t, repo.CreateObject(ctx, old))

	a := &addressbook.AddressObject{UUID: "a", Path: "a.vcf", UID: "a", ETag: "e", VCardData: withPhoto("a"), VCardVersion: "3.0"}
	_, err := repo.ApplyImport(ctx, ab.ID, []addressbook.ImportWrite{{Replace: old, Create: a}})
	require.NoError(t, err)

	got, err := repo.GetObjectByPath(ctx, ab.ID, "a.vcf")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Contains(t, got.VCardData, "PHOTO")
	var photos []addressbook.ContactPhoto
	require.NoError(t, db.Find(&photos).Error)
	require.Len(t, photos, 1, "the replaced contact's photo row is gone")
	assert.Equal(t, a.ID, photos[0].AddressObjectID)
	gone, err := repo.GetObjectByPath(ctx, ab.ID, "old.vcf")
	require.NoError(t, err)
	assert.Nil(t, gone)

	keys, err := repo.ListObjectKeys(ctx, ab.ID)
	require.NoError(t, err)
	require.Len(t, keys, 1)
	assert.Equal(t, "a", keys[0].UID)
	assert.Empty(t, keys[0].VCardData, "keys carry no body")

	b := &addressbook.AddressObject{UUID: "b", Path: "b.vcf", UID: "b", ETag: "e", VCardData: withPhoto("b"), VCardVersion: "3.0"}
	clash := &addressbook.AddressObject{UUID: "a", Path: "c.vcf", UID: "c", ETag: "e", VCardData: withPhoto("c"), VCardVersion: "3.0"}
	_, err = repo.ApplyImport(ctx, ab.ID, []addressbook.ImportWrite{{Create: b}, {Create: clash}})
	require.Error(t, err)
	assert.Zero(t, b.ID)
	assert.Contains(t, b.VCardData, "PHOTO", "a failed batch hands the card back with its photo")
}

// TestApplyImportInsertsInBulk (#268, finding 7): a batch is stored with
// multi-row INSERTs, so 60 objects take as many INSERT statements as 3.
func TestApplyImportInsertsInBulk(t *testing.T) {
	db := perfDB(t)
	ctx := context.Background()
	cals := repository.NewCalendarRepository(db)
	books := repository.NewAddressBookRepository(db)
	cal, _ := calendarLog(t, db, cals, "bulk", 0)
	ab := &addressbook.AddressBook{UUID: "bulk-ab", UserID: 1, Path: "bulk-ab", Name: "ab"}
	require.NoError(t, books.Create(ctx, ab))

	inserts, next := 0, 0
	require.NoError(t, db.Callback().Create().After("gorm:create").Register("perf268:inserts", func(*gorm.DB) { inserts++ }))
	importBoth := func(n int) (calInserts, bookInserts int) {
		var events []calendar.ImportWrite
		var cards []addressbook.ImportWrite
		for i := 0; i < n; i++ {
			next++
			id := fmt.Sprintf("bulk-%d", next)
			o := &calendar.CalendarObject{UUID: id, Path: id + ".ics", UID: id, ETag: "e", ICalData: perfEvent(next)}
			require.NoError(t, o.PopulateDenormFieldsFromICal())
			events = append(events, calendar.ImportWrite{Create: o})
			card := "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:" + id + "\r\nFN:x\r\nPHOTO;ENCODING=b;TYPE=JPEG:aGVsbG8=\r\nEND:VCARD\r\n"
			cards = append(cards, addressbook.ImportWrite{Create: &addressbook.AddressObject{UUID: id, Path: id + ".vcf", UID: id, ETag: "e", VCardData: card, VCardVersion: "3.0"}})
		}
		inserts = 0
		require.NoError(t, cals.ApplyImport(ctx, cal.ID, events))
		calInserts, inserts = inserts, 0
		_, err := books.ApplyImport(ctx, ab.ID, cards)
		require.NoError(t, err)
		return calInserts, inserts
	}
	cal3, book3 := importBoth(3)
	cal60, book60 := importBoth(60)
	assert.Positive(t, cal3)
	assert.Equal(t, cal3, cal60, "calendar objects and change-log rows")
	assert.Positive(t, book3)
	assert.Equal(t, book3, book60, "contacts, photos and change-log rows")
}

// TestListObjectKeysIsInIDOrder: the import takes the first contact of a UID,
// so the keys come in id order, not in the order of the path index.
func TestListObjectKeysIsInIDOrder(t *testing.T) {
	db := perfDB(t)
	ctx := context.Background()
	repo := repository.NewAddressBookRepository(db)
	ab := &addressbook.AddressBook{UUID: "keys-ab", UserID: 1, Path: "keys-ab", Name: "ab"}
	require.NoError(t, repo.Create(ctx, ab))
	for _, name := range []string{"z", "m", "a"} {
		card := "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:dup\r\nFN:" + name + "\r\nEND:VCARD\r\n"
		require.NoError(t, repo.CreateObject(ctx, &addressbook.AddressObject{UUID: name, AddressBookID: ab.ID, Path: name + ".vcf", UID: "dup", ETag: "e", VCardData: card, VCardVersion: "3.0"}))
	}
	// Without an ORDER BY, SQLite would answer in path order (once only the path
	// index is left) and PostgreSQL in physical order (an updated row is last).
	require.NoError(t, db.Migrator().DropIndex(&addressbook.AddressObject{}, "idx_address_objects_address_book_id"))
	require.NoError(t, db.Model(&addressbook.AddressObject{}).Where("uuid = ?", "z").Update("phone", "1").Error)
	keys, err := repo.ListObjectKeys(ctx, ab.ID)
	require.NoError(t, err)
	var got []string
	for _, k := range keys {
		got = append(got, k.UUID)
	}
	assert.Equal(t, []string{"z", "m", "a"}, got)
}
