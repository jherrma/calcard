package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestConfig_Validate(t *testing.T) {
	tests := []struct {
		name    string
		config  Config
		wantErr bool
		errMsg  string
	}{
		{
			name: "Valid configuration (SQLite)",
			config: Config{
				BaseURL: "http://localhost:8080",
				JWT: JWTConfig{
					Secret: "secure-secret-16",
				},
				Database: DatabaseConfig{
					Driver: "sqlite",
				},
			},
			wantErr: false,
		},
		{
			name: "Valid configuration (Postgres)",
			config: Config{
				BaseURL: "http://localhost:8080",
				JWT: JWTConfig{
					Secret: "secure-secret-16",
				},
				Database: DatabaseConfig{
					Driver: "postgres",
					Host:   "db",
					User:   "caldav",
					Name:   "caldav",
				},
			},
			wantErr: false,
		},
		{
			// Empty means "derive from the request" for URLs returned to the
			// caller, so it is valid on its own.
			name: "Empty BaseURL without SMTP or OAuth",
			config: Config{
				BaseURL: "",
				JWT: JWTConfig{
					Secret: "secure-secret-16",
				},
			},
			wantErr: false,
		},
		{
			// E-mailed links must never come from a request's Host header.
			name: "Empty BaseURL with SMTP",
			config: Config{
				SMTP: SMTPConfig{Host: "smtp.example.com"},
			},
			wantErr: true,
			errMsg:  "CALDAV_BASE_URL must be set when SMTP is configured",
		},
		{
			name: "Empty BaseURL with an OAuth provider",
			config: Config{
				OAuth: OAuthConfig{Custom: OAuthProviderConfig{ClientID: "id", ClientSecret: "secret"}},
			},
			wantErr: true,
			errMsg:  "CALDAV_BASE_URL must be set when an OAuth provider is configured",
		},
		{
			name: "BaseURL without scheme",
			config: Config{
				BaseURL: "nas.local:8751",
			},
			wantErr: true,
			errMsg:  "CALDAV_BASE_URL must be an absolute http(s) URL such as https://cal.example.com, got \"nas.local:8751\"",
		},
		{
			name: "BaseURL with a non-http scheme",
			config: Config{
				BaseURL: "ftp://nas.local",
			},
			wantErr: true,
			errMsg:  "CALDAV_BASE_URL must be an absolute http(s) URL such as https://cal.example.com, got \"ftp://nas.local\"",
		},
		{
			name: "Insecure JWT Secret (default)",
			config: Config{
				BaseURL: "http://localhost:8080",
				JWT: JWTConfig{
					Secret: "change-me-in-production",
				},
			},
			wantErr: true,
			errMsg:  "CALDAV_JWT_SECRET must be set to a secure value (default value is insecure)",
		},
		{
			name: "Insecure JWT Secret (too short)",
			config: Config{
				BaseURL: "http://localhost:8080",
				JWT: JWTConfig{
					Secret: "short",
				},
			},
			wantErr: true,
			errMsg:  "CALDAV_JWT_SECRET must be at least 16 characters",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.config.Validate()
			if tt.wantErr {
				// Each case is refused for its own reason (#277, finding 13).
				assert.ErrorContains(t, err, tt.errMsg)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}
