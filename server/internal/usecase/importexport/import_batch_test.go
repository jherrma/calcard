package importexport

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/jherrma/caldav-server/internal/domain/calendar"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// icalEvents is a file of n events with distinct UIDs e-0 … e-(n-1).
func icalEvents(n int) []byte {
	var b strings.Builder
	b.WriteString("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Test//EN\r\n")
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "BEGIN:VEVENT\r\nUID:e-%d\r\nDTSTAMP:20251231T000000Z\r\nSUMMARY:Event %d\r\nDTSTART:20260101T120000Z\r\nDTEND:20260101T130000Z\r\nEND:VEVENT\r\n", i, i)
	}
	b.WriteString("END:VCALENDAR\r\n")
	return []byte(b.String())
}

// TestImportStoresInBatches (#268, finding 7): 450 events are three ApplyImport
// transactions, not 450 object writes.
func TestImportStoresInBatches(t *testing.T) {
	uc, repo := newImportFixture()
	res, err := uc.Execute(context.Background(), 42, "cal-uuid", icalEvents(450), ImportOptions{})
	require.NoError(t, err)
	assert.Equal(t, 450, res.Imported)
	assert.Equal(t, 3, repo.applyImportCalls)
	assert.Len(t, repo.objects, 450)
}

// TestImportBatchFailureIsRetriedPerObject: when a batch fails, every object
// of it is stored one by one, so only the object that really fails is
// reported, in file order among the other errors.
func TestImportBatchFailureIsRetriedPerObject(t *testing.T) {
	uc, repo := newImportFixture()
	repo.applyImportErr = errors.New("batch failed")
	repo.createErr = func(uid string) error {
		if uid == "e-3" {
			return errors.New("disk full")
		}
		return nil
	}
	data := strings.Replace(string(icalEvents(6)), "BEGIN:VEVENT\r\nUID:e-5\r\n", "BEGIN:VEVENT\r\n", 1) // e-5 has no UID
	res, err := uc.Execute(context.Background(), 42, "cal-uuid", []byte(data), ImportOptions{})
	require.NoError(t, err)
	assert.Equal(t, 6, res.Total)
	assert.Equal(t, 4, res.Imported)
	assert.Equal(t, 2, res.Failed)
	require.Len(t, res.Errors, 2)
	assert.Equal(t, 3, res.Errors[0].Index)
	assert.Equal(t, "e-3", res.Errors[0].UID)
	assert.Equal(t, "failed to create: disk full", res.Errors[0].Error)
	assert.Equal(t, 5, res.Errors[1].Index, "errors stay in file order")
	assert.Len(t, repo.objects, 4)
}

// TestImportReplaceWaitsForPendingObject: replacing an object created earlier
// in the same file stores it first, so the replace deletes a stored object;
// and when that earlier create failed, the later one is a plain create, as
// with one write per object.
func TestImportReplaceWaitsForPendingObject(t *testing.T) {
	uc, repo := newImportFixture()
	res, err := uc.Execute(context.Background(), 42, "cal-uuid", icalWithDuplicateUID("dup@test", 3), ImportOptions{DuplicateHandling: "replace"})
	require.NoError(t, err)
	assert.Equal(t, 3, res.Imported)
	assert.Len(t, repo.deleted, 2)
	require.Len(t, repo.objects, 1)
	assert.Equal(t, repo.created[2], repo.objects[0])

	uc, repo = newImportFixture()
	repo.applyImportErr = errors.New("batch failed")
	failFirst := true
	repo.createErr = func(string) error {
		if failFirst {
			failFirst = false
			return errors.New("first create fails")
		}
		return nil
	}
	res, err = uc.Execute(context.Background(), 42, "cal-uuid", icalWithDuplicateUID("dup@test", 2), ImportOptions{DuplicateHandling: "replace"})
	require.NoError(t, err)
	assert.Equal(t, 1, res.Imported)
	assert.Equal(t, 1, res.Failed)
	assert.Empty(t, repo.deleted, "nothing stored, nothing to replace")
	assert.Len(t, repo.objects, 1)
}

// TestContactImportStoresInBatches: the contact import reads the book's keys
// once and stores 450 cards in three batches; a duplicate in the book is
// skipped without a per-card lookup.
func TestContactImportStoresInBatches(t *testing.T) {
	repo := &importStubRepo{}
	var b strings.Builder
	for i := 0; i < 450; i++ {
		fmt.Fprintf(&b, "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:c-%d\r\nFN:Person %d\r\nEND:VCARD\r\n", i, i)
	}
	uc := NewContactImportUseCase(repo)
	res, err := uc.Execute(context.Background(), 1, 1, []byte(b.String()), ImportOptions{})
	require.NoError(t, err)
	assert.Equal(t, 450, res.Imported)
	assert.Len(t, repo.created, 450)
	assert.Equal(t, "c-0.vcf", repo.created[0].Path)
	assert.Equal(t, 3, repo.applyImportCalls, "450 cards are three batches of at most 200")
	assert.Equal(t, 1, repo.listObjectKeysCalls, "the book's keys are read once")
	assert.Zero(t, repo.lookupCalls, "no per-card UID or path lookup")

	res, err = uc.Execute(context.Background(), 1, 1, []byte(b.String()), ImportOptions{})
	require.NoError(t, err)
	assert.Equal(t, 450, res.Skipped, "the second import finds every UID in the preloaded keys")
	assert.Equal(t, 3, repo.applyImportCalls, "nothing to store, no further batch")
	assert.Equal(t, 2, repo.listObjectKeysCalls)
	assert.Zero(t, repo.lookupCalls)
}

