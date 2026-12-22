package repository_test

import (
	"context"
	"sort"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jherrma/caldav-server/internal/adapter/repository"
	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/jherrma/caldav-server/internal/domain/sharing"
	"github.com/jherrma/caldav-server/internal/domain/user"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// recordingSync records what the address-book repository tells the birthday
// calendar (#254).
type recordingSync struct {
	mu       sync.Mutex
	contacts []string
	books    [][]uint
	users    [][]uint
}

func (s *recordingSync) ContactChanged(_ context.Context, contactUUID string, bookIDs ...uint) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.contacts = append(s.contacts, contactUUID)
	s.books = append(s.books, bookIDs)
}

func (s *recordingSync) UsersChanged(_ context.Context, userIDs ...uint) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := append([]uint(nil), userIDs...)
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	s.users = append(s.users, ids)
}

func (s *recordingSync) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.contacts, s.books, s.users = nil, nil, nil
}

type contactDateFixture struct {
	t     *testing.T
	db    *gorm.DB
	repo  *repository.AddressBookRepository
	dates *repository.ContactDateRepository
	sync  *recordingSync
}

func newContactDateFixture(t *testing.T) *contactDateFixture {
	db := openAccountDB(t)
	repo := repository.NewAddressBookRepository(db).(*repository.AddressBookRepository)
	s := &recordingSync{}
	repo.SetBirthdaySync(s)
	return &contactDateFixture{t: t, db: db, repo: repo, dates: repository.NewContactDateRepository(db), sync: s}
}

func (f *contactDateFixture) user(name string) uint {
	u := user.User{UUID: uuid.NewString(), Email: name + "@x.test", Username: name, PasswordHash: "x", DisplayName: name}
	require.NoError(f.t, f.db.Create(&u).Error)
	return u.ID
}

func (f *contactDateFixture) book(owner uint, name string) *addressbook.AddressBook {
	ab := &addressbook.AddressBook{UUID: uuid.NewString(), UserID: owner, Path: name, Name: name}
	require.NoError(f.t, f.repo.Create(context.Background(), ab))
	return ab
}

func (f *contactDateFixture) share(bookID, userID uint) {
	require.NoError(f.t, f.db.Create(&sharing.AddressBookShare{
		UUID: uuid.NewString(), AddressBookID: bookID, SharedWithID: userID, Permission: "read",
	}).Error)
}

func vcardWith(name, extra string) string {
	return "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:" + name + "\r\nFN:" + name + "\r\n" + extra + "END:VCARD\r\n"
}

func (f *contactDateFixture) contact(bookID uint, name, extra string) *addressbook.AddressObject {
	obj := &addressbook.AddressObject{
		UUID: uuid.NewString(), AddressBookID: bookID, Path: name + ".vcf", UID: name, ETag: "e",
		VCardVersion: "3.0", VCardData: vcardWith(name, extra), FormattedName: name,
	}
	require.NoError(f.t, f.repo.CreateObject(context.Background(), obj))
	return obj
}

func (f *contactDateFixture) rows(objectID uint) []addressbook.ContactDate {
	var out []addressbook.ContactDate
	require.NoError(f.t, f.db.Where("address_object_id = ?", objectID).Order("id").Find(&out).Error)
	return out
}

