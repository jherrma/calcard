package server

import (
	"context"
	"testing"
	"time"

	"github.com/jherrma/caldav-server/internal/config"
	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/jherrma/caldav-server/internal/domain/calendar"
	"github.com/jherrma/caldav-server/internal/domain/user"
	"github.com/jherrma/caldav-server/internal/infrastructure/database"
	subscriptionusecase "github.com/jherrma/caldav-server/internal/usecase/subscription"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func newBackgroundTestServer(t *testing.T, alarms config.AlarmConfig, subs config.SubscriptionConfig) *Server {
	t.Helper()
	cfg := &config.Config{
		DataDir:       t.TempDir(),
		Database:      config.DatabaseConfig{Driver: "sqlite", Name: "bg"},
		Alarms:        alarms,
		Subscriptions: subs,
	}
	db, err := database.New(cfg)
	require.NoError(t, err)
	require.NoError(t, db.Migrate(database.Models()...))
	t.Cleanup(func() { _ = db.Close() })
	return New(cfg, db)
}

func TestBackgroundServicesWiring(t *testing.T) {
	on := config.AlarmConfig{CleanupInterval: time.Hour, AckRetention: 720 * time.Hour}

	t.Run("interval set builds the job", func(t *testing.T) {
		s := newBackgroundTestServer(t, on, config.SubscriptionConfig{})
		assert.NotNil(t, s.services.AlarmAckCleanup)
		assert.Nil(t, s.services.SubscriptionWorker)
	})
	t.Run("interval 0 builds no job", func(t *testing.T) {
		a := on
		a.CleanupInterval = 0
		s := newBackgroundTestServer(t, a, config.SubscriptionConfig{})
		assert.Nil(t, s.services.AlarmAckCleanup)
	})
}

// TestSyncLogPruneIsWired (#268): a retention builds the change-log pruning
// job, over the calendars' and the address books' log, and the server runs it,
// also when it is the only job; 0 builds none.
func TestSyncLogPruneIsWired(t *testing.T) {
	build := func(retention time.Duration) (*Server, *gorm.DB) {
		cfg := &config.Config{
			DataDir:  t.TempDir(),
			Database: config.DatabaseConfig{Driver: "sqlite", Name: "bg"},
			Sync:     config.SyncConfig{ChangeLogRetention: retention},
		}
		db, err := database.New(cfg)
		require.NoError(t, err)
		require.NoError(t, db.Migrate(database.Models()...))
		t.Cleanup(func() { _ = db.Close() })
		return New(cfg, db), db.DB()
	}
	off, _ := build(0)
	assert.Nil(t, off.services.SyncLogPrune)

	s, db := build(24 * time.Hour)
	require.NotNil(t, s.services.SyncLogPrune)

	// The job prunes both logs: of two old rows, only the newest stays.
	ctx := context.Background()
	old := time.Now().UTC().Add(-48 * time.Hour)
	owner := &user.User{UUID: "u", Email: "u@example.com", Username: "u", PasswordHash: "x"}
	require.NoError(t, db.Create(owner).Error)
	cal := &calendar.Calendar{UUID: "c", UserID: owner.ID, Path: "c", Name: "c", Color: "#000000", Timezone: "UTC", SyncToken: "new", CTag: "new"}
	require.NoError(t, db.Omit("Owner").Create(cal).Error)
	book := &addressbook.AddressBook{UUID: "b", UserID: owner.ID, Path: "b", Name: "b", SyncToken: "new", CTag: "new"}
	require.NoError(t, db.Omit("User").Create(book).Error)
	for _, token := range []string{"old", "new"} {
		require.NoError(t, db.Create(&calendar.SyncChangeLog{CalendarID: cal.ID, ChangeType: "created", SyncToken: token, CreatedAt: old}).Error)
		require.NoError(t, db.Create(&addressbook.SyncChangeLog{AddressBookID: book.ID, ChangeType: "created", SyncToken: token, CreatedAt: old}).Error)
	}
	s.services.SyncLogPrune.RunOnce(ctx)
	for name, model := range map[string]interface{}{"calendars": &calendar.SyncChangeLog{}, "address books": &addressbook.SyncChangeLog{}} {
		var tokens []string
		require.NoError(t, db.Model(model).Pluck("sync_token", &tokens).Error)
		assert.Equal(t, []string{"new"}, tokens, name)
	}

	// The server starts it, with every other job off.
	require.Nil(t, s.services.AlarmAckCleanup)
	require.Nil(t, s.services.SubscriptionWorker)
	s.services.BirthdayCalendars = nil
	s.startBackground()
	require.NotNil(t, s.bgDone, "the pruning job alone starts the background context")
	stopCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	s.stopBackgroundAndWait(stopCtx)
}

// TestStartBackgroundRunsCleanupWithSubscriptionsOff: the acknowledgement
// cleanup is built over the stored acknowledgements with the configured
// retention, and the server runs it also when it is the only job.
func TestStartBackgroundRunsCleanupWithSubscriptionsOff(t *testing.T) {
	s := newBackgroundTestServer(t,
		config.AlarmConfig{CleanupInterval: time.Hour, AckRetention: 720 * time.Hour},
		config.SubscriptionConfig{Enabled: false})
	require.NotNil(t, s.services.AlarmAckCleanup)

	// The job's own work: only the acknowledgement past the retention goes.
	db := s.db.DB()
	now := time.Now().UTC()
	require.NoError(t, db.Create(&calendar.AlarmAcknowledgement{UserID: 1, AlarmKey: "old", AcknowledgedAt: now.Add(-721 * time.Hour)}).Error)
	require.NoError(t, db.Create(&calendar.AlarmAcknowledgement{UserID: 1, AlarmKey: "recent", AcknowledgedAt: now.Add(-719 * time.Hour)}).Error)
	s.services.AlarmAckCleanup.RunOnce(context.Background())
	var keys []string
	require.NoError(t, db.Model(&calendar.AlarmAcknowledgement{}).Pluck("alarm_key", &keys).Error)
	assert.Equal(t, []string{"recent"}, keys)

	// The server starts it, with every other job off. The birthday calendars
	// (#254) always run, so they have to be taken out.
	require.Nil(t, s.services.SubscriptionWorker)
	require.Nil(t, s.services.SyncLogPrune)
	s.services.BirthdayCalendars = nil
	s.startBackground()
	require.NotNil(t, s.stopBackground, "the cleanup job alone must start the background context")
	require.NotNil(t, s.bgDone)

	select {
	case <-s.bgDone:
		t.Fatal("the job must keep running until stopped")
	case <-time.After(50 * time.Millisecond):
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s.stopBackgroundAndWait(ctx)
	select {
	case <-s.bgDone:
	default:
		t.Fatal("stopBackgroundAndWait returned before the job did")
	}
}

// blockingSubscriptions is a subscription store whose FindDue reports that it
// was called and then blocks, whatever its context says, until released.
type blockingSubscriptions struct {
	calendar.CalendarSubscriptionRepository
	called  chan struct{}
	release chan struct{}
}

func (b *blockingSubscriptions) FindDue(context.Context, time.Time, int) ([]*calendar.CalendarSubscription, error) {
	select {
	case b.called <- struct{}{}:
	default:
	}
	<-b.release
	return nil, nil
}

// TestStartBackgroundWaitsForEveryJob: the subscription worker is started next
// to the other jobs, and shutdown waits for a job that is still busy after the
// others stopped.
func TestStartBackgroundWaitsForEveryJob(t *testing.T) {
	s := newBackgroundTestServer(t,
		config.AlarmConfig{CleanupInterval: time.Hour, AckRetention: 720 * time.Hour},
		config.SubscriptionConfig{Enabled: true, WorkerInterval: time.Hour, MaxPerUser: 20})
	require.NotNil(t, s.services.AlarmAckCleanup)
	require.NotNil(t, s.services.SubscriptionWorker)
	subs := &blockingSubscriptions{called: make(chan struct{}, 1), release: make(chan struct{})}
	s.services.SubscriptionWorker = subscriptionusecase.NewWorker(subs, nil, time.Millisecond, nil)

	s.startBackground()
	require.NotNil(t, s.bgDone)
	select {
	case <-subs.called:
	case <-time.After(5 * time.Second):
		t.Fatal("the subscription worker was not started")
	}

	short, cancelShort := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancelShort()
	s.stopBackgroundAndWait(short)
	require.Error(t, short.Err(), "shutdown waits for the busy worker as long as its context allows")
	select {
	case <-s.bgDone:
		t.Fatal("reported done while the worker was still busy")
	default:
	}

	close(subs.release)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s.stopBackgroundAndWait(ctx)
	select {
	case <-s.bgDone:
	default:
		t.Fatal("shutdown did not wait for the worker")
	}
}

func TestStartBackgroundNothingToStart(t *testing.T) {
	s := newBackgroundTestServer(t,
		config.AlarmConfig{CleanupInterval: 0},
		config.SubscriptionConfig{Enabled: false})
	// The birthday calendars (#254) always run; without them nothing does.
	require.NotNil(t, s.services.BirthdayCalendars)
	s.services.BirthdayCalendars = nil
	s.startBackground()
	assert.Nil(t, s.stopBackground, "no goroutine and no context when every job is off")
	assert.Nil(t, s.bgDone)
	s.stopBackgroundAndWait(context.Background()) // must be a no-op
}

// TestStartBackgroundRunsBirthdayCalendars: the birthday job (#254) runs with
// every optional job off and stops with the server.
func TestStartBackgroundRunsBirthdayCalendars(t *testing.T) {
	s := newBackgroundTestServer(t,
		config.AlarmConfig{CleanupInterval: 0},
		config.SubscriptionConfig{Enabled: false})
	require.Nil(t, s.services.SubscriptionWorker)
	require.Nil(t, s.services.AlarmAckCleanup)
	require.Nil(t, s.services.SyncLogPrune)
	s.startBackground()
	require.NotNil(t, s.bgDone, "the birthday job alone starts the background context")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s.stopBackgroundAndWait(ctx)
	select {
	case <-s.bgDone:
	default:
		t.Fatal("stopBackgroundAndWait returned before the birthday job did")
	}
}
