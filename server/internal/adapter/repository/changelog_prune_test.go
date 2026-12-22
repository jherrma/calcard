package repository_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jherrma/caldav-server/internal/adapter/repository"
	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/jherrma/caldav-server/internal/domain/calendar"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

var pruneOld = time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)

// calendarLog writes a calendar and n events through the repository and
// returns it with the sync tokens of its change-log rows, oldest first (the
// collection anchor, then one per event).
func calendarLog(t *testing.T, db *gorm.DB, repo *repository.CalendarRepository, name string, n int) (*calendar.Calendar, []string) {
	t.Helper()
	ctx := context.Background()
	cal := &calendar.Calendar{UUID: name, UserID: 1, Path: name, Name: name, Color: "#000000", Timezone: "UTC"}
	require.NoError(t, repo.Create(ctx, cal))
	for i := 0; i < n; i++ {
		o := &calendar.CalendarObject{UUID: fmt.Sprintf("%s-%d", name, i), CalendarID: cal.ID, Path: fmt.Sprintf("%s-%d.ics", name, i), UID: fmt.Sprintf("%s-%d", name, i), ETag: "e", ICalData: perfEvent(i)}
		require.NoError(t, o.PopulateDenormFieldsFromICal())
		require.NoError(t, repo.CreateCalendarObject(ctx, o))
	}
	var tokens []string
	require.NoError(t, db.Model(&calendar.SyncChangeLog{}).Where("calendar_id = ?", cal.ID).Order("id").Pluck("sync_token", &tokens).Error)
	require.Len(t, tokens, n+1)
	return cal, tokens
}

// age moves the change-log rows carrying tokens to pruneOld.
func age(t *testing.T, db *gorm.DB, model interface{}, tokens ...string) {
	t.Helper()
	require.NoError(t, db.Model(model).Where("sync_token IN ?", tokens).Update("created_at", pruneOld).Error)
}

// TestPruneChangeLog (#268, finding 6): rows older than the cutoff go, up to
// but not including the newest old row of each calendar (its token was current
// until a change younger than the cutoff), and never the calendar's
// current-token row; a pruned token is the "not found" a REPORT answers 403
// valid-sync-token, and a surviving token still sees every later change.
func TestPruneChangeLog(t *testing.T) {
	db := perfDB(t)
	ctx := context.Background()
	repo := repository.NewCalendarRepository(db)
	cutoff := pruneOld.Add(24 * time.Hour)

	busy, busyTokens := calendarLog(t, db, repo, "busy", 5) // 6 rows: old 0..3, new 4..5
	age(t, db, &calendar.SyncChangeLog{}, busyTokens[:4]...)
	idle, idleTokens := calendarLog(t, db, repo, "idle", 2) // all old: only the current row stays
	age(t, db, &calendar.SyncChangeLog{}, idleTokens...)
	skew, skewTokens := calendarLog(t, db, repo, "skew", 3) // old, new, old, old(current)
	age(t, db, &calendar.SyncChangeLog{}, skewTokens[0], skewTokens[2], skewTokens[3])
	fresh, freshTokens := calendarLog(t, db, repo, "fresh", 2) // nothing old

	n, err := repo.PruneChangeLog(ctx, cutoff)
	require.NoError(t, err)
	assert.Equal(t, int64(3+2+3), n)

	_, err = repo.GetChangesSinceToken(ctx, busy.ID, busyTokens[2])
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound, "a pruned token is invalid")
	// busyTokens[3] is old, but it was current until busyTokens[4], which is
	// younger than the cutoff: a client that synced just before that change
	// still holds a valid token and gets both later changes.
	changes, err := repo.GetChangesSinceToken(ctx, busy.ID, busyTokens[3])
	require.NoError(t, err, "the newest old row survives")
	require.Len(t, changes, 2)
	assert.Equal(t, busyTokens[4], changes[0].SyncToken)
	assert.Equal(t, busyTokens[5], changes[1].SyncToken)
	changes, err = repo.GetChangesSinceToken(ctx, busy.ID, busyTokens[4])
	require.NoError(t, err)
	require.Len(t, changes, 1)
	assert.Equal(t, busyTokens[5], changes[0].SyncToken)

	changes, err = repo.GetChangesSinceToken(ctx, idle.ID, idleTokens[2])
	require.NoError(t, err, "an idle calendar's current token stays valid however old")
	assert.Empty(t, changes)
	_, err = repo.GetChangesSinceToken(ctx, idle.ID, idleTokens[1])
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)

	_, err = repo.GetChangesSinceToken(ctx, skew.ID, skewTokens[1])
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound, "a newer row before an older one goes too: what survives is a tail")
	_, err = repo.GetChangesSinceToken(ctx, skew.ID, skewTokens[2])
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound, "superseded by the current row, itself older than the cutoff")
	_, err = repo.GetChangesSinceToken(ctx, skew.ID, skewTokens[3])
	assert.NoError(t, err)

	for _, tok := range freshTokens {
		_, err = repo.GetChangesSinceToken(ctx, fresh.ID, tok)
		assert.NoError(t, err)
	}

	n, err = repo.PruneChangeLog(ctx, cutoff)
	require.NoError(t, err)
	assert.Zero(t, n, "idempotent")

	// The address-book log follows the same rule.
	abRepo := repository.NewAddressBookRepository(db)
	ab := &addressbook.AddressBook{UUID: "prune-ab", UserID: 1, Path: "prune-ab", Name: "ab"}
	require.NoError(t, abRepo.Create(ctx, ab))
	for i := 0; i < 3; i++ {
		card := perfCard(i)
		require.NoError(t, abRepo.CreateObject(ctx, &addressbook.AddressObject{UUID: fmt.Sprintf("pab-%d", i), AddressBookID: ab.ID, Path: fmt.Sprintf("p-%d.vcf", i), UID: fmt.Sprintf("p-%d", i), ETag: "e", VCardData: card, VCardVersion: "3.0"}))
	}
	var abTokens []string
	require.NoError(t, db.Model(&addressbook.SyncChangeLog{}).Where("address_book_id = ?", ab.ID).Order("id").Pluck("sync_token", &abTokens).Error)
	age(t, db, &addressbook.SyncChangeLog{}, abTokens[:2]...)
	n, err = abRepo.PruneChangeLog(ctx, cutoff)
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)
	_, err = abRepo.GetChangesSinceToken(ctx, ab.ID, abTokens[0])
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	abChanges, err := abRepo.GetChangesSinceToken(ctx, ab.ID, abTokens[1])
	require.NoError(t, err, "the newest old row survives")
	assert.Len(t, abChanges, 2)
}