func TestContactDatesFollowEveryWrite(t *testing.T) {
	f := newContactDateFixture(t)
	ctx := context.Background()
	owner := f.user("owner")
	book, other := f.book(owner, "a"), f.book(owner, "b")

	// Create: rows derived, listener told about the birthday.
	c := f.contact(book.ID, "John", "BDAY:1994-03-12\r\nANNIVERSARY:2010-06-01\r\n")
	rows := f.rows(c.ID)
	require.Len(t, rows, 2)
	assert.Equal(t, addressbook.LabelBirthday, rows[0].Label)
	assert.Equal(t, book.ID, rows[0].AddressBookID)
	assert.Equal(t, []string{c.UUID}, f.sync.contacts)

	// A contact without a birthday tells the listener nothing; an invalid
	// BDAY still saves (no row).
	f.sync.reset()
	bad := f.contact(book.ID, "Bad", "BDAY:foo\r\n")
	assert.Empty(t, f.rows(bad.ID))
	assert.Empty(t, f.sync.contacts)

	// Update with only an unrelated change: rows unchanged, nobody told.
	f.sync.reset()
	c.VCardData = vcardWith("John", "BDAY:1994-03-12\r\nANNIVERSARY:2010-06-01\r\nNOTE:hi\r\n")
	require.NoError(t, f.repo.UpdateObject(ctx, c))
	assert.Equal(t, rows, f.rows(c.ID), "the same rows, ids included: nothing was rewritten")
	assert.Empty(t, f.sync.contacts)

	// A renamed contact with a birthday is news for the calendar.
	c.VCardData = vcardWith("Johnny", "BDAY:1994-03-12\r\n")
	c.FormattedName = "Johnny"
	require.NoError(t, f.repo.UpdateObject(ctx, c))
	assert.Len(t, f.rows(c.ID), 1)
	assert.Equal(t, []string{c.UUID}, f.sync.contacts)

	// Move: the rows follow the contact into the other book.
	f.sync.reset()
	src := c.AddressBookID
	c.AddressBookID = other.ID
	require.NoError(t, f.repo.MoveObject(ctx, c, src))
	assert.Equal(t, other.ID, f.rows(c.ID)[0].AddressBookID)
	assert.Equal(t, [][]uint{{book.ID, other.ID}}, f.sync.books)

	// Delete: the rows go, the listener is told.
	f.sync.reset()
	require.NoError(t, f.repo.DeleteObjectByUUID(ctx, c.UUID))
	assert.Empty(t, f.rows(c.ID))
	assert.Equal(t, []string{c.UUID}, f.sync.contacts)
}

func TestContactDatesGoWithTheirBook(t *testing.T) {
	f := newContactDateFixture(t)
	owner, reader := f.user("owner"), f.user("reader")
	book := f.book(owner, "a")
	f.share(book.ID, reader)
	c := f.contact(book.ID, "John", "BDAY:1994-03-12\r\n")
	f.sync.reset()

	require.NoError(t, f.repo.Delete(context.Background(), book.ID))
	assert.Empty(t, f.rows(c.ID))
	assert.Equal(t, [][]uint{{owner, reader}}, f.sync.users, "owner and reader regenerate")
}

