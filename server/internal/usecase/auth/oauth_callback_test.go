package auth

import (
	"context"
	"testing"
	"time"

	authadapter "github.com/jherrma/caldav-server/internal/adapter/auth"
	"github.com/jherrma/caldav-server/internal/config"
	"github.com/jherrma/caldav-server/internal/domain/user"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"golang.org/x/oauth2"
)

// Mocks

type mockOAuthProviderManager struct {
	mock.Mock
}

func (m *mockOAuthProviderManager) GetProvider(name string) (authadapter.OAuthProvider, error) {
	args := m.Called(name)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(authadapter.OAuthProvider), args.Error(1)
}

func (m *mockOAuthProviderManager) ListProviders() []string {
	args := m.Called()
	return args.Get(0).([]string)
}

type mockOAuthProvider struct {
	mock.Mock
}

func (m *mockOAuthProvider) Name() string {
	args := m.Called()
	return args.String(0)
}

func (m *mockOAuthProvider) AuthCodeURL(state string, opts ...oauth2.AuthCodeOption) string {
	args := m.Called(state, opts)
	return args.String(0)
}

func (m *mockOAuthProvider) Exchange(ctx context.Context, code string, opts ...oauth2.AuthCodeOption) (*oauth2.Token, error) {
	args := m.Called(ctx, code)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*oauth2.Token), args.Error(1)
}

func (m *mockOAuthProvider) UserInfo(ctx context.Context, tokenSource oauth2.TokenSource) (*authadapter.UserInfo, error) {
	args := m.Called(ctx, tokenSource)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*authadapter.UserInfo), args.Error(1)
}

type mockOAuthRepo struct {
	mock.Mock
}

func (m *mockOAuthRepo) Create(ctx context.Context, conn *user.OAuthConnection) error {
	args := m.Called(ctx, conn)
	return args.Error(0)
}

func (m *mockOAuthRepo) GetByProvider(ctx context.Context, userID uint, provider string) (*user.OAuthConnection, error) {
	args := m.Called(ctx, userID, provider)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*user.OAuthConnection), args.Error(1)
}

func (m *mockOAuthRepo) ListByUserID(ctx context.Context, userID uint) ([]user.OAuthConnection, error) {
	args := m.Called(ctx, userID)
	return args.Get(0).([]user.OAuthConnection), args.Error(1)
}

func (m *mockOAuthRepo) Delete(ctx context.Context, userID uint, provider string) error {
	args := m.Called(ctx, userID, provider)
	return args.Error(0)
}

func (m *mockOAuthRepo) Update(ctx context.Context, conn *user.OAuthConnection) error {
	args := m.Called(ctx, conn)
	return args.Error(0)
}

type mockRefreshTokenRepo struct {
	mock.Mock
}

func (m *mockRefreshTokenRepo) Create(ctx context.Context, token *user.RefreshToken) error {
	args := m.Called(ctx, token)
	return args.Error(0)
}

func (m *mockRefreshTokenRepo) GetByHash(ctx context.Context, hash string) (*user.RefreshToken, error) {
	args := m.Called(ctx, hash)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*user.RefreshToken), args.Error(1)
}

func (m *mockRefreshTokenRepo) DeleteByHash(ctx context.Context, hash string) error {
	args := m.Called(ctx, hash)
	return args.Error(0)
}

func (m *mockRefreshTokenRepo) DeleteByUserID(ctx context.Context, userID uint) error {
	args := m.Called(ctx, userID)
	return args.Error(0)
}

func (m *mockRefreshTokenRepo) Rotate(ctx context.Context, oldHash string, newToken *user.RefreshToken) error {
	args := m.Called(ctx, oldHash, newToken)
	return args.Error(0)
}

func (m *mockRefreshTokenRepo) RevokeFamily(ctx context.Context, familyID string) error {
	args := m.Called(ctx, familyID)
	return args.Error(0)
}

type mockTokenProvider struct {
	mock.Mock
}

func (m *mockTokenProvider) GenerateAccessToken(userID string, email string) (string, time.Time, error) {
	args := m.Called(userID, email)
	return args.String(0), args.Get(1).(time.Time), args.Error(2)
}

