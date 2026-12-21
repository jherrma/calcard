package user

import (
	"context"
	"testing"
	"time"

	"github.com/jherrma/caldav-server/internal/domain/user"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"golang.org/x/crypto/bcrypt"
)

type mockUserRepo struct {
	mock.Mock
}

func (m *mockUserRepo) Create(ctx context.Context, u *user.User) error {
	args := m.Called(ctx, u)
	return args.Error(0)
}

func (m *mockUserRepo) GetByEmail(ctx context.Context, email string) (*user.User, error) {
	args := m.Called(ctx, email)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*user.User), args.Error(1)
}

func (m *mockUserRepo) GetByUUID(ctx context.Context, uuid string) (*user.User, error) {
	args := m.Called(ctx, uuid)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*user.User), args.Error(1)
}

func (m *mockUserRepo) GetByID(ctx context.Context, id uint) (*user.User, error) {
	args := m.Called(ctx, id)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*user.User), args.Error(1)
}

func (m *mockUserRepo) Update(ctx context.Context, u *user.User) error {
	args := m.Called(ctx, u)
	return args.Error(0)
}

func (m *mockUserRepo) InvalidateAccessTokens(ctx context.Context, userID uint, at time.Time) error {
	args := m.Called(ctx, userID, at)
	return args.Error(0)
}

func (m *mockUserRepo) CompletePasswordReset(ctx context.Context, u *user.User, at time.Time) error {
	args := m.Called(ctx, u, at)
	return args.Error(0)
}

func (m *mockUserRepo) Delete(ctx context.Context, userID uint) error {
	args := m.Called(ctx, userID)
	return args.Error(0)
}

func (m *mockUserRepo) CreateVerification(ctx context.Context, v *user.EmailVerification) error {
	args := m.Called(ctx, v)
	return args.Error(0)
}

func (m *mockUserRepo) GetVerificationByToken(ctx context.Context, token string) (*user.EmailVerification, error) {
	args := m.Called(ctx, token)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*user.EmailVerification), args.Error(1)
}

func (m *mockUserRepo) GetByUsername(ctx context.Context, username string) (*user.User, error) {
	args := m.Called(ctx, username)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*user.User), args.Error(1)
}

func (m *mockUserRepo) DeleteVerification(ctx context.Context, token string) error {
	args := m.Called(ctx, token)
	return args.Error(0)
}

func (m *mockUserRepo) GetByOAuth(ctx context.Context, provider, providerID string) (*user.User, error) {
	args := m.Called(ctx, provider, providerID)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*user.User), args.Error(1)
}

func (m *mockUserRepo) Count(ctx context.Context) (int64, error) {
	args := m.Called(ctx)
	return args.Get(0).(int64), args.Error(1)
}

func TestUpdateProfileUseCase_Execute(t *testing.T) {
	repo := new(mockUserRepo)
	t.Cleanup(func() { repo.AssertExpectations(t) })
	uc := NewUpdateProfileUseCase(repo)

	ctx := context.Background()
	uuid := "550e8400-e29b-41d4-a716-446655440000"
	u := &user.User{UUID: uuid, Email: "test@example.com", DisplayName: "Test User"}

	t.Run("Update DisplayName", func(t *testing.T) {
		newName := "New Name"
		repo.On("GetByUUID", ctx, uuid).Return(u, nil).Once()
		repo.On("Update", ctx, mock.MatchedBy(func(usr *user.User) bool {
			return usr.DisplayName == newName
		})).Return(nil).Once()

		result, err := uc.Execute(ctx, uuid, UpdateProfileRequest{DisplayName: &newName})

		assert.NoError(t, err)
		assert.Equal(t, newName, result.DisplayName)
	})
}

func TestDeleteAccountUseCase_Execute(t *testing.T) {
	repo := new(mockUserRepo)
	t.Cleanup(func() { repo.AssertExpectations(t) })
	uc := NewDeleteAccountUseCase(repo)

	ctx := context.Background()
	uuid := "550e8400-e29b-41d4-a716-446655440000"
	password := "SecurePass123!"
	fromHash, _ := bcrypt.GenerateFromPassword([]byte(password), 12)
	u := &user.User{ID: 1, UUID: uuid, PasswordHash: string(fromHash)}

	t.Run("Success", func(t *testing.T) {
		repo.On("GetByUUID", ctx, uuid).Return(u, nil).Once()
		repo.On("Delete", ctx, u.ID).Return(nil).Once()

		err := uc.Execute(ctx, uuid, password, "DELETE")

		assert.NoError(t, err)
	})

	t.Run("Confirmation Failure", func(t *testing.T) {
		// Refused before the account is even loaded: no repository call.
		err := uc.Execute(ctx, uuid, password, "WRONG")
		assert.Equal(t, ErrConfirmationRequired, err)
	})

	t.Run("Wrong Password Deletes Nothing", func(t *testing.T) {
		// A repository of its own, so Delete can be asserted absent: the mock
		// panics on an unexpected call and AssertExpectations checks the rest.
		own := new(mockUserRepo)
		own.On("GetByUUID", ctx, uuid).Return(u, nil).Once()

		err := NewDeleteAccountUseCase(own).Execute(ctx, uuid, "not the password", "DELETE")

		assert.Equal(t, ErrIncorrectPassword, err)
		own.AssertExpectations(t)
		own.AssertNotCalled(t, "Delete", mock.Anything, mock.Anything)
	})
}