func TestListBirthdaysForUser(t *testing.T) {
	f := newContactDateFixture(t)
	ctx := context.Background()
	alice, bob, carol := f.user("alice"), f.user("bob"), f.user("carol")
	aliceBook, bobBook := f.book(alice, "alice"), f.book(bob, "bob")
	f.share(bobBook.ID, alice)
	a := f.contact(aliceBook.ID, "Ann", "BDAY:1990-01-02\r\nANNIVERSARY:2000-02-03\r\n")
	b := f.contact(bobBook.ID, "Ben", "BDAY:--0405\r\n")
	f.contact(aliceBook.ID, "NoBday", "")

	got, err := f.dates.ListBirthdaysForUser(ctx, alice, "")
	require.NoError(t, err)
	names := []string{}
	for _, d := range got {
		names = append(names, d.FormattedName)
		assert.Equal(t, addressbook.LabelBirthday, d.Label, "only birthdays")
	}
	assert.ElementsMatch(t, []string{"Ann", "Ben"}, names)

	one, err := f.dates.ListBirthdaysForUser(ctx, alice, b.UUID)
	require.NoError(t, err)
	require.Len(t, one, 1)
	assert.Equal(t, bobBook.UUID, one[0].AddressBookUUID)
	assert.Nil(t, one[0].Year)

	// Hiding the shared book removes it for alice only.
	require.NoError(t, f.dates.SetBirthdaysHidden(ctx, bobBook.ID, alice, true))
	got, err = f.dates.ListBirthdaysForUser(ctx, alice, "")
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, a.UUID, got[0].ContactUUID)
	got, err = f.dates.ListBirthdaysForUser(ctx, bob, "")
	require.NoError(t, err)
	assert.Len(t, got, 1, "the owner is unaffected")
	assert.ErrorIs(t, f.dates.SetBirthdaysHidden(ctx, bobBook.ID, carol, true), addressbook.ErrShareNotFound)

	// Carol reads nothing.
	got, err = f.dates.ListBirthdaysForUser(ctx, carol, "")
	require.NoError(t, err)
	assert.Empty(t, got)

	// ListDates: every label, narrowed to the books and months asked for.
	all, err := f.dates.ListDates(ctx, []uint{aliceBook.ID}, nil)
	require.NoError(t, err)
	assert.Len(t, all, 2)
	feb, err := f.dates.ListDates(ctx, []uint{aliceBook.ID, bobBook.ID}, []int{2, 4})
	require.NoError(t, err)
	require.Len(t, feb, 2)
	assert.Equal(t, addressbook.LabelAnniversary, feb[0].Label)
	none, err := f.dates.ListDates(ctx, nil, nil)
	require.NoError(t, err)
	assert.Empty(t, none)

	users, err := f.dates.AffectedUsers(ctx, []uint{bobBook.ID})
	require.NoError(t, err)
	assert.ElementsMatch(t, []uint{bob, alice}, users)

	active, err := f.dates.ListActiveUserIDs(ctx)
	require.NoError(t, err)
	assert.Equal(t, []uint{alice, bob, carol}, active)
}

// The kind decides what a birthday is, not the label (#254): a date labelled
// "birthday" is none, next to a BDAY or without one, for the calendar's query and
// for the delete notification.
func TestBirthdayRowsAreChosenByKind(t *testing.T) {
	f := newContactDateFixture(t)
	ctx := context.Background()
	alice := f.user("alice")
	book := f.book(alice, "alice")
	twice := f.contact(book.ID, "Twice", "BDAY:1990-01-02\r\nitem1.X-ABDATE:1990-03-03\r\nitem1.X-ABLabel:birthday\r\n")
	labelled := f.contact(book.ID, "Labelled", "item1.X-ABDATE:1990-04-04\r\nitem1.X-ABLabel:birthday\r\n")

	got, err := f.dates.ListBirthdaysForUser(ctx, alice, "")
	require.NoError(t, err)
	days := []string{}
	for _, d := range got {
		assert.Equal(t, addressbook.KindBirthday, d.Kind)
		days = append(days, d.FormattedName+" "+d.DateString())
	}
	assert.ElementsMatch(t, []string{"Twice 1990-01-02"}, days)

	f.sync.reset()
	require.NoError(t, f.repo.DeleteObjectByUUID(ctx, labelled.UUID))
	assert.Empty(t, f.sync.contacts, "no birthday went")
	require.NoError(t, f.repo.DeleteObjectByUUID(ctx, twice.UUID))
	assert.Equal(t, []string{twice.UUID}, f.sync.contacts)
}

