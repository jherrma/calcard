package database

import (
	"context"
	"database/sql"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jherrma/caldav-server/internal/adapter/repository"
	"github.com/jherrma/caldav-server/internal/config"
	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/jherrma/caldav-server/internal/domain/user"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// TestSQLiteReadThenWriteTransaction is the regression test for #291: a
// transaction that reads before it writes must survive another connection
// writing in between. With SQLite's default deferred BEGIN the read pins a
// snapshot, the other write makes it stale, and the transaction's first write
// fails at once with SQLITE_BUSY_SNAPSHOT ("database is locked"), which the
// busy timeout does not cover. DeleteObjectByUUID is such a transaction.
//
// The other write is started from a query callback, right after the
// transaction's first read, so the bad interleaving happens on every run.
func TestSQLiteReadThenWriteTransaction(t *testing.T) {
	dbi, err := NewSQLite(&config.Config{
		DataDir:  t.TempDir(),
		Database: config.DatabaseConfig{Driver: "sqlite"},
	})
	require.NoError(t, err)
	defer dbi.Close()
	require.NoError(t, dbi.Migrate(Models()...))
	db := dbi.DB()
	ctx := context.Background()

	u := &user.User{UUID: "u", Email: "u@example.test", Username: "u", PasswordHash: "x", IsActive: true}
	require.NoError(t, db.Create(u).Error)
	repo := repository.NewAddressBookRepository(db)
	book := &addressbook.AddressBook{UUID: "b", UserID: u.ID, Name: "Book", Path: "book"}
	require.NoError(t, repo.Create(ctx, book))
	require.NoError(t, repo.CreateObject(ctx, &addressbook.AddressObject{
		UUID: "c", AddressBookID: book.ID, Path: "c", UID: "c", ETag: "e", FormattedName: "C",
		VCardData: "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:c\r\nFN:C\r\nEND:VCARD\r\n",
	}))

	sqlDB, err := db.DB()
	require.NoError(t, err)
	var started atomic.Bool
	otherWrite := make(chan error, 1)
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:write_in_between", func(q *gorm.DB) {
		if _, inTx := q.Statement.ConnPool.(*sql.Tx); !inTx || !started.CompareAndSwap(false, true) {
			return
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, err := sqlDB.ExecContext(ctx, "UPDATE users SET display_name = 'other' WHERE id = ?", u.ID)
			otherWrite <- err
		}()
		// Deferred: the write commits here. Immediate: it waits for this
		// transaction, so go on without it.
		select {
		case <-done:
		case <-time.After(300 * time.Millisecond):
		}
	}))

	require.NoError(t, repo.DeleteObjectByUUID(ctx, "c"))
	require.True(t, started.Load(), "the transaction no longer reads first: this test needs another one that does")
	require.NoError(t, <-otherWrite, "the other writer waits for its turn")
	left, err := repo.GetObjectByUUID(ctx, "c")
	require.NoError(t, err)
	require.Nil(t, left)
}