func (m *mockTokenProvider) GenerateRefreshToken() (string, error) {
	args := m.Called()
	return args.String(0), args.Error(1)
}

func (m *mockTokenProvider) HashToken(token string) string {
	args := m.Called(token)
	return args.String(0)
}

func (m *mockTokenProvider) ValidateAccessToken(tokenStr string) (*user.AccessTokenClaims, error) {
	args := m.Called(tokenStr)
	claims, _ := args.Get(0).(*user.AccessTokenClaims)
	return claims, args.Error(1)
}

// Tests

func TestOAuthCallbackUseCase_Execute_LoginExistingUser(t *testing.T) {
	providerManager := new(mockOAuthProviderManager)
	verifyMock(t, providerManager)
	userRepo := new(mockUserRepo)
	verifyMock(t, userRepo)
	oauthRepo := new(mockOAuthRepo)
	verifyMock(t, oauthRepo)
	refreshTokenRepo := new(mockRefreshTokenRepo)
	verifyMock(t, refreshTokenRepo)
	tokenProvider := new(mockTokenProvider)
	verifyMock(t, tokenProvider)
	cfg := &config.Config{JWT: config.JWTConfig{RefreshExpiry: time.Hour}}

	uc := NewOAuthCallbackUseCase(providerManager, userRepo, oauthRepo, refreshTokenRepo, tokenProvider, cfg)

	ctx := context.Background()
	providerName := "google"
	code := "auth_code"
	userAgent := "test-agent"
	ip := "127.0.0.1"

	provider := new(mockOAuthProvider)
	verifyMock(t, provider)
	token := &oauth2.Token{AccessToken: "access_token"}
	userInfo := &authadapter.UserInfo{Subject: "sub123", Email: "test@example.com"}
	existingUser := &user.User{ID: 1, UUID: "uuid1", Email: userInfo.Email, IsActive: true}

	providerManager.On("GetProvider", providerName).Return(provider, nil)
	provider.On("Exchange", ctx, code).Return(token, nil)
	provider.On("UserInfo", ctx, mock.Anything).Return(userInfo, nil)
	userRepo.On("GetByOAuth", ctx, providerName, userInfo.Subject).Return(existingUser, nil)
	tokenProvider.On("GenerateAccessToken", existingUser.UUID, existingUser.Email).Return("jwt_access", time.Now().Add(time.Hour), nil)
	tokenProvider.On("GenerateRefreshToken").Return("jwt_refresh", nil)
	tokenProvider.On("HashToken", "jwt_refresh").Return("hashed_refresh")
	refreshTokenRepo.On("Create", ctx, mock.Anything).Return(nil)

	result, err := uc.Execute(ctx, providerName, code, "", userAgent, ip, nil)

	assert.NoError(t, err)
	assert.Equal(t, existingUser, result.User)
	assert.Equal(t, "jwt_access", result.AccessToken)
}

func TestOAuthCallbackUseCase_Execute_LinkNewUser(t *testing.T) {
	providerManager := new(mockOAuthProviderManager)
	verifyMock(t, providerManager)
	userRepo := new(mockUserRepo)
	verifyMock(t, userRepo)
	oauthRepo := new(mockOAuthRepo)
	verifyMock(t, oauthRepo)
	refreshTokenRepo := new(mockRefreshTokenRepo)
	verifyMock(t, refreshTokenRepo)
	tokenProvider := new(mockTokenProvider)
	verifyMock(t, tokenProvider)
	cfg := &config.Config{JWT: config.JWTConfig{RefreshExpiry: time.Hour}}

	uc := NewOAuthCallbackUseCase(providerManager, userRepo, oauthRepo, refreshTokenRepo, tokenProvider, cfg)

	ctx := context.Background()
	providerName := "google"
	code := "auth_code"
	userAgent := "test-agent"
	ip := "127.0.0.1"

	provider := new(mockOAuthProvider)
	verifyMock(t, provider)
	token := &oauth2.Token{AccessToken: "access_token"}
	userInfo := &authadapter.UserInfo{Subject: "sub123", Email: "new@example.com", Name: "New User", EmailVerified: true}

	providerManager.On("GetProvider", providerName).Return(provider, nil)
	provider.On("Exchange", ctx, code).Return(token, nil)
	provider.On("UserInfo", ctx, mock.Anything).Return(userInfo, nil)
	userRepo.On("GetByOAuth", ctx, providerName, userInfo.Subject).Return(nil, nil)
	userRepo.On("GetByEmail", ctx, userInfo.Email).Return(nil, nil)
	userRepo.On("GetByUsername", ctx, mock.Anything).Return(nil, nil)
	userRepo.On("Create", ctx, mock.MatchedBy(func(u *user.User) bool {
		return u.Email == userInfo.Email && u.DisplayName == userInfo.Name && len(u.Username) == 16
	})).Return(nil)
	oauthRepo.On("Create", ctx, mock.MatchedBy(func(c *user.OAuthConnection) bool {
		return c.Provider == providerName && c.ProviderID == userInfo.Subject
	})).Return(nil)

	tokenProvider.On("GenerateAccessToken", mock.Anything, userInfo.Email).Return("jwt_access", time.Now().Add(time.Hour), nil)
	tokenProvider.On("GenerateRefreshToken").Return("jwt_refresh", nil)
	tokenProvider.On("HashToken", "jwt_refresh").Return("hashed_refresh")
	refreshTokenRepo.On("Create", ctx, mock.Anything).Return(nil)

	result, err := uc.Execute(ctx, providerName, code, "", userAgent, ip, nil)

	assert.NoError(t, err)
	assert.NotNil(t, result.User)
	assert.Equal(t, userInfo.Email, result.User.Email)
}

