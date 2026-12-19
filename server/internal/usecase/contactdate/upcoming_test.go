package contactdate_test

import (
	"context"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jherrma/caldav-server/internal/adapter/repository"
	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/jherrma/caldav-server/internal/domain/sharing"
	"github.com/jherrma/caldav-server/internal/domain/user"
	"github.com/jherrma/caldav-server/internal/infrastructure/database"
	addressbookuc "github.com/jherrma/caldav-server/internal/usecase/addressbook"
	"github.com/jherrma/caldav-server/internal/usecase/contactdate"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func intp(i int) *int { return &i }

func day(s string) time.Time {
	t, _ := time.Parse("2006-01-02", s)
	return t
}

func TestNextOccurrence(t *testing.T) {
	today := day("2026-06-15")
	cases := []struct {
		d    addressbook.ContactDate
		want string
		ok   bool
	}{
		{addressbook.ContactDate{Month: 6, Day: 15, Yearly: true}, "2026-06-15", true},
		{addressbook.ContactDate{Month: 6, Day: 14, Yearly: true}, "2027-06-14", true},
		{addressbook.ContactDate{Month: 2, Day: 29, Yearly: true}, "2027-02-28", true},
		{addressbook.ContactDate{Month: 2, Day: 29, Year: intp(2000), Yearly: true}, "2027-02-28", true},
		{addressbook.ContactDate{Month: 7, Day: 1, Year: intp(2026), Yearly: false}, "2026-07-01", true},
		{addressbook.ContactDate{Month: 7, Day: 1, Year: intp(2025), Yearly: false}, "", false},
	}
	for _, c := range cases {
		got, ok := contactdate.NextOccurrence(c.d, today)
		assert.Equal(t, c.ok, ok, "%+v", c.d)
		if ok {
			assert.Equal(t, c.want, got.Format("2006-01-02"), "%+v", c.d)
		}
	}
	got, _ := contactdate.NextOccurrence(addressbook.ContactDate{Month: 2, Day: 29, Yearly: true}, day("2027-06-15"))
	assert.Equal(t, "2028-02-29", got.Format("2006-01-02"), "leap year")
}

type fixedZone struct{ loc *time.Location }

func (z fixedZone) One(context.Context, uint) (*time.Location, bool, error) { return z.loc, true, nil }

func TestUpcoming(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "u.db") + "?_foreign_keys=on"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(database.Models()...))
	ctx := context.Background()
	books := repository.NewAddressBookRepository(db)
	shares := repository.NewAddressBookShareRepository(db)

	mkUser := func(name string) uint {
		u := user.User{UUID: uuid.NewString(), Email: name + "@x.test", Username: name, PasswordHash: "x", DisplayName: name}
		require.NoError(t, db.Create(&u).Error)
		return u.ID
	}
	mkBook := func(owner uint) *addressbook.AddressBook {
		ab := &addressbook.AddressBook{UUID: uuid.NewString(), UserID: owner, Path: uuid.NewString(), Name: "book"}
		require.NoError(t, books.Create(ctx, ab))
		return ab
	}
	mkContact := func(bookID uint, name, lines string) {
		data := "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:" + name + "\r\nFN:" + name + "\r\n" + lines + "END:VCARD\r\n"
		require.NoError(t, books.CreateObject(ctx, &addressbook.AddressObject{UUID: uuid.NewString(), AddressBookID: bookID,
			Path: name + ".vcf", UID: name, ETag: "e", VCardVersion: "3.0", VCardData: data, FormattedName: name}))
	}
	alice, bob, carol := mkUser("alice"), mkUser("bob"), mkUser("carol")
	own, shared, foreign := mkBook(alice), mkBook(bob), mkBook(carol)
	require.NoError(t, db.Create(&sharing.AddressBookShare{UUID: uuid.NewString(), AddressBookID: shared.ID, SharedWithID: alice, Permission: "read"}).Error)
	mkContact(own.ID, "John", "BDAY:1994-06-20\r\nitem1.X-ABDATE:2010-06-16\r\nitem1.X-ABLabel:Wedding anniversary\r\n")
	mkContact(own.ID, "NoYear", "BDAY:--0615\r\n")
	mkContact(own.ID, "Far", "BDAY:1990-12-01\r\n")
	mkContact(shared.ID, "Jane", "BDAY:2000-07-01\r\n")
	mkContact(foreign.ID, "Hidden", "BDAY:2000-06-16\r\n")

	// 23:30 UTC on Jun 14 is already Jun 15 in Berlin: today comes from the
	// user's zone.
	now := time.Date(2026, 6, 14, 23, 30, 0, 0, time.UTC)
	berlin, _ := time.LoadLocation("Europe/Berlin")
	uc := contactdate.NewUpcomingUseCase(addressbookuc.NewListUseCase(books, shares), repository.NewContactDateRepository(db), fixedZone{berlin})

	out, err := uc.Execute(ctx, contactdate.UpcomingInput{UserID: alice, Now: now})
	require.NoError(t, err)
	var got []string
	for _, d := range out.Dates {
		years := "-"
		if d.Years != nil {
			years = strconv.Itoa(*d.Years)
		}
		got = append(got, d.Next.Format("01-02")+" "+d.Name+" "+d.Label+" "+years)
	}
	assert.Equal(t, []string{
		"06-15 NoYear Birthday -",
		"06-16 John Wedding anniversary 16",
		"06-20 John Birthday 32",
		"07-01 Jane Birthday 26",
	}, got, "30 days, own and shared books, sorted by days until")
	assert.Equal(t, 0, out.Dates[0].DaysUntil)
	assert.Equal(t, 16, out.Dates[3].DaysUntil)

	// Birthdays only, six months, one book.
	out, err = uc.Execute(ctx, contactdate.UpcomingInput{UserID: alice, Now: now, BirthdaysOnly: true,
		AddressBookUUID: own.UUID, Horizon: func(t time.Time) time.Time { return t.AddDate(0, 6, 0) }})
	require.NoError(t, err)
	require.Len(t, out.Dates, 3)
	assert.Equal(t, "Far", out.Dates[2].Name)

	// Limit.
	out, err = uc.Execute(ctx, contactdate.UpcomingInput{UserID: alice, Now: now, Limit: 1})
	require.NoError(t, err)
	assert.Len(t, out.Dates, 1)
	assert.True(t, out.Truncated)

	// A book alice cannot read is an error, never an empty list.
	for _, id := range []string{foreign.UUID, uuid.NewString()} {
		_, err = uc.Execute(ctx, contactdate.UpcomingInput{UserID: alice, Now: now, AddressBookUUID: id})
		assert.ErrorIs(t, err, contactdate.ErrAddressBookNotFound)
	}
}
