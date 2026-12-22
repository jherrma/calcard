package config

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/caarlos0/env/v11"
	"github.com/joho/godotenv"
	"gopkg.in/yaml.v3"
)

// Config represents the application configuration
type Config struct {
	Server   ServerConfig   `yaml:"server"`
	Database DatabaseConfig `yaml:"database"`
	DataDir  string         `yaml:"data_dir" env:"CALDAV_DATA_DIR"`
	LogLevel string         `yaml:"log_level" env:"CALDAV_LOG_LEVEL"`
	// LogPayloads logs every request's headers (credentials redacted) and, on
	// DAV paths, its body. Debugging only: it writes user data to the log.
	LogPayloads bool `yaml:"log_payloads" env:"CALDAV_LOG_PAYLOADS"`
	// BaseURL is the public origin of the server (scheme://host[:port]).
	// Optional: when empty, URLs the API hands back to the caller (app-password
	// server URL, public calendar feed URL) are derived from the request — see
	// adapter/http.RequestBaseURL. Required when SMTP or OAuth is configured,
	// because e-mailed links and OAuth redirect URIs must never be built from a
	// client-supplied Host header.
	BaseURL string `yaml:"base_url" env:"CALDAV_BASE_URL"`
	// TrustForwardedHeaders lets the request-derived base URL (only used while
	// BaseURL is empty) honour X-Forwarded-Proto / X-Forwarded-Host. Off by
	// default: without a proxy that overwrites them, any client could set
	// them. It has no effect on the client IP used for rate limiting.
	TrustForwardedHeaders bool `yaml:"trust_forwarded_headers" env:"CALDAV_TRUST_FORWARDED_HEADERS"`

	SMTP         SMTPConfig         `yaml:"smtp"`
	JWT          JWTConfig          `yaml:"jwt"`
	RateLimit    RateLimitConfig    `yaml:"rate_limit"`
	OAuth        OAuthConfig        `yaml:"oauth"`
	TLS          TLSConfig          `yaml:"tls"`
	CORS         CORSConfig         `yaml:"cors"`
	Security     SecurityConfig     `yaml:"security"`
	Registration RegistrationConfig `yaml:"registration"`
	MCP          MCPConfig          `yaml:"mcp"`

	Subscriptions SubscriptionConfig `yaml:"subscriptions"`

	Alarms AlarmConfig `yaml:"alarms"`

	Sync SyncConfig `yaml:"sync"`
}

// ServerConfig contains server-specific settings
type ServerConfig struct {
	Host string `yaml:"host" env:"CALDAV_SERVER_HOST"`
	Port string `yaml:"port" env:"CALDAV_SERVER_PORT"`
}

// DatabaseConfig contains database connection settings
type DatabaseConfig struct {
	Driver      string `yaml:"driver" env:"CALDAV_DB_DRIVER"`
	Host        string `yaml:"host" env:"CALDAV_DB_HOST"`
	Port        string `yaml:"port" env:"CALDAV_DB_PORT"`
	User        string `yaml:"user" env:"CALDAV_DB_USER"`
	Password    string `yaml:"password" env:"CALDAV_DB_PASSWORD"`
	Name        string `yaml:"name" env:"CALDAV_DB_NAME"`
	SSLMode     string `yaml:"ssl_mode" env:"CALDAV_DB_SSLMODE"`
	AutoMigrate bool   `yaml:"auto_migrate" env:"CALDAV_DB_AUTO_MIGRATE"`
}

// SMTPConfig contains SMTP settings for email verification
type SMTPConfig struct {
	Host     string `yaml:"host" env:"CALDAV_SMTP_HOST"`
	Port     string `yaml:"port" env:"CALDAV_SMTP_PORT"`
	User     string `yaml:"user" env:"CALDAV_SMTP_USER"`
	Password string `yaml:"password" env:"CALDAV_SMTP_PASSWORD"`
	From     string `yaml:"from" env:"CALDAV_SMTP_FROM"`
}

