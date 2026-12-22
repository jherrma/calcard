package sharing

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jherrma/caldav-server/internal/domain/calendar"
	"github.com/jherrma/caldav-server/internal/domain/sharing"
	"github.com/jherrma/caldav-server/internal/domain/user"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
)

// Mocks
type mockShareRepo struct {
	mock.Mock
}

func (m *mockShareRepo) Create(ctx context.Context, share *sharing.CalendarShare) error {
	args := m.Called(ctx, share)
	return args.Error(0)
}
func (m *mockShareRepo) GetByUUID(ctx context.Context, uuid string) (*sharing.CalendarShare, error) {
	args := m.Called(ctx, uuid)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*sharing.CalendarShare), args.Error(1)
}
func (m *mockShareRepo) ListByCalendarID(ctx context.Context, calendarID uint) ([]sharing.CalendarShare, error) {
	args := m.Called(ctx, calendarID)
	return args.Get(0).([]sharing.CalendarShare), args.Error(1)
}
func (m *mockShareRepo) FindCalendarsSharedWithUser(ctx context.Context, userID uint) ([]sharing.CalendarShare, error) {
	args := m.Called(ctx, userID)
	return args.Get(0).([]sharing.CalendarShare), args.Error(1)
}
func (m *mockShareRepo) Update(ctx context.Context, share *sharing.CalendarShare) error {
	args := m.Called(ctx, share)
	return args.Error(0)
}
func (m *mockShareRepo) Revoke(ctx context.Context, id uint) error {
	args := m.Called(ctx, id)
	return args.Error(0)
}
func (m *mockShareRepo) GetByCalendarAndUser(ctx context.Context, calendarID, userID uint) (*sharing.CalendarShare, error) {
	args := m.Called(ctx, calendarID, userID)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*sharing.CalendarShare), args.Error(1)
}

type mockCalendarRepo struct {
	mock.Mock
}

// Implement minimal interface for tests
func (m *mockCalendarRepo) GetByID(ctx context.Context, id uint) (*calendar.Calendar, error) {
	args := m.Called(ctx, id)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*calendar.Calendar), args.Error(1)
}

// Add other required methods as mocks returning defaults/panics if strictly needed by interface but not used in test
func (m *mockCalendarRepo) Create(ctx context.Context, c *calendar.Calendar) error { return nil }
func (m *mockCalendarRepo) GetByUUID(ctx context.Context, u string) (*calendar.Calendar, error) {
	return nil, nil
}
func (m *mockCalendarRepo) ListByUserID(ctx context.Context, id uint) ([]*calendar.Calendar, error) {
	return nil, nil
}
func (m *mockCalendarRepo) Update(ctx context.Context, c *calendar.Calendar) error { return nil }
func (m *mockCalendarRepo) UpdateMetadata(ctx context.Context, c *calendar.Calendar) error {
	return nil
}
func (m *mockCalendarRepo) UpdateSupportedComponents(ctx context.Context, id uint, set string) error {
	return nil
}
func (m *mockCalendarRepo) Delete(ctx context.Context, id uint) error                 { return nil }
func (m *mockCalendarRepo) CountByUserID(ctx context.Context, id uint) (int64, error) { return 0, nil }
func (m *mockCalendarRepo) GetEventCount(ctx context.Context, id uint) (int64, error) { return 0, nil }
func (m *mockCalendarRepo) GetCalendarObjects(ctx context.Context, id uint) ([]*calendar.CalendarObject, error) {
	return nil, nil
}
func (m *mockCalendarRepo) GetByPath(ctx context.Context, uid uint, p string) (*calendar.Calendar, error) {
	return nil, nil
}
func (m *mockCalendarRepo) GetCalendarObjectByPath(ctx context.Context, cid uint, p string) (*calendar.CalendarObject, error) {
	return nil, nil
}
func (m *mockCalendarRepo) CreateCalendarObject(ctx context.Context, obj *calendar.CalendarObject) error {
	return nil
}
func (m *mockCalendarRepo) UpdateCalendarObject(ctx context.Context, obj *calendar.CalendarObject) error {
	return nil
}
func (m *mockCalendarRepo) UpdateCalendarObjectIfETag(ctx context.Context, obj *calendar.CalendarObject, loadedETag string) error {
	return nil
}
func (m *mockCalendarRepo) MoveCalendarObject(ctx context.Context, obj *calendar.CalendarObject, sourceCalendarID uint) error {
	return nil
}
func (m *mockCalendarRepo) DeleteCalendarObject(ctx context.Context, obj *calendar.CalendarObject) error {
	return nil
}
func (m *mockCalendarRepo) HardDeleteCalendarObject(ctx context.Context, obj *calendar.CalendarObject) error {
	return nil
}
func (m *mockCalendarRepo) GetChangesSinceToken(ctx context.Context, cid uint, t string) ([]*calendar.SyncChangeLog, error) {
	return nil, nil
}
func (m *mockCalendarRepo) RecordChange(ctx context.Context, cid uint, path, uid, changeType string) error {
	return nil
}
func (m *mockCalendarRepo) ListEvents(ctx context.Context, cid uint, s, e time.Time) ([]*calendar.CalendarObject, error) {
	return nil, nil
}
func (m *mockCalendarRepo) ListAlarmCandidates(context.Context, []uint, time.Time, time.Time) ([]*calendar.CalendarObject, error) {
	return nil, nil
}