// Deleting an account takes its shared contacts out of the readers' birthday
// calendars at once (#254): the readers of its books are told after the
// commit; the deleted account itself and unrelated users are not.
func TestAccountDeletionRegeneratesReadersBirthdays(t *testing.T) {
	f := newContactDateFixture(t)
	ctx := context.Background()
	owner, reader1, reader2, other := f.user("owner"), f.user("reader1"), f.user("reader2"), f.user("other")
	a, b := f.book(owner, "a"), f.book(owner, "b")
	f.share(a.ID, reader1)
	f.share(a.ID, reader2)
	f.share(b.ID, reader2)
	// A book shared WITH the deleted account: its owner is not affected.
	f.share(f.book(other, "o").ID, owner)
	f.contact(a.ID, "John", "BDAY:1994-03-12\r\n")

	users := repository.NewUserRepository(f.db)
	users.(interface {
		SetBirthdaySync(addressbook.BirthdaySync)
	}).SetBirthdaySync(f.sync)
	f.sync.reset()

	require.NoError(t, users.Delete(ctx, owner))
	assert.Equal(t, [][]uint{{reader1, reader2}}, f.sync.users)

	// An account without shared books tells nobody.
	f.sync.reset()
	require.NoError(t, users.Delete(ctx, reader1))
	assert.Empty(t, f.sync.users)
}

// A bulk import (#268) is a write path like the others (#254): the dates of
// the new contacts are derived, those of a replaced contact go, and the
// batch reports whether a birthday came or went. The listener is told by
// RebuildBirthdays only, for the book's owner and readers (#283).
func TestApplyImportKeepsContactDates(t *testing.T) {
	f := newContactDateFixture(t)
	ctx := context.Background()
	owner, reader := f.user("owner"), f.user("reader")
	book := f.book(owner, "a")
	f.share(book.ID, reader)
	card := func(name, extra string) *addressbook.AddressObject {
		return &addressbook.AddressObject{
			UUID: uuid.NewString(), Path: name + ".vcf", UID: name, ETag: "e",
			VCardVersion: "3.0", VCardData: vcardWith(name, extra), FormattedName: name,
		}
	}
	apply := func(writes ...addressbook.ImportWrite) bool {
		t.Helper()
		birthdays, err := f.repo.ApplyImport(ctx, book.ID, writes)
		require.NoError(t, err)
		return birthdays
	}

	john, jane := card("John", "BDAY:1994-03-12\r\nANNIVERSARY:2010-06-01\r\n"), card("Jane", "BDAY:--0405\r\n")
	plain := card("Plain", "")
	assert.True(t, apply(addressbook.ImportWrite{Create: john}, addressbook.ImportWrite{Create: jane}, addressbook.ImportWrite{Create: plain}))
	rows := f.rows(john.ID)
	require.Len(t, rows, 2)
	assert.Equal(t, addressbook.KindBirthday, rows[0].Kind)
	assert.Equal(t, book.ID, rows[0].AddressBookID)
	assert.Len(t, f.rows(jane.ID), 1)
	assert.Empty(t, f.rows(plain.ID))
	assert.Empty(t, f.sync.users, "a batch rebuilds nothing itself")
	assert.Empty(t, f.sync.contacts)
	f.repo.RebuildBirthdays(ctx, book.ID)
	assert.Equal(t, [][]uint{{owner, reader}}, f.sync.users)

	// Replaced by a card without a birthday: the old rows go, and the calendar
	// must drop the event.
	f.sync.reset()
	john2 := card("John", "ANNIVERSARY:2010-06-01\r\n")
	assert.True(t, apply(addressbook.ImportWrite{Replace: john, Create: john2}))
	assert.Empty(t, f.rows(john.ID))
	assert.Len(t, f.rows(john2.ID), 1)

	// No birthday before or after.
	assert.False(t, apply(addressbook.ImportWrite{Replace: john2, Create: card("John", "ANNIVERSARY:2011-06-01\r\n")},
		addressbook.ImportWrite{Create: card("Other", "")}))

	// A failed batch keeps the old rows and reports no birthday.
	clash := card("Clash", "BDAY:1990-01-01\r\n")
	clash.UUID = plain.UUID
	birthdays, err := f.repo.ApplyImport(ctx, book.ID, []addressbook.ImportWrite{{Replace: jane, Create: clash}})
	require.Error(t, err)
	assert.False(t, birthdays)
	assert.Len(t, f.rows(jane.ID), 1)
	assert.Empty(t, f.sync.users)
	assert.Empty(t, f.sync.contacts)
}