// JWTConfig contains JWT settings
type JWTConfig struct {
	Secret        string        `yaml:"secret" env:"CALDAV_JWT_SECRET"`
	AccessExpiry  time.Duration `yaml:"access_expiry" env:"CALDAV_JWT_ACCESS_EXPIRY"`
	RefreshExpiry time.Duration `yaml:"refresh_expiry" env:"CALDAV_JWT_REFRESH_EXPIRY"`
	ResetExpiry   time.Duration `yaml:"reset_expiry" env:"CALDAV_PASSWORD_RESET_EXPIRY"`
}

// MCPConfig controls the Model Context Protocol endpoint.
//
// Enabled defaults to true: the endpoint is useless without an MCP token, which
// a user has to mint deliberately, so shipping it off by default would only
// mean the feature silently does nothing. Operators who do not want an AI tool
// surface on their server at all can turn it off here, which unregisters the
// routes entirely rather than merely refusing requests.
//
// Requests is the per-user allowance per RateLimit.Window. It is separate from
// the global limit because one MCP call can be a whole conversation turn's
// worth of work, and because the limit must key on the user rather than the IP:
// an assistant runs from one address on behalf of one account.
type MCPConfig struct {
	Enabled  bool `yaml:"enabled" env:"CALDAV_MCP_ENABLED"`
	Requests int  `yaml:"requests" env:"CALDAV_MCP_RATE_LIMIT_REQUESTS"`
}

// Alarm window (#169), shared by GET /api/v1/alarms/upcoming and, later, the
// acknowledgement retention floor.
const (
	AlarmLookBack         = 24 * time.Hour     // from = now − AlarmLookBack
	AlarmDefaultLookAhead = 24 * time.Hour     // until when the request gives none
	AlarmMaxLookAhead     = 7 * 24 * time.Hour // until is clamped to now + AlarmMaxLookAhead

	// AlarmAckRetentionFloor is the shortest acknowledgement retention that
	// cannot let an acknowledged alarm reappear: a row must outlive every
	// window that could still list its alarm (look-ahead plus look-back).
	AlarmAckRetentionFloor = AlarmMaxLookAhead + AlarmLookBack
)

// Defaults for the acknowledgement cleanup job (spec §9.1).
const (
	DefaultAlarmCleanupInterval = 24 * time.Hour
	DefaultAlarmAckRetention    = 720 * time.Hour
)

// AlarmConfig controls web-app reminders (#169).
type AlarmConfig struct {
	// CleanupInterval is how often the background job deletes old
	// acknowledgements. 0 turns the job off (acknowledgements then accumulate);
	// a negative value falls back to the default of 24h.
	CleanupInterval time.Duration `yaml:"cleanup_interval" env:"CALDAV_ALARMS_CLEANUP_INTERVAL"`

	// AckRetention is how long an acknowledgement is kept. A value <= 0 falls
	// back to 720h; a positive value below AlarmAckRetentionFloor is rejected
	// by Validate, because an acknowledgement deleted while its alarm is still
	// inside the upcoming window would make the alarm fire again.
	AckRetention time.Duration `yaml:"ack_retention" env:"CALDAV_ALARMS_ACK_RETENTION"`
}

// Change-log retention (#268, finding 6).
const (
	// DefaultSyncChangeLogRetention is how long a WebDAV-Sync change-log row is
	// kept by default: 90 days.
	DefaultSyncChangeLogRetention = 2160 * time.Hour
	// SyncChangeLogRetentionFloor is the shortest retention accepted. A client
	// whose sync token is pruned must download the whole collection again, so
	// a retention shorter than a day would make that the normal case.
	SyncChangeLogRetentionFloor = 24 * time.Hour
)

// SyncConfig controls WebDAV-Sync (RFC 6578) bookkeeping.
type SyncConfig struct {
	// ChangeLogRetention is how long a sync token stays valid after it was
	// superseded. A daily job deletes the change-log rows older than this,
	// except each collection's newest such row (its token was current until a
	// younger change) and the row of its current sync token, so a client
	// holding a token superseded longer ago than this gets 403
	// valid-sync-token and syncs the collection again from scratch. 0 keeps
	// every row (the job does not run); a negative value falls back to 2160h;
	// a positive value below 24h is rejected by Validate.
	ChangeLogRetention time.Duration `yaml:"change_log_retention" env:"CALDAV_SYNC_CHANGE_LOG_RETENTION"`
}