func TestOAuthCallbackUseCase_Execute_CreateRequiresVerifiedEmail(t *testing.T) {
	providerManager := new(mockOAuthProviderManager)
	verifyMock(t, providerManager)
	userRepo := new(mockUserRepo)
	verifyMock(t, userRepo)
	oauthRepo := new(mockOAuthRepo)
	verifyMock(t, oauthRepo)
	refreshTokenRepo := new(mockRefreshTokenRepo)
	verifyMock(t, refreshTokenRepo)
	tokenProvider := new(mockTokenProvider)
	verifyMock(t, tokenProvider)
	cfg := &config.Config{JWT: config.JWTConfig{RefreshExpiry: time.Hour}}

	uc := NewOAuthCallbackUseCase(providerManager, userRepo, oauthRepo, refreshTokenRepo, tokenProvider, cfg)

	ctx := context.Background()
	providerName := "google"
	code := "auth_code"

	provider := new(mockOAuthProvider)
	verifyMock(t, provider)
	token := &oauth2.Token{AccessToken: "access_token"}
	// No existing OAuth link and no matching local account, so this would
	// auto-provision. The provider asserts an email but does NOT mark it
	// verified — provisioning must be refused (account-takeover vector).
	userInfo := &authadapter.UserInfo{Subject: "attacker-sub", Email: "victim@example.com", Name: "Victim", EmailVerified: false}

	providerManager.On("GetProvider", providerName).Return(provider, nil)
	provider.On("Exchange", ctx, code).Return(token, nil)
	provider.On("UserInfo", ctx, mock.Anything).Return(userInfo, nil)
	userRepo.On("GetByOAuth", ctx, providerName, userInfo.Subject).Return(nil, nil)
	userRepo.On("GetByEmail", ctx, userInfo.Email).Return(nil, nil)

	_, err := uc.Execute(ctx, providerName, code, "", "ua", "127.0.0.1", nil)

	assert.Error(t, err, "unverified-email auto-provisioning must be rejected")
	assert.ErrorIs(t, err, ErrEmailNotVerified)
	// No account may have been created and no provider connection linked.
	userRepo.AssertNotCalled(t, "Create", mock.Anything, mock.Anything)
	oauthRepo.AssertNotCalled(t, "Create", mock.Anything, mock.Anything)
}

