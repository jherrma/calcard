package birthday_test

import (
	"context"
	"errors"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jherrma/caldav-server/internal/adapter/repository"
	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/jherrma/caldav-server/internal/domain/calendar"
	"github.com/jherrma/caldav-server/internal/domain/sharing"
	"github.com/jherrma/caldav-server/internal/domain/user"
	"github.com/jherrma/caldav-server/internal/infrastructure/database"
	"github.com/jherrma/caldav-server/internal/usecase/birthday"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func intp(i int) *int { return &i }

func TestTitle(t *testing.T) {
	assert.Equal(t, "John Doe (32 years)", birthday.Title("John Doe", intp(1994), 2026))
	assert.Equal(t, "John Doe (1 year)", birthday.Title("John Doe", intp(2025), 2026))
	assert.Equal(t, "John Doe (0 years)", birthday.Title("John Doe", intp(2026), 2026))
	assert.Equal(t, "John Doe", birthday.Title("John Doe", intp(2027), 2026), "a birth year after the occurrence: no age")
	assert.Equal(t, "John Doe", birthday.Title("John Doe", nil, 2026))
	assert.Equal(t, "Old (126 years)", birthday.Title("Old", intp(1900), 2026))
	assert.Equal(t, "Unnamed contact", birthday.Title(" ", nil, 2026))
}

func TestBuildEventsWindowAndFeb29(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	rows := []addressbook.DatedContact{
		{ContactDate: addressbook.ContactDate{Kind: addressbook.KindBirthday, Label: addressbook.LabelBirthday, Month: 2, Day: 29, Year: intp(2000)}, ContactUUID: "c1", FormattedName: "Jane"},
		{ContactDate: addressbook.ContactDate{Kind: addressbook.KindAnniversary, Label: "Anniversary", Month: 7, Day: 1}, ContactUUID: "c2", FormattedName: "Never"},
	}
	objs, err := birthday.BuildEvents(rows, addressbook.ReminderSameDay0900, now)
	require.NoError(t, err)
	var got []string
	for _, o := range objs {
		got = append(got, o.StartTime.Format("2006-01-02")+" "+o.Summary)
	}
	assert.Equal(t, []string{"2026-02-28 Jane (26 years)", "2027-02-28 Jane (27 years)", "2028-02-29 Jane (28 years)"}, got,
		"window [2025-06-15, 2028-06-15]; Feb 29 on Feb 28 outside leap years; only birthdays")
	assert.Contains(t, objs[0].ICalData, "TRIGGER:PT9H")
	assert.Contains(t, objs[0].ICalData, "DTSTART;VALUE=DATE:20260228")
	assert.Contains(t, objs[0].ICalData, "TRANSP:TRANSPARENT")
	assert.NotContains(t, objs[0].ICalData, "c1@") // no contact data beyond the name
	assert.Equal(t, "birthday-c1-2026@calcard", objs[0].UID)

	again, err := birthday.BuildEvents(rows, addressbook.ReminderSameDay0900, now.Add(3*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, objs[0].ICalData, again[0].ICalData, "byte-identical rebuild")

	for opt, want := range map[addressbook.ReminderOption]string{
		addressbook.ReminderSameDay0600:   "TRIGGER:PT6H",
		addressbook.ReminderDayBefore0900: "TRIGGER:-PT15H",
	} {
		o, err := birthday.BuildEvents(rows[:1], opt, now)
		require.NoError(t, err)
		assert.Contains(t, o[0].ICalData, want)
	}
	o, err := birthday.BuildEvents(rows[:1], addressbook.ReminderNone, now)
	require.NoError(t, err)
	assert.NotContains(t, o[0].ICalData, "VALARM")

	// A row's own reminder overrides the default.
	own := rows[0]
	own.Reminder = string(addressbook.ReminderDayBefore0900)
	o, err = birthday.BuildEvents([]addressbook.DatedContact{own}, addressbook.ReminderSameDay0900, now)
	require.NoError(t, err)
	assert.Contains(t, o[0].ICalData, "TRIGGER:-PT15H")
}

// Both ends of the window count: a birthday that is today has four events, one
// that was yesterday or is tomorrow three (#254: one year back, two ahead).
func TestBuildEventsWindowEndsAreInclusive(t *testing.T) {
	now := time.Date(2026, 6, 15, 23, 59, 0, 0, time.UTC)
	years := func(month, day int) []int {
		objs, err := birthday.BuildEvents([]addressbook.DatedContact{{ContactUUID: "c1", FormattedName: "Jane",
			ContactDate: addressbook.ContactDate{Kind: addressbook.KindBirthday, Label: addressbook.LabelBirthday, Month: month, Day: day}}},
			addressbook.ReminderNone, now)
		require.NoError(t, err)
		out := []int{}
		for _, o := range objs {
			out = append(out, o.StartTime.Year())
		}
		return out
	}
	assert.Equal(t, []int{2025, 2026, 2027, 2028}, years(6, 15), "today")
	assert.Equal(t, []int{2026, 2027, 2028}, years(6, 14), "yesterday")
	assert.Equal(t, []int{2025, 2026, 2027}, years(6, 16), "tomorrow")
}

// On a leap day both ends of the window are Feb 28, not Mar 1 (#285).
func TestBuildEventsWindowOnLeapDay(t *testing.T) {
	now := time.Date(2028, 2, 29, 12, 0, 0, 0, time.UTC)
	days := func(month, day int) []string {
		objs, err := birthday.BuildEvents([]addressbook.DatedContact{{ContactUUID: "c1", FormattedName: "Jane",
			ContactDate: addressbook.ContactDate{Kind: addressbook.KindBirthday, Label: addressbook.LabelBirthday, Month: month, Day: day}}},
			addressbook.ReminderNone, now)
		require.NoError(t, err)
		out := []string{}
		for _, o := range objs {
			out = append(out, o.StartTime.Format("2006-01-02"))
		}
		return out
	}
	assert.Equal(t, []string{"2027-02-28", "2028-02-28", "2029-02-28", "2030-02-28"}, days(2, 28))
	assert.Equal(t, []string{"2027-02-28", "2028-02-29", "2029-02-28", "2030-02-28"}, days(2, 29))
	assert.Equal(t, []string{"2027-03-01", "2028-03-01", "2029-03-01"}, days(3, 1), "the window ends on 2030-02-28")
}

type fixture struct {
	t        *testing.T
	db       *gorm.DB
	books    *repository.AddressBookRepository
	cals     *repository.CalendarRepository
	prefs    user.UserPreferenceRepository
	dates    *repository.ContactDateRepository
	now      time.Time
	service  *birthday.Service
	ctx      context.Context
	contacts map[string]*addressbook.AddressObject
}

func newFixture(t *testing.T) *fixture {
	dsn := filepath.Join(t.TempDir(), "b.db") + "?_foreign_keys=on"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(database.Models()...))
	f := &fixture{
		t: t, db: db, ctx: context.Background(),
		books: repository.NewAddressBookRepository(db).(*repository.AddressBookRepository),
		cals:  repository.NewCalendarRepository(db),
		prefs: repository.NewUserPreferenceRepository(db),
		dates: repository.NewContactDateRepository(db),
		now:   time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC),
	}
	f.service = birthday.NewService(f.books, f.cals, f.cals, f.dates, f.prefs, func() time.Time { return f.now })
	f.books.SetBirthdaySync(f.service)
	f.contacts = map[string]*addressbook.AddressObject{}
	return f
}