// SubscriptionConfig controls remote calendar subscriptions — the
// background worker that mirrors third-party iCalendar feeds into read-only
// calendars.
//
// This is the one feature that makes the server issue outbound HTTP requests to
// URLs its users choose, so its security-relevant knobs live here rather than
// being hard-coded: AllowInsecureURLs and AllowPrivateHosts are both off, and
// turning either on widens what a user can point the server at.
type SubscriptionConfig struct {
	// Enabled off unregisters the routes and never starts the worker, so an
	// operator who does not want outbound fetches at all gets exactly that.
	Enabled bool `yaml:"enabled" env:"CALDAV_SUBSCRIPTIONS_ENABLED"`

	// WorkerInterval is how often the worker looks for due subscriptions. It
	// is NOT a refresh interval: each subscription carries its own, and this
	// only bounds how late a refresh can be. Zero disables the worker while
	// leaving manual refresh working.
	WorkerInterval time.Duration `yaml:"worker_interval" env:"CALDAV_SUBSCRIPTIONS_WORKER_INTERVAL"`

	// MaxFailures is how many consecutive failed refreshes disable a
	// subscription's auto-sync. 0 means never disable.
	MaxFailures int `yaml:"max_failures" env:"CALDAV_SUBSCRIPTIONS_MAX_FAILURES"`

	// MaxFeedSize caps a feed's response body in bytes. A feed that exceeds it
	// fails rather than being truncated: half an .ics would silently delete
	// every event past the cut-off from the mirror.
	MaxFeedSize int64 `yaml:"max_feed_size" env:"CALDAV_SUBSCRIPTIONS_MAX_FEED_SIZE"`

	// FetchTimeout bounds one feed fetch end to end, redirects included.
	FetchTimeout time.Duration `yaml:"fetch_timeout" env:"CALDAV_SUBSCRIPTIONS_FETCH_TIMEOUT"`

	// MaxPerUser caps how many subscriptions one account may hold. Each one is
	// a recurring outbound request the server makes on that user's behalf.
	MaxPerUser int `yaml:"max_per_user" env:"CALDAV_SUBSCRIPTIONS_MAX_PER_USER"`

	// AllowInsecureURLs permits plain http:// feeds. Off by default: a feed
	// fetched over http is trivially modifiable in transit, and the events it
	// injects show up in the user's calendar as if the server vouched for them.
	AllowInsecureURLs bool `yaml:"allow_insecure_urls" env:"CALDAV_SUBSCRIPTIONS_ALLOW_INSECURE_URLS"`

	// AllowPrivateHosts permits feeds on loopback, link-local and private
	// address space. Off by default because a subscription URL is attacker-
	// chosen input that the SERVER fetches — the classic SSRF shape, where a
	// user points a feed at an internal admin panel or a cloud metadata
	// endpoint and reads the response back out of their own calendar. Turn it
	// on only for a deployment whose users are meant to subscribe to feeds on
	// the same private network.
	AllowPrivateHosts bool `yaml:"allow_private_hosts" env:"CALDAV_SUBSCRIPTIONS_ALLOW_PRIVATE_HOSTS"`
}

// DefaultRateLimitRequests is the global per-IP allowance per RateLimit.Window
// when none is configured (and what a non-positive value is clamped back to).
const DefaultRateLimitRequests = 5000