func TestOAuthCallbackUseCase_Execute_LinkByEmailRequiresVerified(t *testing.T) {
	providerManager := new(mockOAuthProviderManager)
	verifyMock(t, providerManager)
	userRepo := new(mockUserRepo)
	verifyMock(t, userRepo)
	oauthRepo := new(mockOAuthRepo)
	verifyMock(t, oauthRepo)
	refreshTokenRepo := new(mockRefreshTokenRepo)
	verifyMock(t, refreshTokenRepo)
	tokenProvider := new(mockTokenProvider)
	verifyMock(t, tokenProvider)
	cfg := &config.Config{JWT: config.JWTConfig{RefreshExpiry: time.Hour}}

	uc := NewOAuthCallbackUseCase(providerManager, userRepo, oauthRepo, refreshTokenRepo, tokenProvider, cfg)

	ctx := context.Background()
	providerName := "google"
	code := "auth_code"

	provider := new(mockOAuthProvider)
	verifyMock(t, provider)
	token := &oauth2.Token{AccessToken: "access_token"}
	// Provider asserts the email but does NOT mark it verified.
	userInfo := &authadapter.UserInfo{Subject: "attacker-sub", Email: "victim@example.com", EmailVerified: false}
	existingUser := &user.User{ID: 7, UUID: "victim-uuid", Email: userInfo.Email}

	providerManager.On("GetProvider", providerName).Return(provider, nil)
	provider.On("Exchange", ctx, code).Return(token, nil)
	provider.On("UserInfo", ctx, mock.Anything).Return(userInfo, nil)
	userRepo.On("GetByOAuth", ctx, providerName, userInfo.Subject).Return(nil, nil)
	userRepo.On("GetByEmail", ctx, userInfo.Email).Return(existingUser, nil)

	_, err := uc.Execute(ctx, providerName, code, "", "ua", "127.0.0.1", nil)

	assert.Error(t, err, "unverified-email auto-link must be rejected")
	assert.ErrorIs(t, err, ErrEmailNotVerified)
	// No OAuth connection must have been created.
	oauthRepo.AssertNotCalled(t, "Create", mock.Anything, mock.Anything)
}

func TestOAuthCallbackUseCase_Execute_LinkByEmailVerifiedSucceeds(t *testing.T) {
	providerManager := new(mockOAuthProviderManager)
	verifyMock(t, providerManager)
	userRepo := new(mockUserRepo)
	verifyMock(t, userRepo)
	oauthRepo := new(mockOAuthRepo)
	verifyMock(t, oauthRepo)
	refreshTokenRepo := new(mockRefreshTokenRepo)
	verifyMock(t, refreshTokenRepo)
	tokenProvider := new(mockTokenProvider)
	verifyMock(t, tokenProvider)
	cfg := &config.Config{JWT: config.JWTConfig{RefreshExpiry: time.Hour}}

	uc := NewOAuthCallbackUseCase(providerManager, userRepo, oauthRepo, refreshTokenRepo, tokenProvider, cfg)

	ctx := context.Background()
	providerName := "google"
	code := "auth_code"

	provider := new(mockOAuthProvider)
	verifyMock(t, provider)
	token := &oauth2.Token{AccessToken: "access_token"}
	userInfo := &authadapter.UserInfo{Subject: "sub123", Email: "owner@example.com", EmailVerified: true}
	existingUser := &user.User{ID: 7, UUID: "owner-uuid", Email: userInfo.Email, IsActive: true, EmailVerified: true}

	providerManager.On("GetProvider", providerName).Return(provider, nil)
	provider.On("Exchange", ctx, code).Return(token, nil)
	provider.On("UserInfo", ctx, mock.Anything).Return(userInfo, nil)
	userRepo.On("GetByOAuth", ctx, providerName, userInfo.Subject).Return(nil, nil)
	userRepo.On("GetByEmail", ctx, userInfo.Email).Return(existingUser, nil)
	// No account of this provider linked to the user yet — the auto-link proceeds.
	oauthRepo.On("GetByProvider", ctx, existingUser.ID, providerName).Return(nil, nil)
	oauthRepo.On("Create", ctx, mock.Anything).Return(nil)
	tokenProvider.On("GenerateAccessToken", mock.Anything, userInfo.Email).Return("jwt_access", time.Now().Add(time.Hour), nil)
	tokenProvider.On("GenerateRefreshToken").Return("jwt_refresh", nil)
	tokenProvider.On("HashToken", "jwt_refresh").Return("hashed_refresh")
	refreshTokenRepo.On("Create", ctx, mock.Anything).Return(nil)

	result, err := uc.Execute(ctx, providerName, code, "", "ua", "127.0.0.1", nil)

	assert.NoError(t, err)
	assert.NotNil(t, result.User)
	assert.Equal(t, userInfo.Email, result.User.Email)
}