func (f *fixture) user(name string) uint {
	u := user.User{UUID: uuid.NewString(), Email: name + "@x.test", Username: name, PasswordHash: "x", DisplayName: name}
	require.NoError(f.t, f.db.Create(&u).Error)
	return u.ID
}

func (f *fixture) book(owner uint) *addressbook.AddressBook {
	ab := &addressbook.AddressBook{UUID: uuid.NewString(), UserID: owner, Path: uuid.NewString(), Name: "book"}
	require.NoError(f.t, f.books.Create(f.ctx, ab))
	return ab
}

func (f *fixture) contact(bookID uint, name, bday string) *addressbook.AddressObject {
	data := "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:" + name + "\r\nFN:" + name + "\r\n"
	if bday != "" {
		data += "BDAY" + bday + "\r\n"
	}
	data += "END:VCARD\r\n"
	obj := &addressbook.AddressObject{UUID: uuid.NewString(), AddressBookID: bookID, Path: name + ".vcf", UID: name,
		ETag: "e", VCardVersion: "3.0", VCardData: data, FormattedName: name}
	require.NoError(f.t, f.books.CreateObject(f.ctx, obj))
	f.contacts[name] = obj
	return obj
}

// events returns "date title" of every event in the user's birthday calendar.
func (f *fixture) events(userID uint) []string {
	cal, err := f.cals.GetGeneratedCalendar(f.ctx, userID)
	require.NoError(f.t, err)
	objs, err := f.cals.GetCalendarObjects(f.ctx, cal.ID)
	require.NoError(f.t, err)
	out := []string{}
	for _, o := range objs {
		out = append(out, o.StartTime.Format("2006-01-02")+" "+o.Summary)
	}
	sort.Strings(out)
	return out
}