// RateLimitConfig contains rate limiting settings
type RateLimitConfig struct {
	Enabled  bool          `yaml:"enabled" env:"CALDAV_RATE_LIMIT_ENABLED"`
	Requests int           `yaml:"requests" env:"CALDAV_RATE_LIMIT_REQUESTS"`
	Window   time.Duration `yaml:"window" env:"CALDAV_RATE_LIMIT_WINDOW"`

	// AuthIPRequests and AuthEmailRequests bound the auth-specific limiters on
	// login / forgot-password / reset-password (all within Window).
	// AuthEmailRequests also bounds the FAILED DAV Basic-auth attempts per user
	// name / e-mail address: a check counts once it has failed, never while it
	// is in flight and never when it succeeds, so concurrent correct logins
	// cannot use the allowance up. Checks in flight are capped separately at
	// 2×AuthEmailRequests per user name / e-mail address. DAV Basic auth has
	// no per-IP allowance. The per-IP allowance MUST stay above the
	// per-email allowance: with IP <= email the IP limiter always trips first
	// from a single source address, so the tighter per-account (per-email)
	// control is never reached — masked in production behind a NAT/reverse
	// proxy where every client shares one c.IP(), and impossible to exercise
	// from a single-connection test. reset-password has no email to key on, so
	// it uses only the per-IP allowance.
	AuthIPRequests    int `yaml:"auth_ip_requests" env:"CALDAV_RATE_LIMIT_AUTH_IP_REQUESTS"`
	AuthEmailRequests int `yaml:"auth_email_requests" env:"CALDAV_RATE_LIMIT_AUTH_EMAIL_REQUESTS"`
}

// OAuthConfig contains OAuth2/OIDC settings
type OAuthConfig struct {
	Google    OAuthProviderConfig `yaml:"google" envPrefix:"CALDAV_OAUTH_GOOGLE_"`
	Microsoft OAuthProviderConfig `yaml:"microsoft" envPrefix:"CALDAV_OAUTH_MICROSOFT_"`
	Custom    OAuthProviderConfig `yaml:"custom" envPrefix:"CALDAV_OAUTH_CUSTOM_"`
}

// anyProviderConfigured mirrors the condition NewOAuthProviderManager uses to
// set a provider up: both client id and secret present.
func (o OAuthConfig) anyProviderConfigured() bool {
	for _, p := range []OAuthProviderConfig{o.Google, o.Microsoft, o.Custom} {
		if p.ClientID != "" && p.ClientSecret != "" {
			return true
		}
	}
	return false
}

// OAuthProviderConfig contains settings for an OAuth/OIDC provider
type OAuthProviderConfig struct {
	ClientID     string `yaml:"client_id" env:"CLIENT_ID"`
	ClientSecret string `yaml:"client_secret" env:"CLIENT_SECRET"`
	Issuer       string `yaml:"issuer" env:"ISSUER"`
	// AssumeEmailVerified treats any email this provider returns as verified.
	// Needed for providers that never send the email_verified claim (e.g.
	// Microsoft's userinfo endpoint). Only enable it for providers you trust to
	// return addresses their users actually control. Defaults to false so the
	// verified-email guard stays on for providers that do send the claim.
	AssumeEmailVerified bool `yaml:"assume_email_verified" env:"ASSUME_EMAIL_VERIFIED"`
}

// TLSConfig contains TLS/SSL settings
type TLSConfig struct {
	Enabled  bool   `yaml:"enabled" env:"CALDAV_TLS_ENABLED"`
	CertFile string `yaml:"cert_file" env:"CALDAV_TLS_CERT_FILE"`
	KeyFile  string `yaml:"key_file" env:"CALDAV_TLS_KEY_FILE"`
}

// CORSConfig contains CORS settings
type CORSConfig struct {
	Enabled          bool     `yaml:"enabled" env:"CALDAV_CORS_ENABLED"`
	AllowedOrigins   []string `yaml:"allowed_origins" env:"CALDAV_CORS_ALLOWED_ORIGINS" envSeparator:","`
	ExposeHeaders    []string `yaml:"expose_headers" env:"CALDAV_CORS_EXPOSE_HEADERS" envSeparator:","`
	AllowCredentials bool     `yaml:"allow_credentials" env:"CALDAV_CORS_ALLOW_CREDENTIALS"`
	MaxAge           int      `yaml:"max_age" env:"CALDAV_CORS_MAX_AGE"`
}

// DefaultMaxRequestSize is the request body cap (security.max_request_size)
// when none is configured: 10 MB. See SecurityConfig.BodyLimit.
const DefaultMaxRequestSize int64 = 10 * 1024 * 1024