func (m *mockCalendarRepo) ListTasks(ctx context.Context, q calendar.TaskQuery) ([]*calendar.CalendarObject, int64, error) {
	return nil, 0, nil
}
func (m *mockCalendarRepo) ListReadableCalendarIDs(ctx context.Context, userID uint) ([]calendar.ReadableCalendar, error) {
	return nil, nil
}
func (m *mockCalendarRepo) CountTasks(ctx context.Context, calendarIDs []uint, asOf time.Time) (calendar.TaskCounts, error) {
	return calendar.TaskCounts{}, nil
}
func (m *mockCalendarRepo) SearchEvents(ctx context.Context, q calendar.EventSearchQuery) ([]*calendar.CalendarObject, error) {
	return nil, nil
}
func (m *mockCalendarRepo) GetCalendarObjectByUUID(ctx context.Context, u string) (*calendar.CalendarObject, error) {
	return nil, nil
}
func (m *mockCalendarRepo) GetCalendarObjectByUID(ctx context.Context, cid uint, u string) (*calendar.CalendarObject, error) {
	return nil, nil
}
func (m *mockCalendarRepo) GetUserPermission(ctx context.Context, cid, uid uint) (calendar.CalendarPermission, error) {
	return 0, nil
}
func (m *mockCalendarRepo) FindByPublicToken(ctx context.Context, token string) (*calendar.Calendar, error) {
	return nil, nil
}
func (m *mockCalendarRepo) ReplaceFeedObjects(ctx context.Context, calendarID uint, objects []*calendar.CalendarObject) (calendar.FeedSyncStats, error) {
	return calendar.FeedSyncStats{}, nil
}

type mockUserRepo struct {
	mock.Mock
}

func (m *mockUserRepo) GetByEmail(ctx context.Context, email string) (*user.User, error) {
	args := m.Called(ctx, email)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*user.User), args.Error(1)
}
func (m *mockUserRepo) GetByUsername(ctx context.Context, username string) (*user.User, error) {
	args := m.Called(ctx, username)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*user.User), args.Error(1)
}

// Stub others
func (m *mockUserRepo) Create(ctx context.Context, u *user.User) error              { return nil }
func (m *mockUserRepo) GetByID(ctx context.Context, id uint) (*user.User, error)    { return nil, nil }
func (m *mockUserRepo) GetByUUID(ctx context.Context, u string) (*user.User, error) { return nil, nil }
func (m *mockUserRepo) Update(ctx context.Context, u *user.User) error              { return nil }
func (m *mockUserRepo) InvalidateAccessTokens(ctx context.Context, id uint, at time.Time) error {
	return nil
}
func (m *mockUserRepo) CompletePasswordReset(ctx context.Context, u *user.User, at time.Time) error {
	return nil
}
func (m *mockUserRepo) Delete(ctx context.Context, id uint) error { return nil }
func (m *mockUserRepo) CreateVerification(ctx context.Context, v *user.EmailVerification) error {
	return nil
}
func (m *mockUserRepo) GetVerification(ctx context.Context, token string) (*user.EmailVerification, error) {
	return nil, nil
}
func (m *mockUserRepo) DeleteVerification(ctx context.Context, token string) error { return nil }
func (m *mockUserRepo) GetByOAuth(ctx context.Context, provider, providerID string) (*user.User, error) {
	return nil, nil
}
func (m *mockUserRepo) GetVerificationByToken(ctx context.Context, token string) (*user.EmailVerification, error) {
	return nil, nil
}
func (m *mockUserRepo) Count(ctx context.Context) (int64, error) {
	args := m.Called(ctx)
	return args.Get(0).(int64), args.Error(1)
}