func (f *fixture) calendar(userID uint) *calendar.Calendar {
	cal, err := f.cals.GetGeneratedCalendar(f.ctx, userID)
	require.NoError(f.t, err)
	return cal
}

func TestServiceGeneratesAndKeepsCalendarsCurrent(t *testing.T) {
	f := newFixture(t)
	alice, bob := f.user("alice"), f.user("bob")
	aliceBook, bobBook := f.book(alice), f.book(bob)
	require.NoError(t, f.db.Create(&sharing.AddressBookShare{UUID: uuid.NewString(), AddressBookID: bobBook.ID,
		SharedWithID: alice, Permission: "read"}).Error)

	f.contact(aliceBook.ID, "John", ":1994-03-12")
	f.contact(aliceBook.ID, "NoYear", ";X-APPLE-OMIT-YEAR=1604:1604-05-01")
	f.contact(aliceBook.ID, "Plain", "")
	f.contact(bobBook.ID, "Jane", ":2000-02-29")

	cal := f.calendar(alice)
	assert.Equal(t, birthday.CalendarName, cal.Name)
	assert.Equal(t, birthday.DefaultColor, cal.Color)
	assert.True(t, cal.Generated)
	assert.False(t, cal.Subscribed)
	assert.Equal(t, calendar.PermissionRead, calendar.EffectivePermission(cal, calendar.PermissionOwner))

	want := []string{
		"2026-02-28 Jane (26 years)", "2026-03-12 John (32 years)", "2027-02-28 Jane (27 years)", "2027-03-12 John (33 years)",
		"2028-02-29 Jane (28 years)", "2028-03-12 John (34 years)",
		"2026-05-01 NoYear", "2027-05-01 NoYear", "2028-05-01 NoYear",
	}
	sort.Strings(want)
	assert.Equal(t, want, f.events(alice), "own and shared books, contact writes regenerate")
	assert.Equal(t, []string{"2026-02-28 Jane (26 years)", "2027-02-28 Jane (27 years)", "2028-02-29 Jane (28 years)"}, f.events(bob))

	// A rebuild with no input change changes nothing: same objects, same ctag.
	before := f.calendar(alice)
	objsBefore, err := f.cals.GetCalendarObjects(f.ctx, before.ID)
	require.NoError(t, err)
	require.NoError(t, f.service.Regenerate(f.ctx, alice))
	after := f.calendar(alice)
	assert.Equal(t, before.CTag, after.CTag)
	assert.Equal(t, before.SyncToken, after.SyncToken)
	objsAfter, err := f.cals.GetCalendarObjects(f.ctx, before.ID)
	require.NoError(t, err)
	require.Len(t, objsAfter, len(objsBefore))
	for i := range objsBefore {
		assert.Equal(t, objsBefore[i].UID, objsAfter[i].UID)
		assert.Equal(t, objsBefore[i].ETag, objsAfter[i].ETag)
	}

	// The reminder preference: "none" removes the VALARMs, and the ctag moves.
	require.NoError(t, f.prefs.Upsert(f.ctx, &user.UserPreference{UserID: alice, Key: user.PrefBirthdayReminder, Value: "none"}))
	require.NoError(t, f.service.Regenerate(f.ctx, alice))
	assert.NotEqual(t, before.CTag, f.calendar(alice).CTag)
	objs, err := f.cals.GetCalendarObjects(f.ctx, before.ID)
	require.NoError(t, err)
	for _, o := range objs {
		assert.NotContains(t, o.ICalData, "VALARM")
	}

	// The window moves: a year later the 2026 events are gone.
	f.now = f.now.AddDate(1, 0, 0)
	require.NoError(t, f.service.Regenerate(f.ctx, alice))
	for _, e := range f.events(alice) {
		assert.False(t, strings.HasPrefix(e, "2026-"), e)
	}
	f.now = f.now.AddDate(-1, 0, 0)
	require.NoError(t, f.service.Regenerate(f.ctx, alice))

	// Renaming and removing the birthday follow through the repository hook.
	john := f.contacts["John"]
	john.VCardData = strings.Replace(john.VCardData, "FN:John", "FN:Johnny", 1)
	john.FormattedName = "Johnny"
	require.NoError(t, f.books.UpdateObject(f.ctx, john))
	assert.Contains(t, f.events(alice), "2026-03-12 Johnny (32 years)")
	require.NoError(t, f.books.DeleteObjectByUUID(f.ctx, john.UUID))
	for _, e := range f.events(alice) {
		assert.NotContains(t, e, "John")
	}

	// The reader-side toggle hides bob's book from alice only.
	require.ErrorIs(t, f.service.SetBookShown(f.ctx, alice, aliceBook.UUID, false), birthday.ErrOwnBook)
	require.ErrorIs(t, f.service.SetBookShown(f.ctx, alice, uuid.NewString(), false), birthday.ErrBookNotFound)
	require.NoError(t, f.service.SetBookShown(f.ctx, alice, bobBook.UUID, false))
	for _, e := range f.events(alice) {
		assert.NotContains(t, e, "Jane")
	}
	assert.Len(t, f.events(bob), 3, "the owner keeps them")
	require.NoError(t, f.service.SetBookShown(f.ctx, alice, bobBook.UUID, true))
	assert.Contains(t, f.events(alice), "2027-02-28 Jane (27 years)")

	// A revoked share: the next rebuild drops the book.
	require.NoError(t, f.db.Unscoped().Where("address_book_id = ?", bobBook.ID).Delete(&sharing.AddressBookShare{}).Error)
	f.service.UsersChanged(f.ctx, alice)
	for _, e := range f.events(alice) {
		assert.NotContains(t, e, "Jane")
	}

	// One calendar per user, however often it is ensured.
	for range 3 {
		_, err := f.service.EnsureCalendar(f.ctx, alice)
		require.NoError(t, err)
	}
	var n int64
	require.NoError(t, f.db.Model(&calendar.Calendar{}).Where("user_id = ? AND generated = ?", alice, true).Count(&n).Error)
	assert.EqualValues(t, 1, n)
}