// SecurityConfig contains general security settings
type SecurityConfig struct {
	Enabled        bool          `yaml:"enabled" env:"CALDAV_SECURITY_HEADERS_ENABLED"`
	HSTSEnabled    bool          `yaml:"hsts_enabled" env:"CALDAV_HSTS_ENABLED"`
	HSTSMaxAge     int           `yaml:"hsts_max_age" env:"CALDAV_HSTS_MAX_AGE"`
	MaxRequestSize int64         `yaml:"max_request_size" env:"CALDAV_MAX_REQUEST_SIZE"` // Bytes
	RequestTimeout time.Duration `yaml:"request_timeout" env:"CALDAV_REQUEST_TIMEOUT"`
}

// BodyLimit is the request body cap in effect: MaxRequestSize, or the default
// when it is not positive. The server enforces this value and CardDAV
// advertises it as max-resource-size, so the two cannot differ (#280).
func (c SecurityConfig) BodyLimit() int64 {
	if c.MaxRequestSize <= 0 {
		return DefaultMaxRequestSize
	}
	return c.MaxRequestSize
}

// RegistrationConfig controls self-service account registration. The zero value
// (Disabled=false) keeps registration ENABLED so tests and directly-constructed
// configs behave as before.
type RegistrationConfig struct {
	Disabled bool `yaml:"disabled" env:"CALDAV_REGISTRATION_DISABLED"`

	// SetupToken, when non-empty, guards first-run setup: POST /auth/setup must
	// present it, and until the first account exists self-service registration
	// (local and OAuth) is refused. That stops whoever reaches a fresh, exposed
	// server first from claiming the admin account, or from registering as a
	// plain user and so closing setup forever. Empty (the default) keeps the
	// previous behaviour: setup needs no token and registration is open.
	SetupToken string `yaml:"setup_token" env:"CALDAV_SETUP_TOKEN"`
}

// DSN returns the database connection string based on the driver
func (c *DatabaseConfig) DSN(dataDir string) string {
	if c.IsSQLite() {
		return filepath.Join(dataDir, "caldav.db")
	}
	// Quote each value per libpq rules so values with spaces, quotes or
	// backslashes don't break the key=value DSN.
	return fmt.Sprintf("host=%s port=%s user=%s password=%s dbname=%s sslmode=%s",
		quoteDSNValue(c.Host), quoteDSNValue(c.Port), quoteDSNValue(c.User),
		quoteDSNValue(c.Password), quoteDSNValue(c.Name), quoteDSNValue(c.SSLMode))
}

// quoteDSNValue wraps a libpq key=value DSN value in single quotes, escaping
// backslashes and single quotes.
func quoteDSNValue(v string) string {
	v = strings.ReplaceAll(v, "\\", "\\\\")
	v = strings.ReplaceAll(v, "'", "\\'")
	return "'" + v + "'"
}

// IsSQLite returns true if the driver is sqlite
func (c *DatabaseConfig) IsSQLite() bool {
	return c.Driver == "sqlite"
}

// IsPostgres returns true if the driver is postgres
func (c *DatabaseConfig) IsPostgres() bool {
	return c.Driver == "postgres"
}

