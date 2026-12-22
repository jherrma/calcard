package repository_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/jherrma/caldav-server/internal/adapter/repository"
	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	contactuc "github.com/jherrma/caldav-server/internal/usecase/contact"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// TestPhotoPresenceListing (#268, finding 8): a contact listing read with
// WithPhotoPresenceOnly carries no PHOTO but HasPhoto, and maps to exactly the
// contacts a fully hydrated listing maps to (photo_url included).
func TestPhotoPresenceListing(t *testing.T) {
	db := perfDB(t)
	ctx := context.Background()
	repo := repository.NewAddressBookRepository(db)
	ab := &addressbook.AddressBook{UUID: "pp-ab", UserID: 1, Path: "pp-ab", Name: "ab"}
	require.NoError(t, repo.Create(ctx, ab))
	for i := 0; i < 6; i++ {
		photo := ""
		if i%2 == 0 {
			photo = "PHOTO;ENCODING=b;TYPE=JPEG:aGVsbG8=\r\n"
		}
		card := fmt.Sprintf("BEGIN:VCARD\r\nVERSION:3.0\r\nUID:pp-%d\r\nFN:Person %d\r\nN:Person;%d;;;\r\nEMAIL:p%d@example.com\r\n%sCATEGORIES:A,B\r\nEND:VCARD\r\n", i, i, i, i, photo)
		o := &addressbook.AddressObject{UUID: fmt.Sprintf("pp-%d", i), AddressBookID: ab.ID, Path: fmt.Sprintf("pp-%d.vcf", i), UID: fmt.Sprintf("pp-%d", i), ETag: "e", VCardData: card, VCardVersion: "3.0"}
		require.NoError(t, o.PopulateDenormFieldsFromVCard())
		require.NoError(t, repo.CreateObject(ctx, o))
	}

	full, _, err := repo.ListObjects(ctx, ab.ID, 50, 0, "name", "asc")
	require.NoError(t, err)
	slim, _, err := repo.ListObjects(addressbook.WithPhotoPresenceOnly(ctx), ab.ID, 50, 0, "name", "asc")
	require.NoError(t, err)
	require.Len(t, slim, 6)
	withURL := 0
	for i := range slim {
		assert.NotContains(t, slim[i].VCardData, "PHOTO", "no photo is injected")
		assert.Equal(t, i%2 == 0, slim[i].HasPhoto, slim[i].UID)
		a, b := contactuc.FromAddressObject(&full[i]), contactuc.FromAddressObject(&slim[i])
		a.PhotoType = "" // not serialized (json:"-"), and unknown without the PHOTO
		assert.Equal(t, a, b, slim[i].UID)
		if b.PhotoURL != "" {
			withURL++
		}
	}
	assert.Equal(t, 3, withURL)

	found, err := repo.SearchObjectsInBooks(addressbook.WithPhotoPresenceOnly(ctx), []uint{ab.ID}, "person", 10, 0)
	require.NoError(t, err)
	require.Len(t, found, 6)
	for _, o := range found {
		assert.Equal(t, o.UID == "pp-0" || o.UID == "pp-2" || o.UID == "pp-4", o.HasPhoto, o.UID)
	}
}

// TestPhotoPresencePastOneChunk: a listing longer than one IN list (500 ids)
// marks the photos of every contact.
func TestPhotoPresencePastOneChunk(t *testing.T) {
	db := perfDB(t)
	abID := seedPerfAddressBook(t, db, 501)
	var ids []uint
	require.NoError(t, db.Model(&addressbook.AddressObject{}).Where("address_book_id = ?", abID).Pluck("id", &ids).Error)
	photos := make([]addressbook.ContactPhoto, 0, len(ids))
	for _, id := range ids {
		photos = append(photos, addressbook.ContactPhoto{AddressObjectID: id, PhotoData: "aGVsbG8=", PhotoType: "JPEG"})
	}
	require.NoError(t, db.CreateInBatches(photos, 500).Error)

	objs, _, err := repository.NewAddressBookRepository(db).ListObjects(addressbook.WithPhotoPresenceOnly(context.Background()), abID, -1, 0, "", "")
	require.NoError(t, err)
	require.Len(t, objs, 501)
	for _, o := range objs {
		require.True(t, o.HasPhoto, o.UID)
	}
}

// TestPhotoPresenceIgnoresEmptyPhotoRow: a photo row without data is no photo,
// as for the hydrated read, which injects nothing for it.
func TestPhotoPresenceIgnoresEmptyPhotoRow(t *testing.T) {
	db := perfDB(t)
	abID := seedPerfAddressBook(t, db, 2)
	var ids []uint
	require.NoError(t, db.Model(&addressbook.AddressObject{}).Where("address_book_id = ?", abID).Order("id").Pluck("id", &ids).Error)
	require.Len(t, ids, 2)
	require.NoError(t, db.Create(&[]addressbook.ContactPhoto{
		{AddressObjectID: ids[0], PhotoData: "", PhotoType: "JPEG"},
		{AddressObjectID: ids[1], PhotoData: "aGVsbG8=", PhotoType: "JPEG"},
	}).Error)

	objs, _, err := repository.NewAddressBookRepository(db).ListObjects(addressbook.WithPhotoPresenceOnly(context.Background()), abID, -1, 0, "", "")
	require.NoError(t, err)
	require.Len(t, objs, 2)
	for _, o := range objs {
		assert.Equal(t, o.ID == ids[1], o.HasPhoto, o.UID)
	}
}

// TestUpdateObjectKeepsUnchangedPhotoRow (#268, finding 8): an edit that does
// not touch the photo writes no photo row; a changed photo still is.
func TestUpdateObjectKeepsUnchangedPhotoRow(t *testing.T) {
	db := perfDB(t)
	ctx := context.Background()
	repo := repository.NewAddressBookRepository(db)
	ab := &addressbook.AddressBook{UUID: "up-ab", UserID: 1, Path: "up-ab", Name: "ab"}
	require.NoError(t, repo.Create(ctx, ab))
	card := func(fn, photo string) string {
		return "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:up\r\nFN:" + fn + "\r\nPHOTO;ENCODING=b;TYPE=JPEG:" + photo + "\r\nEND:VCARD\r\n"
	}
	o := &addressbook.AddressObject{UUID: "up", AddressBookID: ab.ID, Path: "up.vcf", UID: "up", ETag: "e", VCardData: card("A", "aGVsbG8="), VCardVersion: "3.0"}
	require.NoError(t, repo.CreateObject(ctx, o))

	var photoWrites int
	require.NoError(t, db.Callback().Update().After("gorm:update").Register("perf268:photo-writes", func(tx *gorm.DB) {
		if tx.Statement.Table == "contact_photos" {
			photoWrites++
		}
	}))
	o.VCardData = card("B", "aGVsbG8=")
	require.NoError(t, repo.UpdateObject(ctx, o))
	assert.Zero(t, photoWrites, "same photo: no write")

	o.VCardData = card("B", "d29ybGQ=")
	require.NoError(t, repo.UpdateObject(ctx, o))
	assert.Equal(t, 1, photoWrites)
	got, err := repo.GetObjectByUUID(ctx, "up")
	require.NoError(t, err)
	assert.Contains(t, got.VCardData, "d29ybGQ=")
}