// failingDates fails the birthday query for one user.
type failingDates struct {
	*repository.ContactDateRepository
	failFor uint
}

func (d failingDates) ListBirthdaysForUser(ctx context.Context, userID uint, contactUUID string) ([]addressbook.DatedContact, error) {
	if userID == d.failFor {
		return nil, errors.New("boom")
	}
	return d.ContactDateRepository.ListBirthdaysForUser(ctx, userID, contactUUID)
}

func TestRegenerateAllContinuesAfterAFailure(t *testing.T) {
	f := newFixture(t)
	a, b := f.user("a"), f.user("b")
	// Written without the repository's hook: only RegenerateAll can bring Zed
	// into b's calendar.
	f.books.SetBirthdaySync(nil)
	f.contact(f.book(b).ID, "Zed", ":1990-07-01")
	_, err := f.cals.GetGeneratedCalendar(f.ctx, b)
	require.ErrorIs(t, err, calendar.ErrNotFound, "b has no birthday calendar before the run")
	svc := birthday.NewService(f.books, f.cals, f.cals, failingDates{f.dates, a}, f.prefs, func() time.Time { return f.now })

	failed, err := svc.RegenerateAll(f.ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, failed, "user a failed and was logged")
	assert.Equal(t, []string{"2025-07-01 Zed (35 years)", "2026-07-01 Zed (36 years)", "2027-07-01 Zed (37 years)"},
		f.events(b), "user b was regenerated after a's failure")
}

// One reader's failure does not keep a contact change from the others: the
// failing user comes first (the owner), the reader after it.
func TestContactChangedContinuesAfterAFailure(t *testing.T) {
	f := newFixture(t)
	owner, reader := f.user("owner"), f.user("reader")
	book := f.book(owner)
	require.NoError(t, f.db.Create(&sharing.AddressBookShare{UUID: uuid.NewString(), AddressBookID: book.ID,
		SharedWithID: reader, Permission: "read"}).Error)
	f.books.SetBirthdaySync(birthday.NewService(f.books, f.cals, f.cals, failingDates{f.dates, owner}, f.prefs,
		func() time.Time { return f.now }))

	f.contact(book.ID, "Zed", ":1990-07-01")
	assert.Len(t, f.events(reader), 3, "the reader's calendar has the birthday")
	assert.Empty(t, f.events(owner), "the owner's rebuild failed; the contact is stored all the same")
}

// Run rebuilds at boot, before the first tick (#254): a server that restarts
// more often than once a day still moves the window.
func TestJobRebuildsAtStart(t *testing.T) {
	f := newFixture(t)
	alice := f.user("alice")
	f.books.SetBirthdaySync(nil) // only the job can fill the calendar
	f.contact(f.book(alice).ID, "Zed", ":1990-07-01")

	ctx, cancel := context.WithCancel(f.ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		birthday.NewJob(f.service, time.Hour).Run(ctx)
	}()
	assert.Eventually(t, func() bool {
		cal, err := f.cals.GetGeneratedCalendar(f.ctx, alice)
		if err != nil {
			return false
		}
		objs, err := f.cals.GetCalendarObjects(f.ctx, cal.ID)
		return err == nil && len(objs) == 3
	}, 10*time.Second, 10*time.Millisecond, "filled long before the first tick")
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return after its context was cancelled")
	}
}