// Load initialization the configuration from environment variables and an optional YAML file
func Load(configPath string) (*Config, error) {
	// 0. Load .env files if they exist. Load each separately and ignore its
	// error individually — godotenv.Load(".env", ".env.local") stops at the
	// first missing file, so a missing .env used to block .env.local entirely.
	_ = godotenv.Load(".env")
	_ = godotenv.Load(".env.local")

	// Set hardcoded defaults
	cfg := &Config{
		Server: ServerConfig{
			Host: "0.0.0.0",
			Port: "8080",
		},
		Database: DatabaseConfig{
			Driver:      "sqlite",
			Port:        "5432",
			Name:        "caldav",
			SSLMode:     "disable",
			AutoMigrate: true,
		},
		DataDir:  "./data",
		LogLevel: "info",
		// BaseURL deliberately has no default: "http://localhost:8080" was
		// wrong for every client that is not on the server itself, and was
		// handed out as the DAV server URL. Empty means "derive per request".
		SMTP: SMTPConfig{
			Port: "587",
		},
		JWT: JWTConfig{
			AccessExpiry:  10 * time.Minute,
			RefreshExpiry: 7 * 24 * time.Hour,
			ResetExpiry:   time.Hour,
		},
		RateLimit: RateLimitConfig{
			Enabled: true,
			// 5000/min per IP. The key is c.IP(), so every user behind one NAT
			// or reverse proxy shares a single bucket, and the web UI fires a
			// handful of API calls per page (the dashboard alone ~5). At 100
			// one household browsing while a DAV client synced was enough to
			// collect 429s. The global limiter is a flood guard, not a
			// brute-force control — that job belongs to the auth limiters
			// below, which stay tight.
			Requests: DefaultRateLimitRequests,
			Window:   time.Minute,
			// Per-IP allowance sits ABOVE the per-email allowance on purpose so
			// the tighter per-account control is reachable from one IP (and
			// behind a proxy). 20/min per IP still throttles one address
			// spraying many accounts while being friendly to shared/office NAT;
			// 10/min per email remains the tighter per-account brute-force /
			// mail-flood control.
			AuthIPRequests:    20,
			AuthEmailRequests: 10,
		},
		MCP: MCPConfig{
			Enabled: true,
			// 120/min per user: an assistant working through a request makes a
			// burst of tool calls, so a limit tuned for human clicking would
			// break normal use, while this still bounds a runaway loop.
			Requests: 120,
		},
		Alarms: AlarmConfig{
			CleanupInterval: DefaultAlarmCleanupInterval,
			AckRetention:    DefaultAlarmAckRetention,
		},
		Sync: SyncConfig{
			ChangeLogRetention: DefaultSyncChangeLogRetention,
		},
		Subscriptions: SubscriptionConfig{
			Enabled: true,
			// A minute of granularity is plenty when the shortest refresh
			// interval a user can pick is fifteen.
			WorkerInterval: time.Minute,
			MaxFailures:    5,
			MaxFeedSize:    5 * 1024 * 1024,
			FetchTimeout:   30 * time.Second,
			MaxPerUser:     20,
		},
		OAuth: OAuthConfig{
			Google: OAuthProviderConfig{
				Issuer: "https://accounts.google.com",
			},
			Microsoft: OAuthProviderConfig{
				Issuer: "https://login.microsoftonline.com/common/v2.0",
			},
		},
		TLS: TLSConfig{
			Enabled: false,
		},
		CORS: CORSConfig{
			Enabled:          false,
			AllowedOrigins:   []string{"*"},
			ExposeHeaders:    []string{"ETag", "DAV", "Allow", "Link"},
			AllowCredentials: false,
			MaxAge:           86400,
		},
		Security: SecurityConfig{
			Enabled:        true,
			HSTSEnabled:    false,
			HSTSMaxAge:     31536000,
			MaxRequestSize: DefaultMaxRequestSize,
			RequestTimeout: 30 * time.Second,
		},
	}

	// 1. Load from YAML file. A non-empty configPath is always an explicitly
	// requested file: resolveConfigPath in cmd/server only returns non-empty
	// for the --config flag / CALDAV_CONFIG_PATH / CALDAV_CONFIG_FILE and
	// returns "" for the implicit env-and-defaults case. An explicitly
	// requested file that is missing or unreadable must be a fatal error
	// rather than silently booting on defaults; only the implicit ("") case
	// may be absent without error.
	if configPath != "" {
		if _, err := os.Stat(configPath); err != nil {
			return nil, fmt.Errorf("config file %q was explicitly requested but cannot be read: %w", configPath, err)
		}
		file, err := os.Open(configPath)
		if err != nil {
			return nil, fmt.Errorf("failed to open config file: %w", err)
		}
		defer file.Close()

		decoder := yaml.NewDecoder(file)
		if err := decoder.Decode(cfg); err != nil {
			return nil, fmt.Errorf("failed to decode config file: %w", err)
		}
	}

	// 2. Override with environment variables
	// Note: We use env.Parse(cfg) which will only override if the env var is PRESENT
	// since we've removed envDefault from the struct tags.
	if err := env.Parse(cfg); err != nil {
		return nil, fmt.Errorf("failed to parse environment variables: %w", err)
	}

	// An unset JWT secret is left empty here on purpose: JWTManager.EnsureSecret
	// loads it from (or generates and persists it to) system_settings at startup,
	// so it survives restarts. Generating one here would shadow that and mint a
	// fresh secret every boot, invalidating all existing tokens.

	// The setup token is compared byte for byte, so a stray newline or space from
	// a secret file or CRLF env file would make it impossible to type. Trim it,
	// and refuse a value that was set but is only whitespace instead of silently
	// switching the guard off.
	if cfg.Registration.SetupToken != "" {
		cfg.Registration.SetupToken = strings.TrimSpace(cfg.Registration.SetupToken)
		if cfg.Registration.SetupToken == "" {
			return nil, fmt.Errorf("CALDAV_SETUP_TOKEN is set but empty after trimming whitespace; unset it or use a real token")
		}
	}

	// Auto-detect PostgreSQL mode
	if cfg.Database.Host != "" {
		cfg.Database.Driver = "postgres"
	}

	// Validation
	if cfg.Database.IsPostgres() {
		if cfg.Database.Host == "" || cfg.Database.User == "" || cfg.Database.Name == "" {
			return nil, fmt.Errorf("postgres driver requires host, user, and name to be set")
		}
	}

	// Clamp non-positive rate-limit thresholds back to their defaults. A
	// misconfigured 0 (or negative) value would otherwise reach Fiber's limiter
	// as Max<=0, which silently falls back to 5 — for the global limiter that
	// turns "0, i.e. unlimited?" into 5 requests a minute; for the auth
	// limiters it collapses BOTH
	// to 5/5 and resurrecting the IP-trips-first ordering bug (per-IP must stay
	// strictly above per-email so the per-email limiter is reachable). Mirror
	// the default literals from the defaults block above so an operator can't
	// accidentally disable the ordering guarantee.
	if cfg.RateLimit.Requests <= 0 {
		cfg.RateLimit.Requests = DefaultRateLimitRequests
	}
	if cfg.RateLimit.AuthIPRequests <= 0 {
		cfg.RateLimit.AuthIPRequests = 20
	}
	if cfg.RateLimit.AuthEmailRequests <= 0 {
		cfg.RateLimit.AuthEmailRequests = 10
	}
	if cfg.MCP.Requests <= 0 {
		cfg.MCP.Requests = 120
	}

	// Alarm acknowledgement cleanup: zero is meaningful for CleanupInterval
	// (job off), so only a negative value is corrected; retention has no "off".
	if cfg.Alarms.CleanupInterval < 0 {
		cfg.Alarms.CleanupInterval = DefaultAlarmCleanupInterval
	}
	if cfg.Alarms.AckRetention <= 0 {
		cfg.Alarms.AckRetention = DefaultAlarmAckRetention
	}
	// Zero keeps the change log forever (pruning off); only a negative value
	// is corrected.
	if cfg.Sync.ChangeLogRetention < 0 {
		cfg.Sync.ChangeLogRetention = DefaultSyncChangeLogRetention
	}

	// Subscription limits: a zero or negative value here would mean "no cap"
	// on an outbound-fetch feature, so mirror the defaults instead. Zero is
	// meaningful for WorkerInterval (disable the worker) and MaxFailures
	// (never auto-disable), so only NEGATIVE values are corrected for those.
	if cfg.Subscriptions.WorkerInterval < 0 {
		cfg.Subscriptions.WorkerInterval = time.Minute
	}
	if cfg.Subscriptions.MaxFailures < 0 {
		cfg.Subscriptions.MaxFailures = 5
	}
	if cfg.Subscriptions.MaxFeedSize <= 0 {
		cfg.Subscriptions.MaxFeedSize = 5 * 1024 * 1024
	}
	if cfg.Subscriptions.FetchTimeout <= 0 {
		cfg.Subscriptions.FetchTimeout = 30 * time.Second
	}
	if cfg.Subscriptions.MaxPerUser <= 0 {
		cfg.Subscriptions.MaxPerUser = 20
	}

	return cfg, nil
}