func TestCreateCalendarShare(t *testing.T) {
	shareRepo := new(mockShareRepo)
	calendarRepo := new(mockCalendarRepo)
	userRepo := new(mockUserRepo)

	uc := NewCreateCalendarShareUseCase(shareRepo, calendarRepo, userRepo)
	t.Cleanup(func() {
		// Every expectation set below must have been used (#277, finding 5).
		shareRepo.AssertExpectations(t)
		calendarRepo.AssertExpectations(t)
		userRepo.AssertExpectations(t)
	})

	ctx := context.Background()
	ownerID := uint(1)
	targetID := uint(2)
	calID := uint(10)

	cal := &calendar.Calendar{ID: calID, UserID: ownerID, UUID: "cal-uuid"}
	targetUser := &user.User{ID: targetID, Username: "target", Email: "target@example.com", UUID: "user-uuid"}

	input := CreateCalendarShareInput{
		CalendarID:     calID,
		UserIdentifier: "target@example.com",
		Permission:     "read-write",
	}

	t.Run("Success", func(t *testing.T) {
		calendarRepo.On("GetByID", ctx, calID).Return(cal, nil).Once()
		userRepo.On("GetByEmail", ctx, "target@example.com").Return(targetUser, nil).Once()
		shareRepo.On("GetByCalendarAndUser", ctx, calID, targetID).Return(nil, nil).Once()
		var stored *sharing.CalendarShare
		shareRepo.On("Create", ctx, mock.MatchedBy(func(s *sharing.CalendarShare) bool {
			return s.CalendarID == calID && s.SharedWithID == targetID && s.Permission == "read-write" && s.UUID != ""
		})).Run(func(args mock.Arguments) {
			stored = args.Get(1).(*sharing.CalendarShare)
		}).Return(nil).Once()

		output, err := uc.Execute(ctx, ownerID, input)

		assert.NoError(t, err)
		shareRepo.AssertCalled(t, "Create", ctx, mock.Anything)
		if assert.NotNil(t, stored) {
			assert.Equal(t, stored.UUID, output.ID)
		}
		assert.Equal(t, "read-write", output.Permission)
		assert.Equal(t, "target", output.SharedWith.Username)
	})

	t.Run("Not Owner Is Not Found", func(t *testing.T) {
		// Same error as a missing calendar, so it cannot be told apart (F12/F28).
		otherCal := &calendar.Calendar{ID: calID, UserID: 999}
		calendarRepo.On("GetByID", ctx, calID).Return(otherCal, nil).Once()

		_, err := uc.Execute(ctx, ownerID, input)
		assert.ErrorIs(t, err, calendar.ErrNotFound)
	})

	t.Run("Unknown User Is A Rejected Request", func(t *testing.T) {
		calendarRepo.On("GetByID", ctx, calID).Return(cal, nil).Once()
		userRepo.On("GetByEmail", ctx, "nobody").Return(nil, nil).Once()
		userRepo.On("GetByUsername", ctx, "nobody").Return(nil, nil).Once()

		_, err := uc.Execute(ctx, ownerID, CreateCalendarShareInput{
			CalendarID: calID, UserIdentifier: "nobody", Permission: "read",
		})
		assert.ErrorIs(t, err, calendar.ErrInvalidInput)
		assert.EqualError(t, err, "user 'nobody' not found")
	})

	t.Run("User Lookup Failure Is Not 'User Not Found'", func(t *testing.T) {
		calendarRepo.On("GetByID", ctx, calID).Return(cal, nil).Once()
		userRepo.On("GetByEmail", ctx, "broken").Return(nil, errors.New("database is locked")).Once()

		_, err := uc.Execute(ctx, ownerID, CreateCalendarShareInput{
			CalendarID: calID, UserIdentifier: "broken", Permission: "read",
		})
		assert.Error(t, err)
		assert.NotErrorIs(t, err, calendar.ErrInvalidInput)
		assert.NotErrorIs(t, err, calendar.ErrNotFound)
	})
}

func (m *mockCalendarRepo) GetObjectETags(context.Context, uint, []string) (map[string]string, error) {
	return map[string]string{}, nil
}

func (m *mockShareRepo) FindCalendarShareForUser(context.Context, uint, string) (*sharing.CalendarShare, error) {
	return nil, nil
}

func (m *mockCalendarRepo) GetCalendarObjectsMeta(context.Context, uint) ([]*calendar.CalendarObject, error) {
	return nil, nil
}

func (m *mockCalendarRepo) GetCalendarObjectsOverlapping(context.Context, uint, time.Time, time.Time) ([]*calendar.CalendarObject, error) {
	return nil, nil
}

func (m *mockCalendarRepo) PruneChangeLog(context.Context, time.Time) (int64, error) {
	return 0, nil
}

func (m *mockCalendarRepo) ApplyImport(context.Context, uint, []calendar.ImportWrite) error {
	return nil
}

func (m *mockCalendarRepo) GetEventCounts(context.Context, []uint) (map[uint]int64, error) {
	return map[uint]int64{}, nil
}
