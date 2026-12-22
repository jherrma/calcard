package importexport

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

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