// The provider proves the caller owns the address, but the local account with
// that address has not confirmed it: it may have been registered by someone
// else, so the provider identity must not be attached to it, no tokens are
// minted, and no second account is provisioned for the address either.
func TestOAuthCallbackUseCase_Execute_LinkByEmailRefusedForUnconfirmedLocalAccount(t *testing.T) {
	providerManager := new(mockOAuthProviderManager)
	verifyMock(t, providerManager)
	userRepo := new(mockUserRepo)
	verifyMock(t, userRepo)
	oauthRepo := new(mockOAuthRepo)
	verifyMock(t, oauthRepo)
	refreshTokenRepo := new(mockRefreshTokenRepo)
	verifyMock(t, refreshTokenRepo)
	tokenProvider := new(mockTokenProvider)
	verifyMock(t, tokenProvider)
	cfg := &config.Config{JWT: config.JWTConfig{RefreshExpiry: time.Hour}}

	uc := NewOAuthCallbackUseCase(providerManager, userRepo, oauthRepo, refreshTokenRepo, tokenProvider, cfg)

	ctx := context.Background()
	providerName := "google"
	code := "auth_code"

	provider := new(mockOAuthProvider)
	verifyMock(t, provider)
	token := &oauth2.Token{AccessToken: "access_token"}
	userInfo := &authadapter.UserInfo{Subject: "owner-sub", Email: "owner@example.com", EmailVerified: true}
	squatted := &user.User{ID: 7, UUID: "squatter-uuid", Email: userInfo.Email, IsActive: true, EmailVerified: false}

	providerManager.On("GetProvider", providerName).Return(provider, nil)
	provider.On("Exchange", ctx, code).Return(token, nil)
	provider.On("UserInfo", ctx, mock.Anything).Return(userInfo, nil)
	userRepo.On("GetByOAuth", ctx, providerName, userInfo.Subject).Return(nil, nil)
	userRepo.On("GetByEmail", ctx, userInfo.Email).Return(squatted, nil)

	result, err := uc.Execute(ctx, providerName, code, "", "ua", "127.0.0.1", nil)

	assert.ErrorIs(t, err, ErrLocalEmailNotVerified)
	assert.Nil(t, result)
	oauthRepo.AssertNotCalled(t, "GetByProvider", mock.Anything, mock.Anything, mock.Anything)
	oauthRepo.AssertNotCalled(t, "Create", mock.Anything, mock.Anything)
	userRepo.AssertNotCalled(t, "Create", mock.Anything, mock.Anything)
	tokenProvider.AssertNotCalled(t, "GenerateAccessToken", mock.Anything, mock.Anything)
	refreshTokenRepo.AssertNotCalled(t, "Create", mock.Anything, mock.Anything)
}

func TestOAuthCallbackUseCase_Execute_LinkLoggedInUser(t *testing.T) {
	providerManager := new(mockOAuthProviderManager)
	verifyMock(t, providerManager)
	userRepo := new(mockUserRepo)
	verifyMock(t, userRepo)
	oauthRepo := new(mockOAuthRepo)
	verifyMock(t, oauthRepo)
	refreshTokenRepo := new(mockRefreshTokenRepo)
	verifyMock(t, refreshTokenRepo)
	tokenProvider := new(mockTokenProvider)
	verifyMock(t, tokenProvider)
	cfg := &config.Config{JWT: config.JWTConfig{RefreshExpiry: time.Hour}}

	uc := NewOAuthCallbackUseCase(providerManager, userRepo, oauthRepo, refreshTokenRepo, tokenProvider, cfg)

	ctx := context.Background()
	providerName := "google"
	code := "auth_code"
	userAgent := "test-agent"
	ip := "127.0.0.1"
	currentUser := &user.User{ID: 99, UUID: "currUUID", Email: "curr@example.com"}

	provider := new(mockOAuthProvider)
	verifyMock(t, provider)
	token := &oauth2.Token{AccessToken: "access_token"}
	userInfo := &authadapter.UserInfo{Subject: "sub123", Email: "new@example.com"}

	providerManager.On("GetProvider", providerName).Return(provider, nil)
	provider.On("Exchange", ctx, code).Return(token, nil)
	provider.On("UserInfo", ctx, mock.Anything).Return(userInfo, nil)
	userRepo.On("GetByOAuth", ctx, providerName, userInfo.Subject).Return(nil, nil)
	// No account of this provider linked to the user yet — the link proceeds.
	oauthRepo.On("GetByProvider", ctx, currentUser.ID, providerName).Return(nil, nil)

	oauthRepo.On("Create", ctx, mock.MatchedBy(func(c *user.OAuthConnection) bool {
		return c.UserID == currentUser.ID && c.Provider == providerName && c.ProviderID == userInfo.Subject
	})).Return(nil)

	// Since we return (nil, nil) for successful linking, no token generation
	result, err := uc.Execute(ctx, providerName, code, "", userAgent, ip, currentUser)

	assert.NoError(t, err)
	assert.Nil(t, result)
}