// TestContactImportRebuildsBirthdaysOnce (#283): however many batches store
// birthdays, the birthday calendars are rebuilt once, after the last batch (here
// one without a birthday), and not at all without one.
func TestContactImportRebuildsBirthdaysOnce(t *testing.T) {
	cards := func(n, birthdays int) []byte {
		var b strings.Builder
		for i := 0; i < n; i++ {
			fmt.Fprintf(&b, "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:c-%d\r\nFN:Person %d\r\n", i, i)
			if i < birthdays {
				b.WriteString("BDAY:1990-01-02\r\n")
			}
			b.WriteString("END:VCARD\r\n")
		}
		return []byte(b.String())
	}
	for birthdays, want := range map[int]int{0: 0, 400: 1} {
		repo := &importStubRepo{}
		_, err := NewContactImportUseCase(repo).Execute(context.Background(), 1, 1, cards(450, birthdays), ImportOptions{})
		require.NoError(t, err)
		assert.Equal(t, 3, repo.applyImportCalls)
		assert.Equalf(t, want, repo.rebuildCalls, "%d birthdays", birthdays)
	}
}

// importCard is a minimal vCard; a version of "" leaves the VERSION line out,
// which the import refuses.
func importCard(uid, fn, version string) string {
	if version != "" {
		version = "VERSION:" + version + "\r\n"
	}
	return "BEGIN:VCARD\r\n" + version + "UID:" + uid + "\r\nFN:" + fn + "\r\nEND:VCARD\r\n"
}

// TestContactImportBatchFailureIsRetriedPerContact is
// TestImportBatchFailureIsRetriedPerObject for contacts.
func TestContactImportBatchFailureIsRetriedPerContact(t *testing.T) {
	repo := &importStubRepo{applyImportErr: errors.New("batch failed"), createErr: func(uid string) error {
		if uid == "c-1" {
			return errors.New("disk full")
		}
		return nil
	}}
	file := importCard("c-0", "A", "3.0") + importCard("c-1", "B", "3.0") + importCard("c-2", "C", "3.0") + importCard("c-3", "D", "")
	res, err := NewContactImportUseCase(repo).Execute(context.Background(), 1, 1, []byte(file), ImportOptions{})
	require.NoError(t, err)
	assert.Equal(t, 2, res.Imported)
	assert.Equal(t, 2, res.Failed)
	require.Len(t, res.Errors, 2)
	assert.Equal(t, ImportError{Index: 1, UID: "c-1", Summary: "B", Error: "failed to create: disk full"}, res.Errors[0])
	assert.Equal(t, 3, res.Errors[1].Index, "the errors are in file order")
	require.Len(t, repo.created, 2)
	assert.Equal(t, "c-0", repo.created[0].UID)
	assert.Equal(t, "c-2", repo.created[1].UID)
}

// TestContactImportReplaceWaitsForPendingContact: a card replacing one from
// the same file stores the earlier one first, so each replace names a stored
// contact.
func TestContactImportReplaceWaitsForPendingContact(t *testing.T) {
	repo := &importStubRepo{}
	file := importCard("dup", "A", "3.0") + importCard("dup", "B", "3.0") + importCard("dup", "C", "3.0")
	res, err := NewContactImportUseCase(repo).Execute(context.Background(), 1, 1, []byte(file), ImportOptions{DuplicateHandling: "replace"})
	require.NoError(t, err)
	assert.Equal(t, 3, res.Imported)
	assert.Equal(t, 3, repo.applyImportCalls, "the pending card is stored before each replace")
	assert.Len(t, repo.deleted, 2)
	require.Len(t, repo.created, 1)
	assert.Equal(t, "C", repo.created[0].FormattedName)
}

