package database

import (
	"testing"

	"github.com/jherrma/caldav-server/internal/config"
	"github.com/jherrma/caldav-server/internal/domain"
	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/jherrma/caldav-server/internal/domain/sharing"
	"github.com/jherrma/caldav-server/internal/domain/user"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func openMigratedSQLite(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := New(&config.Config{
		DataDir:  t.TempDir(),
		Database: config.DatabaseConfig{Driver: "sqlite", AutoMigrate: true},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db.DB()
}

func seedUser(t *testing.T, g *gorm.DB, name string) uint {
	t.Helper()
	u := user.User{UUID: name, Email: name + "@example.com", Username: name, PasswordHash: "x", DisplayName: name}
	require.NoError(t, g.Create(&u).Error)
	return u.ID
}

// legacyAddressBookShare is addressbook_shares before #254 (no hide_birthdays).
type legacyAddressBookShare struct {
	ID            uint   `gorm:"primaryKey"`
	UUID          string `gorm:"uniqueIndex;size:36;not null"`
	AddressBookID uint   `gorm:"not null"`
	SharedWithID  uint   `gorm:"not null"`
	Permission    string `gorm:"size:20;not null"`
}

func (legacyAddressBookShare) TableName() string { return "addressbook_shares" }

// TestMigrations_ContactDates (#254): AutoMigrate creates contact_dates with
// the (address_book_id, month, day) index, and an existing share table gains
// hide_birthdays with existing rows shown (false).
func TestMigrations_ContactDates(t *testing.T) {
	g := openMigratedSQLite(t)
	require.NoError(t, g.AutoMigrate(Models()...))
	owner, reader := seedUser(t, g, "owner"), seedUser(t, g, "reader")
	book := addressbook.AddressBook{UUID: "b1", UserID: owner, Path: "b1", Name: "B", SyncToken: "t", CTag: "t"}
	require.NoError(t, g.Create(&book).Error)
	require.NoError(t, g.Migrator().DropTable("addressbook_shares"))
	require.NoError(t, g.AutoMigrate(&legacyAddressBookShare{}))
	require.NoError(t, g.Create(&legacyAddressBookShare{UUID: "s1", AddressBookID: book.ID, SharedWithID: reader, Permission: "read"}).Error)

	require.NoError(t, g.AutoMigrate(Models()...))
	require.NoError(t, g.AutoMigrate(Models()...)) // a second boot too

	m := g.Migrator()
	assert.True(t, m.HasTable(&addressbook.ContactDate{}))
	indexes, err := m.GetIndexes(&addressbook.ContactDate{})
	require.NoError(t, err)
	var cols []string
	for _, idx := range indexes {
		if idx.Name() == "idx_contact_dates_book_md" {
			cols = idx.Columns()
		}
	}
	assert.Equal(t, []string{"address_book_id", "month", "day"}, cols)

	var share sharing.AddressBookShare
	require.NoError(t, g.First(&share).Error)
	assert.False(t, share.HideBirthdays, "existing shares show their birthdays")
}

// TestBackfillContactDates (#254): the data migration derives the rows of
// every live contact, writes nothing else, runs once (marker) and gives the
// same rows when run again after the marker is removed.
func TestBackfillContactDates(t *testing.T) {
	g := openMigratedSQLite(t)
	require.NoError(t, g.AutoMigrate(Models()...))

	book := addressbook.AddressBook{UUID: "b1", UserID: seedUser(t, g, "owner"), Path: "b1", Name: "B", SyncToken: "t", CTag: "t"}
	require.NoError(t, g.Create(&book).Error)
	card := func(extra string) string {
		return "BEGIN:VCARD\r\nVERSION:3.0\r\nFN:John Doe\r\nUID:u\r\n" + extra + "END:VCARD\r\n"
	}
	contacts := []addressbook.AddressObject{
		{UUID: "c1", AddressBookID: book.ID, Path: "c1.vcf", UID: "c1", ETag: "e1", VCardVersion: "3.0",
			VCardData: card("BDAY:1994-03-12\r\nitem1.X-ABDATE:2010-06-01\r\nitem1.X-ABLabel:Wedding anniversary\r\n"), FormattedName: "John Doe"},
		{UUID: "c2", AddressBookID: book.ID, Path: "c2.vcf", UID: "c2", ETag: "e2", VCardVersion: "3.0",
			VCardData: card("BDAY:foo\r\n"), FormattedName: "John Doe"},
		{UUID: "c3", AddressBookID: book.ID, Path: "c3.vcf", UID: "c3", ETag: "e3", VCardVersion: "3.0",
			VCardData: card("BDAY:--0501\r\n"), FormattedName: "John Doe"},
	}
	for i := range contacts {
		require.NoError(t, g.Create(&contacts[i]).Error)
	}
	// A deleted contact gets no row.
	deleted := addressbook.AddressObject{UUID: "c4", AddressBookID: book.ID, Path: "c4.vcf", UID: "c4", ETag: "e4",
		VCardVersion: "3.0", VCardData: card("BDAY:2000-01-01\r\n")}
	require.NoError(t, g.Create(&deleted).Error)
	require.NoError(t, g.Delete(&deleted).Error)

	rows := func() []addressbook.ContactDate {
		var out []addressbook.ContactDate
		require.NoError(t, g.Order("address_object_id, label").Find(&out).Error)
		for i := range out {
			out[i].ID = 0
		}
		return out
	}

	require.NoError(t, RunDataMigrations(g))
	first := rows()
	require.Len(t, first, 3)
	assert.Equal(t, addressbook.LabelBirthday, first[0].Label)
	assert.Equal(t, addressbook.KindBirthday, first[0].Kind)
	assert.Equal(t, addressbook.KindOther, first[1].Kind)
	assert.Equal(t, 1994, *first[0].Year)
	assert.Equal(t, "Wedding anniversary", first[1].Label)
	assert.Equal(t, contacts[2].ID, first[2].AddressObjectID)
	assert.Nil(t, first[2].Year, "--0501 has no year")

	var after addressbook.AddressObject
	require.NoError(t, g.First(&after, contacts[0].ID).Error)
	assert.Equal(t, "e1", after.ETag, "the backfill touches no contact")

	// One-shot: rows deleted by hand are not re-derived on the next boot …
	require.NoError(t, g.Where("1 = 1").Delete(&addressbook.ContactDate{}).Error)
	require.NoError(t, RunDataMigrations(g))
	assert.Empty(t, rows())

	// … and with the marker removed the same rows come back (vCard = truth).
	require.NoError(t, g.Where("key = ?", backfillContactDatesMarkerKey).Delete(&domain.SystemSetting{}).Error)
	require.NoError(t, RunDataMigrations(g))
	assert.Equal(t, first, rows())

	// Running it again (marker removed once more) is idempotent.
	require.NoError(t, g.Where("key = ?", backfillContactDatesMarkerKey).Delete(&domain.SystemSetting{}).Error)
	require.NoError(t, RunDataMigrations(g))
	assert.Equal(t, first, rows())
}