func TestOAuthCallbackUseCase_Execute_LinkAlreadyLinkedError(t *testing.T) {
	providerManager := new(mockOAuthProviderManager)
	verifyMock(t, providerManager)
	userRepo := new(mockUserRepo)
	verifyMock(t, userRepo)
	oauthRepo := new(mockOAuthRepo)
	verifyMock(t, oauthRepo)
	refreshTokenRepo := new(mockRefreshTokenRepo)
	verifyMock(t, refreshTokenRepo)
	tokenProvider := new(mockTokenProvider)
	verifyMock(t, tokenProvider)
	cfg := &config.Config{JWT: config.JWTConfig{RefreshExpiry: time.Hour}}

	uc := NewOAuthCallbackUseCase(providerManager, userRepo, oauthRepo, refreshTokenRepo, tokenProvider, cfg)

	ctx := context.Background()
	providerName := "google"
	code := "auth_code"
	currentUser := &user.User{ID: 99}

	provider := new(mockOAuthProvider)
	verifyMock(t, provider)
	token := &oauth2.Token{AccessToken: "access_token"}
	userInfo := &authadapter.UserInfo{Subject: "sub123", Email: "test@example.com"}
	otherUser := &user.User{ID: 100}

	providerManager.On("GetProvider", providerName).Return(provider, nil)
	provider.On("Exchange", ctx, code).Return(token, nil)
	provider.On("UserInfo", ctx, mock.Anything).Return(userInfo, nil)
	userRepo.On("GetByOAuth", ctx, providerName, userInfo.Subject).Return(otherUser, nil)

	_, err := uc.Execute(ctx, providerName, code, "", "", "", currentUser)

	assert.Error(t, err)
	assert.ErrorIs(t, err, ErrProviderAlreadyLinked)
}

func TestOAuthCallbackUseCase_Execute_LinkAlreadyLinkedSuccess(t *testing.T) {
	providerManager := new(mockOAuthProviderManager)
	verifyMock(t, providerManager)
	userRepo := new(mockUserRepo)
	verifyMock(t, userRepo)
	oauthRepo := new(mockOAuthRepo)
	verifyMock(t, oauthRepo)
	refreshTokenRepo := new(mockRefreshTokenRepo)
	verifyMock(t, refreshTokenRepo)
	tokenProvider := new(mockTokenProvider)
	verifyMock(t, tokenProvider)
	cfg := &config.Config{JWT: config.JWTConfig{RefreshExpiry: time.Hour}}

	uc := NewOAuthCallbackUseCase(providerManager, userRepo, oauthRepo, refreshTokenRepo, tokenProvider, cfg)

	ctx := context.Background()
	providerName := "google"
	code := "auth_code"
	currentUser := &user.User{ID: 99}

	provider := new(mockOAuthProvider)
	verifyMock(t, provider)
	token := &oauth2.Token{AccessToken: "new_access_token", RefreshToken: "new_refresh_token", Expiry: time.Now().Add(time.Hour)}
	userInfo := &authadapter.UserInfo{Subject: "sub123", Email: "test@example.com"}
	existingUser := &user.User{ID: 99} // Same ID as currentUser

	providerManager.On("GetProvider", providerName).Return(provider, nil)
	provider.On("Exchange", ctx, code).Return(token, nil)
	provider.On("UserInfo", ctx, mock.Anything).Return(userInfo, nil)
	userRepo.On("GetByOAuth", ctx, providerName, userInfo.Subject).Return(existingUser, nil)

	result, err := uc.Execute(ctx, providerName, code, "", "", "", currentUser)

	// Re-linking the same account is a no-op success: provider tokens are no
	// longer persisted, so nothing is read or written on the connection row.
	assert.NoError(t, err)
	assert.Nil(t, result) // Success returns nil result for linking
	oauthRepo.AssertNotCalled(t, "GetByProvider", mock.Anything, mock.Anything, mock.Anything)
	oauthRepo.AssertNotCalled(t, "Update", mock.Anything, mock.Anything)
}