// TestImportFailedReplacementKeepsTheObject: when the replacement of a stored
// object cannot be stored (it does not encode, or the delete fails in the
// per-object retry), the old one stays, and a later item with its UID still
// replaces it, on its path, instead of being added next to it.
func TestImportFailedReplacementKeepsTheObject(t *testing.T) {
	replace := ImportOptions{DuplicateHandling: "replace"}
	ctx := context.Background()
	onceErr := func() func(string) error {
		failed := false
		return func(string) error {
			if failed {
				return nil
			}
			failed = true
			return errors.New("locked")
		}
	}

	t.Run("event that does not encode", func(t *testing.T) {
		uc, repo := newImportFixture()
		old := &calendar.CalendarObject{ID: 99, UUID: "old", UID: "x", Path: "legacy.ics"}
		repo.objects = append(repo.objects, old)
		// A second DTSTART makes the first event unencodable.
		data := strings.Replace(string(icalWithDuplicateUID("x", 2)), "DTEND:", "DTSTART:20260102T120000Z\r\nDTEND:", 1)
		res, err := uc.Execute(ctx, 42, "cal-uuid", []byte(data), replace)
		require.NoError(t, err)
		require.Equal(t, 1, res.Failed, "%+v", res)
		assert.Contains(t, res.Errors[0].Error, "failed to encode")
		assert.Equal(t, 1, res.Imported)
		assert.Equal(t, []*calendar.CalendarObject{old}, repo.deleted, "replaced by the second event only")
		require.Len(t, repo.objects, 1)
		assert.Equal(t, "legacy.ics", repo.objects[0].Path)
	})
	t.Run("event whose delete fails", func(t *testing.T) {
		uc, repo := newImportFixture()
		old := &calendar.CalendarObject{ID: 99, UUID: "old", UID: "x", Path: "legacy.ics"}
		repo.objects = append(repo.objects, old)
		repo.applyImportErr = errors.New("batch failed")
		repo.deleteErr = onceErr()
		res, err := uc.Execute(ctx, 42, "cal-uuid", icalWithDuplicateUID("x", 2), replace)
		require.NoError(t, err)
		assert.Equal(t, 1, res.Failed)
		assert.Equal(t, 1, res.Imported)
		assert.Equal(t, []*calendar.CalendarObject{old}, repo.deleted)
		require.Len(t, repo.objects, 1)
		assert.Equal(t, "legacy.ics", repo.objects[0].Path)
	})
	t.Run("contact whose delete fails", func(t *testing.T) {
		old := &addressbook.AddressObject{ID: 1, UUID: "old", UID: "x", Path: "legacy.vcf"}
		repo := &importStubRepo{nextID: 1, created: []*addressbook.AddressObject{old}, applyImportErr: errors.New("batch failed"), deleteErr: onceErr()}
		file := importCard("x", "First", "3.0") + importCard("x", "Second", "3.0")
		res, err := NewContactImportUseCase(repo).Execute(ctx, 1, 1, []byte(file), replace)
		require.NoError(t, err)
		require.Equal(t, 1, res.Failed, "%+v", res)
		assert.Equal(t, "failed to delete existing: locked", res.Errors[0].Error)
		assert.Equal(t, 1, res.Imported)
		assert.Equal(t, []string{"old"}, repo.deleted)
		require.Len(t, repo.created, 1)
		assert.Equal(t, "Second", repo.created[0].FormattedName)
		assert.Equal(t, "legacy.vcf", repo.created[0].Path)
	})
}

// TestContactImportGivesEveryCardItsOwnPath: a path a card of the same file
// takes is occupied for the cards after it. A replaced contact keeps its path
// "y.vcf", so a new card with the UID "y" must get another one; two contacts at
// one path would make every CardDAV lookup of it ambiguous.
func TestContactImportGivesEveryCardItsOwnPath(t *testing.T) {
	repo := &importStubRepo{nextID: 1, created: []*addressbook.AddressObject{{ID: 1, UUID: "old", UID: "x", Path: "y.vcf"}}}
	file := importCard("x", "Replacement", "3.0") + importCard("y", "New", "3.0")
	res, err := NewContactImportUseCase(repo).Execute(context.Background(), 1, 1, []byte(file), ImportOptions{DuplicateHandling: "replace"})
	require.NoError(t, err)
	require.Equal(t, 2, res.Imported, "%+v", res)
	require.Len(t, repo.created, 2)
	assert.Equal(t, "Replacement", repo.created[0].FormattedName)
	assert.Equal(t, "y.vcf", repo.created[0].Path, "a replaced contact keeps its path")
	assert.Equal(t, "New", repo.created[1].FormattedName)
	assert.NotEqual(t, "y.vcf", repo.created[1].Path)
	assert.NotEmpty(t, repo.created[1].Path)
}

// TestContactImportReplacesTheLowestIDOfADuplicateUID: when a book already
// holds two contacts with one UID, the import replaces the one with the lower
// id, which is the one GetObjectByUID finds.
func TestContactImportReplacesTheLowestIDOfADuplicateUID(t *testing.T) {
	repo := &importStubRepo{nextID: 2, created: []*addressbook.AddressObject{
		{ID: 1, UUID: "first", UID: "dup", Path: "first.vcf"}, {ID: 2, UUID: "second", UID: "dup", Path: "second.vcf"}}}
	res, err := NewContactImportUseCase(repo).Execute(context.Background(), 1, 1, []byte(importCard("dup", "New", "3.0")), ImportOptions{DuplicateHandling: "replace"})
	require.NoError(t, err)
	require.Equal(t, 1, res.Imported, "%+v", res)
	assert.Equal(t, []string{"first"}, repo.deleted)
	require.Len(t, repo.created, 2)
	assert.Equal(t, "first.vcf", repo.created[1].Path)
}
