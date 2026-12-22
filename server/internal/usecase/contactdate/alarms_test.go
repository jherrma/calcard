package contactdate_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jherrma/caldav-server/internal/adapter/repository"
	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/jherrma/caldav-server/internal/domain/calendar"
	"github.com/jherrma/caldav-server/internal/domain/user"
	"github.com/jherrma/caldav-server/internal/infrastructure/database"
	addressbookuc "github.com/jherrma/caldav-server/internal/usecase/addressbook"
	alarmuc "github.com/jherrma/caldav-server/internal/usecase/alarm"
	"github.com/jherrma/caldav-server/internal/usecase/contactdate"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// TestContactDateAlarms (#254): the reminders of contact dates other than
// birthdays, from the user's default (contact_date_reminder) unless the date
// has its own, at the date's midnight in the user's zone plus the offset.
func TestContactDateAlarms(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "a.db") + "?_foreign_keys=on"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(database.Models()...))
	ctx := context.Background()
	books := repository.NewAddressBookRepository(db)
	prefs := repository.NewUserPreferenceRepository(db)

	u := user.User{UUID: uuid.NewString(), Email: "a@x.test", Username: "a", PasswordHash: "x", DisplayName: "A"}
	require.NoError(t, db.Create(&u).Error)
	ab := &addressbook.AddressBook{UUID: uuid.NewString(), UserID: u.ID, Path: "p", Name: "B"}
	require.NoError(t, books.Create(ctx, ab))
	add := func(name, lines string) string {
		id := uuid.NewString()
		data := "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:" + id + "\r\nFN:" + name + "\r\n" + lines + "END:VCARD\r\n"
		require.NoError(t, books.CreateObject(ctx, &addressbook.AddressObject{UUID: id, AddressBookID: ab.ID,
			Path: id + ".vcf", UID: id, ETag: "e", VCardVersion: "3.0", VCardData: data, FormattedName: name}))
		return id
	}
	john := add("John", "BDAY:1990-06-16\r\nitem1.X-ABDATE:2010-06-16\r\nitem1.X-ABLabel:Wedding anniversary\r\n")
	add("Quiet", "item1.X-ABDATE;X-CALCARD-REMINDER=none:2011-06-16\r\nitem1.X-ABLabel:Other day\r\n")
	add("Early", "item1.X-ABDATE;X-CALCARD-REMINDER=day_before_0900:2012-06-17\r\nitem1.X-ABLabel:Jubilee\r\n")

	berlin, _ := time.LoadLocation("Europe/Berlin")
	src := contactdate.NewAlarmSource(addressbookuc.NewListUseCase(books, repository.NewAddressBookShareRepository(db)),
		repository.NewContactDateRepository(db), prefs, fixedZone{berlin})

	from := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	until := from.Add(7 * 24 * time.Hour)
	got, err := src.ContactDateAlarms(ctx, u.ID, from, until)
	require.NoError(t, err)
	byLabel := map[string]time.Time{}
	for _, a := range got {
		byLabel[a.ContactDate.Label] = a.TriggerAt
		assert.Equal(t, calendar.AlarmKey(a.UID, "", a.TriggerAt), a.Key)
	}
	assert.Len(t, got, 2, "no birthday (it is in the calendar), no 'none' date: %v", byLabel)
	// 09:00 Berlin (UTC+2 in June) on Jun 16.
	assert.Equal(t, time.Date(2026, 6, 16, 7, 0, 0, 0, time.UTC), byLabel["Wedding anniversary"])
	// The day before at 09:00: Jun 16, 09:00 Berlin, for Jun 17.
	assert.Equal(t, time.Date(2026, 6, 16, 7, 0, 0, 0, time.UTC), byLabel["Jubilee"])
	// labelled picks the one alarm of the date with that label.
	labelled := func(alarms []alarmuc.Upcoming, label string) alarmuc.Upcoming {
		t.Helper()
		var found []alarmuc.Upcoming
		for _, a := range alarms {
			if a.ContactDate.Label == label {
				found = append(found, a)
			}
		}
		require.Len(t, found, 1, "alarms of %q", label)
		return found[0]
	}
	wedding := labelled(got, "Wedding anniversary")
	assert.Equal(t, john, wedding.ContactDate.ContactUUID)
	assert.Equal(t, "2026-06-16", wedding.ContactDate.Date)
	assert.Equal(t, ab.UUID, wedding.ContactDate.AddressBookUUID)

	// The default comes from contact_date_reminder.
	require.NoError(t, prefs.Upsert(ctx, &user.UserPreference{UserID: u.ID, Key: user.PrefContactDateReminder, Value: "same_day_0600"}))
	got, err = src.ContactDateAlarms(ctx, u.ID, from, until)
	require.NoError(t, err)
	assert.Equal(t, time.Date(2026, 6, 16, 4, 0, 0, 0, time.UTC), labelled(got, "Wedding anniversary").TriggerAt)
	assert.Equal(t, time.Date(2026, 6, 16, 7, 0, 0, 0, time.UTC), labelled(got, "Jubilee").TriggerAt, "its own reminder stays")
	require.NoError(t, prefs.Upsert(ctx, &user.UserPreference{UserID: u.ID, Key: user.PrefContactDateReminder, Value: "none"}))
	got, err = src.ContactDateAlarms(ctx, u.ID, from, until)
	require.NoError(t, err)
	require.Len(t, got, 1, "only the date with its own reminder is left")
	assert.Equal(t, "Jubilee", got[0].ContactDate.Label)

	// Outside the window: nothing.
	got, err = src.ContactDateAlarms(ctx, u.ID, from.AddDate(0, 1, 0), until.AddDate(0, 1, 0))
	require.NoError(t, err)
	assert.Empty(t, got)

	// A day_before_0900 reminder fires inside the window although its date is
	// the day after `until` (here in the next month).
	add("Edge", "item1.X-ABDATE;X-CALCARD-REMINDER=day_before_0900:2012-10-01\r\nitem1.X-ABLabel:Edge day\r\n"+
		"item2.X-ABDATE;X-CALCARD-REMINDER=same_day_0900:2012-09-30\r\nitem2.X-ABLabel:Birthday\r\n")
	edgeUntil := time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC)
	got, err = src.ContactDateAlarms(ctx, u.ID, edgeUntil.Add(-24*time.Hour), edgeUntil)
	require.NoError(t, err)
	edge := labelled(got, "Edge day")
	assert.Equal(t, time.Date(2026, 9, 30, 7, 0, 0, 0, time.UTC), edge.TriggerAt)
	assert.Equal(t, "2026-10-01", edge.ContactDate.Date)
	assert.Equal(t, "2026-09-30", labelled(got, "Birthday").ContactDate.Date,
		"only a BDAY has its reminder in the birthday calendar, not a date labelled so")

	// Two dates with the same label and date on one contact are two alarms
	// with distinct keys, and the keys survive a regeneration of the rows.
	twin := add("Twin", "item1.X-ABDATE;X-CALCARD-REMINDER=same_day_0900:2013-06-18\r\nitem1.X-ABLabel:Party\r\n"+
		"item2.X-ABDATE;X-CALCARD-REMINDER=same_day_0900:2013-06-18\r\nitem2.X-ABLabel:Party\r\n")
	partyKeys := func() []string {
		got, err := src.ContactDateAlarms(ctx, u.ID, from, until)
		require.NoError(t, err)
		var keys []string
		for _, a := range got {
			if a.ContactDate.ContactUUID == twin {
				keys = append(keys, a.Key)
			}
		}
		return keys
	}
	keys := partyKeys()
	require.Len(t, keys, 2)
	assert.NotEqual(t, keys[0], keys[1])
	obj, err := books.GetObjectByUUID(ctx, twin)
	require.NoError(t, err)
	obj.VCardData = "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:" + twin + "\r\nFN:Twin\r\nNOTE:x\r\n" +
		"item1.X-ABDATE;X-CALCARD-REMINDER=same_day_0900:2013-06-18\r\nitem1.X-ABLabel:Party\r\n" +
		"item2.X-ABDATE;X-CALCARD-REMINDER=same_day_0900:2013-06-18\r\nitem2.X-ABLabel:Party\r\n" +
		"ANNIVERSARY:2000-01-01\r\nEND:VCARD\r\n"
	require.NoError(t, books.UpdateObject(ctx, obj))
	assert.Equal(t, keys, partyKeys(), "the keys are stable when the rows are written again")
}