// TestOAuthCallbackUseCase_Execute_LinkSecondAccountRejected covers the new
// (user_id, provider) uniqueness: a logged-in user who already has one account
// linked for a provider tries to link a *different* account of the same
// provider. It must be rejected with an actionable message and must not create
// a second connection row.
func TestOAuthCallbackUseCase_Execute_LinkSecondAccountRejected(t *testing.T) {
	providerManager := new(mockOAuthProviderManager)
	verifyMock(t, providerManager)
	userRepo := new(mockUserRepo)
	verifyMock(t, userRepo)
	oauthRepo := new(mockOAuthRepo)
	verifyMock(t, oauthRepo)
	refreshTokenRepo := new(mockRefreshTokenRepo)
	verifyMock(t, refreshTokenRepo)
	tokenProvider := new(mockTokenProvider)
	verifyMock(t, tokenProvider)
	cfg := &config.Config{JWT: config.JWTConfig{RefreshExpiry: time.Hour}}

	uc := NewOAuthCallbackUseCase(providerManager, userRepo, oauthRepo, refreshTokenRepo, tokenProvider, cfg)

	ctx := context.Background()
	providerName := "google"
	code := "auth_code"
	currentUser := &user.User{ID: 99}

	provider := new(mockOAuthProvider)
	verifyMock(t, provider)
	token := &oauth2.Token{AccessToken: "access_token"}
	// A brand-new provider identity (subject) not linked to anyone yet.
	userInfo := &authadapter.UserInfo{Subject: "second-sub", Email: "second@example.com"}
	// ...but the user already has a *different* google account linked.
	existingConn := &user.OAuthConnection{ID: 1, UserID: 99, Provider: providerName, ProviderID: "first-sub"}

	providerManager.On("GetProvider", providerName).Return(provider, nil)
	provider.On("Exchange", ctx, code).Return(token, nil)
	provider.On("UserInfo", ctx, mock.Anything).Return(userInfo, nil)
	userRepo.On("GetByOAuth", ctx, providerName, userInfo.Subject).Return(nil, nil)
	oauthRepo.On("GetByProvider", ctx, currentUser.ID, providerName).Return(existingConn, nil)

	_, err := uc.Execute(ctx, providerName, code, "", "", "", currentUser)

	assert.Error(t, err)
	assert.ErrorIs(t, err, ErrDifferentAccountLinked)
	oauthRepo.AssertNotCalled(t, "Create", mock.Anything, mock.Anything)
}

