package http

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/jherrma/caldav-server/internal/infrastructure/logging"

	"github.com/gofiber/fiber/v3"
	authadapter "github.com/jherrma/caldav-server/internal/adapter/auth"
	"github.com/jherrma/caldav-server/internal/adapter/repository"
	"github.com/jherrma/caldav-server/internal/config"
	"github.com/jherrma/caldav-server/internal/infrastructure/database"
	"github.com/jherrma/caldav-server/internal/infrastructure/email"
	addressbookusecase "github.com/jherrma/caldav-server/internal/usecase/addressbook"
	"github.com/jherrma/caldav-server/internal/usecase/apppassword"
	authusecase "github.com/jherrma/caldav-server/internal/usecase/auth"
	calendarusecase "github.com/jherrma/caldav-server/internal/usecase/calendar"
	"github.com/jherrma/caldav-server/internal/usecase/mcptoken"
	userusecase "github.com/jherrma/caldav-server/internal/usecase/user"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
)

func setupTestApp(t *testing.T) (*fiber.App, database.Database, *config.Config) {
	dataDir := t.TempDir() // auto-removed at test end

	cfg := &config.Config{
		DataDir: dataDir,
		Database: config.DatabaseConfig{
			Driver: "sqlite",
		},
		JWT: config.JWTConfig{
			Secret:        "test-secret",
			AccessExpiry:  time.Hour,
			RefreshExpiry: 24 * time.Hour,
			ResetExpiry:   15 * time.Minute,
		},
		SMTP: config.SMTPConfig{}, // Empty config to skip sending emails
	}

	db, err := database.New(cfg)
	require.NoError(t, err)

	err = db.Migrate(database.Models()...)
	require.NoError(t, err)

	app := fiber.New()

	// Repositories
	userRepo := repository.NewUserRepository(db.DB())
	tokenRepo := repository.NewRefreshTokenRepository(db.DB())
	resetRepo := repository.NewGORMPasswordResetRepository(db.DB())
	calendarRepo := repository.NewCalendarRepository(db.DB())
	addressBookRepo := repository.NewAddressBookRepository(db.DB())
	appPwdRepo := repository.NewAppPasswordRepository(db.DB())
	userPrefRepo := repository.NewUserPreferenceRepository(db.DB())

	// Services
	emailService := email.NewEmailService(cfg.SMTP)
	jwtManager := authadapter.NewJWTManager(&cfg.JWT)

	mockProviderManager := &mockOAuthProviderManager{
		providers: map[string]authadapter.OAuthProvider{
			"google": &mockOAuthProvider{name: "google"},
		},
	}

	// Logger
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	securityLogger := logging.NewSecurityLogger(logger)

	// Auth Use Cases
	registerUC := authusecase.NewRegisterUseCase(userRepo, calendarRepo, addressBookRepo, emailService, cfg)
	verifyUC := authusecase.NewVerifyUseCase(userRepo)
	loginUC := authusecase.NewLoginUseCase(userRepo, tokenRepo, jwtManager, cfg, securityLogger)
	refreshUC := authusecase.NewRefreshUseCase(tokenRepo, jwtManager, cfg.JWT.RefreshExpiry, securityLogger)
	logoutUC := authusecase.NewLogoutUseCase(tokenRepo, userRepo, jwtManager)
	forgotUC := authusecase.NewForgotPasswordUseCase(userRepo, resetRepo, emailService, cfg.JWT.ResetExpiry)
	resetUC := authusecase.NewResetPasswordUseCase(userRepo, resetRepo)
	changePasswordUC := authusecase.NewChangePasswordUseCase(userRepo, tokenRepo, jwtManager, securityLogger)

	// OAuth Use Cases
	oauthInitiateUC := authusecase.NewInitiateOAuthUseCase(mockProviderManager)
	oauthCallbackUC := authusecase.NewOAuthCallbackUseCase(mockProviderManager, userRepo, repository.NewOAuthConnectionRepository(db.DB()), tokenRepo, jwtManager, cfg)
	oauthUnlinkUC := authusecase.NewUnlinkProviderUseCase(repository.NewOAuthConnectionRepository(db.DB()), userRepo)
	oauthListUC := authusecase.NewListLinkedProvidersUseCase(repository.NewOAuthConnectionRepository(db.DB()), userRepo)

	// User Use Cases
	getProfileUC := userusecase.NewGetProfileUseCase(userRepo)
	updateProfileUC := userusecase.NewUpdateProfileUseCase(userRepo)
	deleteAccountUC := userusecase.NewDeleteAccountUseCase(userRepo)
	getPreferencesUC := userusecase.NewGetPreferencesUseCase(userRepo, userPrefRepo)
	updatePreferencesUC := userusecase.NewUpdatePreferencesUseCase(userRepo, userPrefRepo)
	setDefaultTimezoneUC := userusecase.NewSetDefaultTimezoneUseCase(userRepo, userPrefRepo)

	// MCP Access Token Use Cases (story 104)
	mcpTokenRepo := repository.NewMCPTokenRepository(db.DB())
	createMCPTokenUC := mcptoken.NewCreateUseCase(mcpTokenRepo, securityLogger)
	listMCPTokenUC := mcptoken.NewListUseCase(mcpTokenRepo)
	revokeMCPTokenUC := mcptoken.NewRevokeUseCase(mcpTokenRepo, securityLogger)

	// App Password Use Cases
	createAppPwdUC := apppassword.NewCreateUseCase(userRepo, appPwdRepo, securityLogger)
	listAppPwdUC := apppassword.NewListUseCase(appPwdRepo)
	revokeAppPwdUC := apppassword.NewRevokeUseCase(appPwdRepo, securityLogger)

	// CalDAV / CardDAV Credential Use Cases
	caldavCredRepo := repository.NewCalDAVCredentialRepository(db.DB())
	carddavCredRepo := repository.NewCardDAVCredentialRepository(db.DB())
	caldavCredHandler := NewCalDAVCredentialHandler(
		apppassword.NewCreateCalDAVCredentialUseCase(caldavCredRepo, securityLogger),
		apppassword.NewListCalDAVCredentialsUseCase(caldavCredRepo),
		apppassword.NewRevokeCalDAVCredentialUseCase(caldavCredRepo, securityLogger),
	)
	carddavCredHandler := NewCardDAVCredentialHandler(
		apppassword.NewCreateCardDAVCredentialUseCase(carddavCredRepo, securityLogger),
		apppassword.NewListCardDAVCredentialsUseCase(carddavCredRepo),
		apppassword.NewRevokeCardDAVCredentialUseCase(carddavCredRepo, securityLogger),
	)

	// Calendar Use Cases
	calendarCreateUC := calendarusecase.NewCreateCalendarUseCase(calendarRepo)
	calShareRepo := repository.NewCalendarShareRepository(db.DB())
	calendarListUC := calendarusecase.NewListCalendarsUseCase(calendarRepo, calShareRepo)
	calendarGetUC := calendarusecase.NewGetCalendarUseCase(calendarRepo)
	calendarUpdateUC := calendarusecase.NewUpdateCalendarUseCase(calendarRepo)
	calendarDeleteUC := calendarusecase.NewDeleteCalendarUseCase(calendarRepo, calShareRepo)
	calendarExportUC := calendarusecase.NewExportCalendarUseCase(calendarRepo)

	// Address Book Use Cases
	abCreateUC := addressbookusecase.NewCreateUseCase(addressBookRepo)
	abListUC := addressbookusecase.NewListUseCase(addressBookRepo, nil)
	abGetUC := addressbookusecase.NewGetUseCase(addressBookRepo)
	abUpdateUC := addressbookusecase.NewUpdateUseCase(addressBookRepo)
	abDeleteUC := addressbookusecase.NewDeleteUseCase(addressBookRepo, nil)
	abExportUC := addressbookusecase.NewExportUseCase(addressBookRepo)

	// Handlers
	authHandler := NewAuthHandler(
		registerUC,
		verifyUC,
		loginUC,
		refreshUC,
		logoutUC,
		forgotUC,
		resetUC,
		cfg,
	)

	userHandler := NewUserHandler(
		changePasswordUC,
		getProfileUC,
		updateProfileUC,
		deleteAccountUC,
		getPreferencesUC,
		updatePreferencesUC,
		setDefaultTimezoneUC,
		calendarRepo,
		addressBookRepo,
		appPwdRepo,
	)

	calendarHandler := NewCalendarHandler(
		calendarCreateUC,
		calendarListUC,
		calendarGetUC,
		calendarUpdateUC,
		calendarDeleteUC,
		calendarExportUC,
	)

	abHandler := NewAddressBookHandler(
		abCreateUC,
		abListUC,
		abGetUC,
		abUpdateUC,
		abDeleteUC,
		abExportUC,
		addressBookRepo,
	)

	appPwdHandler := NewAppPasswordHandler(
		createAppPwdUC,
		listAppPwdUC,
		revokeAppPwdUC,
		cfg,
	)

	oauthHandler := NewOAuthHandler(
		oauthInitiateUC,
		oauthCallbackUC,
		oauthUnlinkUC,
		oauthListUC,
		cfg,
	)

	mcpTokenHandler := NewMCPTokenHandler(createMCPTokenUC, listMCPTokenUC, revokeMCPTokenUC)

	healthHandler := NewHealthHandler(db)

	// Routes
	api := app.Group("/api/v1")

	// Auth Routes
	authGroup := api.Group("/auth")
	authGroup.Post("/register", authHandler.Register)
	authGroup.Get("/verify", authHandler.Verify)
	authGroup.Post("/login", authHandler.Login)
	authGroup.Post("/refresh", authHandler.Refresh)
	authGroup.Post("/logout", authHandler.Logout)
	authGroup.Post("/forgot-password", authHandler.ForgotPassword)
	authGroup.Post("/reset-password", authHandler.ResetPassword)

	// User Routes
	userGroup := api.Group("/users", Authenticate(jwtManager, userRepo))
	userGroup.Get("/me", userHandler.GetProfile)
	userGroup.Patch("/me", userHandler.UpdateProfile)
	userGroup.Delete("/me", userHandler.DeleteAccount)
	userGroup.Put("/me/password", userHandler.ChangePassword)
	userGroup.Get("/me/preferences", userHandler.GetPreferences)
	userGroup.Patch("/me/preferences", userHandler.UpdatePreferences)
	userGroup.Put("/me/preferences/timezone-default", userHandler.SetDefaultTimezone)

	// Calendar Routes
	calendarGroup := api.Group("/calendars", Authenticate(jwtManager, userRepo))
	calendarGroup.Post("/", calendarHandler.Create)
	calendarGroup.Get("/", calendarHandler.List)
	calendarGroup.Get("/:id", calendarHandler.Get)
	calendarGroup.Patch("/:id", calendarHandler.Update)
	calendarGroup.Delete("/:id", calendarHandler.Delete)
	calendarGroup.Get("/:id/export", calendarHandler.Export)

	// Address Book Routes
	abGroup := api.Group("/addressbooks", Authenticate(jwtManager, userRepo))
	abGroup.Post("/", abHandler.Create)
	abGroup.Get("/", abHandler.List)
	abGroup.Get("/:id", abHandler.Get)
	abGroup.Patch("/:id", abHandler.Update)
	abGroup.Delete("/:id", abHandler.Delete)
	abGroup.Get("/:id/export", abHandler.Export)

	// App Password Routes
	appPwdGroup := api.Group("/app-passwords", Authenticate(jwtManager, userRepo))
	appPwdGroup.Get("/", appPwdHandler.List)
	appPwdGroup.Post("/", appPwdHandler.Create)
	appPwdGroup.Delete("/:id", appPwdHandler.Revoke)

	// CalDAV / CardDAV Credential Routes
	caldavCredGroup := api.Group("/caldav-credentials", Authenticate(jwtManager, userRepo))
	caldavCredGroup.Post("/", caldavCredHandler.Create)
	caldavCredGroup.Get("/", caldavCredHandler.List)
	caldavCredGroup.Delete("/:id", caldavCredHandler.Revoke)
	carddavCredGroup := api.Group("/carddav-credentials", Authenticate(jwtManager, userRepo))
	carddavCredGroup.Post("/", carddavCredHandler.Create)
	carddavCredGroup.Get("/", carddavCredHandler.List)
	carddavCredGroup.Delete("/:id", carddavCredHandler.Revoke)

	// MCP Access Token Routes
	mcpTokenGroup := api.Group("/mcp-tokens", Authenticate(jwtManager, userRepo))
	mcpTokenGroup.Post("/", mcpTokenHandler.Create)
	mcpTokenGroup.Get("/", mcpTokenHandler.List)
	mcpTokenGroup.Delete("/:id", mcpTokenHandler.Revoke)

	// OAuth Routes
	oauthGroup := api.Group("/auth/oauth")
	oauthGroup.Get("/:provider/initiate", oauthHandler.Initiate)
	oauthGroup.Get("/:provider/callback", oauthHandler.Callback)
	oauthGroup.Post("/:provider/link", Authenticate(jwtManager, userRepo), oauthHandler.Link)
	oauthGroup.Delete("/:provider", Authenticate(jwtManager, userRepo), oauthHandler.Unlink)
	oauthGroup.Get("/providers", Authenticate(jwtManager, userRepo), oauthHandler.List)

	// Health Routes
	app.Get("/health", healthHandler.Liveness)
	app.Get("/ready", healthHandler.Readiness) // production path, routes.go

	// Cleanup. The data dir is auto-removed by t.TempDir(); close the DB here so
	// its file handle is released before that removal runs.
	t.Cleanup(func() {
		sqlDB, err := db.DB().DB()
		if err == nil {
			sqlDB.Close()
		}
	})

	return app, db, cfg
}

type mockOAuthProvider struct {
	name string
}

func (p *mockOAuthProvider) Name() string { return p.name }
func (p *mockOAuthProvider) AuthCodeURL(state string, opts ...oauth2.AuthCodeOption) string {
	return "https://example.com/auth?state=" + state
}
func (p *mockOAuthProvider) Exchange(ctx context.Context, code string, opts ...oauth2.AuthCodeOption) (*oauth2.Token, error) {
	return &oauth2.Token{AccessToken: "fake-token"}, nil
}
func (p *mockOAuthProvider) UserInfo(ctx context.Context, tokenSource oauth2.TokenSource) (*authadapter.UserInfo, error) {
	return &authadapter.UserInfo{
		Subject:       "fake-sub",
		Email:         "oauth@example.com",
		EmailVerified: true,
		Name:          "OAuth User",
	}, nil
}

type mockOAuthProviderManager struct {
	providers map[string]authadapter.OAuthProvider
}

func (m *mockOAuthProviderManager) GetProvider(name string) (authadapter.OAuthProvider, error) {
	if p, ok := m.providers[name]; ok {
		return p, nil
	}
	return nil, fmt.Errorf("not found")
}
func (m *mockOAuthProviderManager) ListProviders() []string {
	return []string{"google"}
}