// Validate checks the configuration for errors and security issues
func (c *Config) Validate() error {
	var errs []string

	// An empty secret is allowed at validation time: JWTManager.EnsureSecret
	// fills it from system_settings (loading or generating+persisting) during
	// startup. Only reject an explicitly-provided secret that is insecure.
	if c.JWT.Secret != "" {
		if c.JWT.Secret == "change-me-in-production" {
			errs = append(errs, "CALDAV_JWT_SECRET must be set to a secure value (default value is insecure)")
		}
		if len(c.JWT.Secret) < 16 {
			errs = append(errs, "CALDAV_JWT_SECRET must be at least 16 characters")
		}
	}
	if c.SMTP.Host != "" && c.SMTP.User == "" && c.SMTP.Password != "" {
		// A password without a user would be ignored and the mail sent without
		// a login; a typo in CALDAV_SMTP_USER should not pass unnoticed.
		errs = append(errs, "CALDAV_SMTP_PASSWORD is set but CALDAV_SMTP_USER is empty: set the user too, or unset the password")
	}
	if c.BaseURL == "" {
		// Links in e-mails and OAuth redirect URIs cannot be derived from the
		// request: a forged Host header on forgot-password would mail the
		// victim a reset link pointing at the attacker (reset-link poisoning).
		if c.SMTP.Host != "" {
			errs = append(errs, "CALDAV_BASE_URL must be set when SMTP is configured (verification and password-reset e-mails link to it)")
		}
		if c.OAuth.anyProviderConfigured() {
			errs = append(errs, "CALDAV_BASE_URL must be set when an OAuth provider is configured (the redirect URI registered at the provider is built from it)")
		}
	} else if u, err := url.Parse(c.BaseURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		errs = append(errs, fmt.Sprintf("CALDAV_BASE_URL must be an absolute http(s) URL such as https://cal.example.com, got %q", c.BaseURL))
	}
	// /auth/setup has no stricter limiter than the global one, so a guessable
	// token could be brute-forced while setup is open.
	if c.Registration.SetupToken != "" && len(c.Registration.SetupToken) < 16 {
		errs = append(errs, "CALDAV_SETUP_TOKEN must be at least 16 characters")
	}

	// Fiber's CORS middleware panics when credentials are allowed together with
	// a wildcard origin. Fiber treats BOTH a literal "*" origin AND an empty
	// origin list as "allow all", so reject either combination here with a clear
	// message instead of crashing at startup (M15).
	if c.CORS.Enabled && c.CORS.AllowCredentials {
		if len(c.CORS.AllowedOrigins) == 0 {
			errs = append(errs, "CORS cannot combine AllowCredentials with an empty origin list (Fiber treats it as a wildcard); set explicit CALDAV_CORS_ALLOWED_ORIGINS")
		}
		for _, o := range c.CORS.AllowedOrigins {
			if o == "*" {
				errs = append(errs, `CORS cannot combine AllowCredentials with a wildcard origin "*"; set explicit CALDAV_CORS_ALLOWED_ORIGINS`)
				break
			}
		}
	}

	if c.TLS.Enabled {
		if c.TLS.CertFile == "" || c.TLS.KeyFile == "" {
			errs = append(errs, "CALDAV_TLS_CERT_FILE and CALDAV_TLS_KEY_FILE must be set when TLS is enabled")
		}
		// Basic file existence check
		if _, err := os.Stat(c.TLS.CertFile); err != nil && !os.IsNotExist(err) {
			// Don't fail if file doesn't exist yet (might be generated), but fail on permission errors
			errs = append(errs, fmt.Sprintf("Cannot access TLS cert file: %v", err))
		}
	}

	if c.Alarms.AckRetention > 0 && c.Alarms.AckRetention < AlarmAckRetentionFloor {
		errs = append(errs, fmt.Sprintf("CALDAV_ALARMS_ACK_RETENTION must be at least %dh",
			AlarmAckRetentionFloor/time.Hour))
	}

	if c.Sync.ChangeLogRetention > 0 && c.Sync.ChangeLogRetention < SyncChangeLogRetentionFloor {
		errs = append(errs, fmt.Sprintf("CALDAV_SYNC_CHANGE_LOG_RETENTION must be 0 or at least %dh",
			SyncChangeLogRetentionFloor/time.Hour))
	}

	if len(errs) > 0 {
		return fmt.Errorf("configuration errors:\n  - %s", strings.Join(errs, "\n  - "))
	}
	return nil
}