// TestOAuthCallbackUseCase_Execute_LoginSecondAccountRejected covers the
// login-flow (no currentUser) auto-link-by-email path: GetByOAuth finds no user
// for this provider subject, GetByEmail resolves an existing user, but that user
// already has a *different* account of the same provider linked. The mirror guard
// must reject with ErrDifferentAccountLinked before linkProvider runs, so no
// second connection row is created and the (user_id, provider) unique index is
// never tripped with an opaque DB error.
func TestOAuthCallbackUseCase_Execute_LoginSecondAccountRejected(t *testing.T) {
	providerManager := new(mockOAuthProviderManager)
	verifyMock(t, providerManager)
	userRepo := new(mockUserRepo)
	verifyMock(t, userRepo)
	oauthRepo := new(mockOAuthRepo)
	verifyMock(t, oauthRepo)
	refreshTokenRepo := new(mockRefreshTokenRepo)
	verifyMock(t, refreshTokenRepo)
	tokenProvider := new(mockTokenProvider)
	verifyMock(t, tokenProvider)
	cfg := &config.Config{JWT: config.JWTConfig{RefreshExpiry: time.Hour}}

	uc := NewOAuthCallbackUseCase(providerManager, userRepo, oauthRepo, refreshTokenRepo, tokenProvider, cfg)

	ctx := context.Background()
	providerName := "google"
	code := "auth_code"

	provider := new(mockOAuthProvider)
	verifyMock(t, provider)
	token := &oauth2.Token{AccessToken: "access_token"}
	// A brand-new provider identity (subject) with a verified email matching an
	// existing local account, so the flow would try to auto-link by email.
	userInfo := &authadapter.UserInfo{Subject: "second-sub", Email: "owner@example.com", EmailVerified: true}
	existingUser := &user.User{ID: 7, UUID: "owner-uuid", Email: userInfo.Email, IsActive: true, EmailVerified: true}
	// ...but that user already has a *different* google account linked.
	existingConn := &user.OAuthConnection{ID: 1, UserID: 7, Provider: providerName, ProviderID: "first-sub"}

	providerManager.On("GetProvider", providerName).Return(provider, nil)
	provider.On("Exchange", ctx, code).Return(token, nil)
	provider.On("UserInfo", ctx, mock.Anything).Return(userInfo, nil)
	userRepo.On("GetByOAuth", ctx, providerName, userInfo.Subject).Return(nil, nil)
	userRepo.On("GetByEmail", ctx, userInfo.Email).Return(existingUser, nil)
	oauthRepo.On("GetByProvider", ctx, existingUser.ID, providerName).Return(existingConn, nil)

	_, err := uc.Execute(ctx, providerName, code, "", "ua", "127.0.0.1", nil)

	assert.Error(t, err)
	assert.ErrorIs(t, err, ErrDifferentAccountLinked)
	// The second connection must never be created, and no new user provisioned.
	oauthRepo.AssertNotCalled(t, "Create", mock.Anything, mock.Anything)
	userRepo.AssertNotCalled(t, "Create", mock.Anything, mock.Anything)
}

// With CALDAV_SETUP_TOKEN set and no account yet, first-login OAuth provisioning
// must be refused, otherwise a first visitor could register through a provider
// and close setup forever.
func TestOAuthCallbackUseCase_Execute_CreateRefusedUntilSetupWhenTokenConfigured(t *testing.T) {
	providerManager := new(mockOAuthProviderManager)
	verifyMock(t, providerManager)
	userRepo := new(mockUserRepo)
	verifyMock(t, userRepo)
	oauthRepo := new(mockOAuthRepo)
	verifyMock(t, oauthRepo)
	refreshTokenRepo := new(mockRefreshTokenRepo)
	verifyMock(t, refreshTokenRepo)
	tokenProvider := new(mockTokenProvider)
	verifyMock(t, tokenProvider)
	cfg := &config.Config{
		JWT:          config.JWTConfig{RefreshExpiry: time.Hour},
		Registration: config.RegistrationConfig{SetupToken: "s3cret-setup-token"},
	}
	uc := NewOAuthCallbackUseCase(providerManager, userRepo, oauthRepo, refreshTokenRepo, tokenProvider, cfg)

	ctx := context.Background()
	provider := new(mockOAuthProvider)
	verifyMock(t, provider)
	userInfo := &authadapter.UserInfo{Subject: "sub-1", Email: "new@example.com", Name: "New", EmailVerified: true}
	providerManager.On("GetProvider", "google").Return(provider, nil)
	provider.On("Exchange", ctx, "code").Return(&oauth2.Token{AccessToken: "t"}, nil)
	provider.On("UserInfo", ctx, mock.Anything).Return(userInfo, nil)
	userRepo.On("GetByOAuth", ctx, "google", "sub-1").Return(nil, nil)
	userRepo.On("GetByEmail", ctx, "new@example.com").Return(nil, nil)
	userRepo.On("Count", ctx).Return(int64(0), nil)

	_, err := uc.Execute(ctx, "google", "code", "", "ua", "127.0.0.1", nil)

	assert.ErrorIs(t, err, ErrSetupRequired)
	userRepo.AssertNotCalled(t, "Create", mock.Anything, mock.Anything)
	oauthRepo.AssertNotCalled(t, "Create", mock.Anything, mock.Anything)
}