// TestPruneChangeLogKeepsTheCurrentTokenRow: the row of the collection's
// current sync token stays even when it is not the newest old row (two
// writers committing out of order leave the token of the earlier row on the
// collection); a client holding that token still gets the later change.
func TestPruneChangeLogKeepsTheCurrentTokenRow(t *testing.T) {
	db := perfDB(t)
	ctx := context.Background()
	repo := repository.NewCalendarRepository(db)
	cal, tokens := calendarLog(t, db, repo, "outoforder", 3)
	age(t, db, &calendar.SyncChangeLog{}, tokens...)
	require.NoError(t, db.Model(&calendar.Calendar{}).Where("id = ?", cal.ID).Update("sync_token", tokens[2]).Error)

	n, err := repo.PruneChangeLog(ctx, pruneOld.Add(24*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, int64(2), n, "all but the current token's row and the newest one")
	changes, err := repo.GetChangesSinceToken(ctx, cal.ID, tokens[2])
	require.NoError(t, err)
	require.Len(t, changes, 1)
	assert.Equal(t, tokens[3], changes[0].SyncToken)
}

// TestDeltaDuringPruneIsRefused: a prune between a delta's token lookup and its
// read of the changes deletes the token's row and changes after it. The delta
// must be the "not found" of an expired token (403 valid-sync-token), not the
// surviving changes only: the client would take the new token and never hear of
// the others.
func TestDeltaDuringPruneIsRefused(t *testing.T) {
	db := perfDB(t)
	ctx := context.Background()
	cutoff := pruneOld.Add(24 * time.Hour)
	// afterTokenLookup runs prune once, right after the first read of logTable.
	afterTokenLookup := func(logTable string, prune func() (int64, error)) (ran func() bool) {
		done := false
		require.NoError(t, db.Callback().Query().After("gorm:query").Register("prune-between:"+logTable, func(tx *gorm.DB) {
			if done || tx.Statement.Table != logTable {
				return
			}
			done = true
			n, err := prune()
			assert.NoError(t, err)
			assert.Equal(t, int64(3), n)
		}))
		return func() bool { return done }
	}

	cals := repository.NewCalendarRepository(db)
	cal, tokens := calendarLog(t, db, cals, "race", 4)
	changes, err := cals.GetChangesSinceToken(ctx, cal.ID, tokens[1])
	require.NoError(t, err)
	require.Len(t, changes, 3)
	age(t, db, &calendar.SyncChangeLog{}, tokens[:4]...)
	ran := afterTokenLookup("sync_change_logs", func() (int64, error) { return cals.PruneChangeLog(ctx, cutoff) })
	changes, err = cals.GetChangesSinceToken(ctx, cal.ID, tokens[1])
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	assert.Empty(t, changes)
	assert.True(t, ran())

	books := repository.NewAddressBookRepository(db)
	ab := &addressbook.AddressBook{UUID: "race-ab", UserID: 1, Path: "race-ab", Name: "ab"}
	require.NoError(t, books.Create(ctx, ab))
	for i := 0; i < 4; i++ {
		require.NoError(t, books.CreateObject(ctx, &addressbook.AddressObject{UUID: fmt.Sprintf("rab-%d", i), AddressBookID: ab.ID, Path: fmt.Sprintf("r-%d.vcf", i), UID: fmt.Sprintf("r-%d", i), ETag: "e", VCardData: perfCard(i), VCardVersion: "3.0"}))
	}
	var abTokens []string
	require.NoError(t, db.Model(&addressbook.SyncChangeLog{}).Where("address_book_id = ?", ab.ID).Order("id").Pluck("sync_token", &abTokens).Error)
	age(t, db, &addressbook.SyncChangeLog{}, abTokens[:4]...)
	ran = afterTokenLookup("addressbook_sync_change_logs", func() (int64, error) { return books.PruneChangeLog(ctx, cutoff) })
	abChanges, err := books.GetChangesSinceToken(ctx, ab.ID, abTokens[1])
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	assert.Empty(t, abChanges)
	assert.True(t, ran())
}
