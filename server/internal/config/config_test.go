package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// clearConfigEnv unsets every CALDAV_* variable for the rest of the test and
// restores them afterwards (t.Setenv records the old value), so Load sees
// only what the test sets and no test leaks its environment into the next
// (#277, finding 13). os.Clearenv was used before: it also dropped PATH and
// HOME and restored nothing.
func clearConfigEnv(t *testing.T) {
	t.Helper()
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "CALDAV_") {
			t.Setenv(k, "")
			_ = os.Unsetenv(k)
		}
	}
}

func TestLoadDefaults(t *testing.T) {
	clearConfigEnv(t)

	cfg, err := Load("")
	assert.NoError(t, err)

	assert.Equal(t, "0.0.0.0", cfg.Server.Host)
	assert.Equal(t, "8080", cfg.Server.Port)
	assert.Equal(t, "sqlite", cfg.Database.Driver)
	assert.Equal(t, "./data", cfg.DataDir)
	assert.Equal(t, "info", cfg.LogLevel)
	// No base_url default: an unset value is derived per request, which is
	// right for every client, where "http://localhost:8080" was right for none.
	assert.Equal(t, "", cfg.BaseURL)
	assert.False(t, cfg.TrustForwardedHeaders)
}

func TestLoadEnvOverrides(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("CALDAV_SERVER_PORT", "9090")
	t.Setenv("CALDAV_DB_HOST", "localhost")
	t.Setenv("CALDAV_DB_USER", "postgres")
	t.Setenv("CALDAV_DB_NAME", "testdb")

	cfg, err := Load("")
	assert.NoError(t, err)

	assert.Equal(t, "9090", cfg.Server.Port)
	assert.Equal(t, "postgres", cfg.Database.Driver) // Auto-detected
	assert.Equal(t, "localhost", cfg.Database.Host)
	assert.Equal(t, "postgres", cfg.Database.User)
	assert.Equal(t, "testdb", cfg.Database.Name)
}

func TestLoadYAML(t *testing.T) {
	clearConfigEnv(t)
	yamlContent := `
server:
  port: "7070"
database:
  driver: "sqlite"
data_dir: "/tmp/data"
`
	tmpfile, err := os.CreateTemp("", "config.yaml")
	assert.NoError(t, err)
	defer os.Remove(tmpfile.Name())

	_, err = tmpfile.Write([]byte(yamlContent))
	assert.NoError(t, err)
	tmpfile.Close()

	cfg, err := Load(tmpfile.Name())
	assert.NoError(t, err)

	assert.Equal(t, "7070", cfg.Server.Port)
	assert.Equal(t, "sqlite", cfg.Database.Driver)
	assert.Equal(t, "/tmp/data", cfg.DataDir)

	// Env override YAML
	t.Setenv("CALDAV_SERVER_PORT", "6060")
	cfg, err = Load(tmpfile.Name())
	assert.NoError(t, err)
	assert.Equal(t, "6060", cfg.Server.Port)
}

func TestLoadExplicitMissingConfigIsFatal(t *testing.T) {
	clearConfigEnv(t)

	// A non-empty configPath is always explicitly requested (via --config /
	// CALDAV_CONFIG_PATH / CALDAV_CONFIG_FILE). A missing explicit file must
	// be a fatal error rather than silently booting on defaults.
	missing := filepath.Join(t.TempDir(), "does-not-exist.yaml")
	cfg, err := Load(missing)
	assert.Error(t, err)
	assert.Nil(t, cfg)
	assert.Contains(t, err.Error(), "explicitly requested")

	// The implicit case ("") must still boot on defaults without error.
	cfg, err = Load("")
	assert.NoError(t, err)
	assert.NotNil(t, cfg)
}

func TestValidation(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("CALDAV_DB_DRIVER", "postgres")
	// Missing host, user, name

	_, err := Load("")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "postgres driver requires host, user, and name")
}

// CALDAV_SETUP_TOKEN feeds Registration.SetupToken; unset means "no token", the
// open behaviour every existing deployment has today.
func TestLoadSetupToken(t *testing.T) {
	clearConfigEnv(t)
	cfg, err := Load("")
	assert.NoError(t, err)
	assert.Empty(t, cfg.Registration.SetupToken, "default: no setup token")

	t.Setenv("CALDAV_SETUP_TOKEN", "s3cret-token-long-enough")
	cfg, err = Load("")
	assert.NoError(t, err)
	assert.Equal(t, "s3cret-token-long-enough", cfg.Registration.SetupToken)
}

func TestLoadSetupToken_TrimsWhitespace(t *testing.T) {
	clearConfigEnv(t)
	// A trailing newline from a secret file must not make the token untypeable.
	t.Setenv("CALDAV_SETUP_TOKEN", "s3cret-token-long-enough\r\n")
	cfg, err := Load("")
	assert.NoError(t, err)
	assert.Equal(t, "s3cret-token-long-enough", cfg.Registration.SetupToken)
}

func TestLoadSetupToken_WhitespaceOnlyIsAnError(t *testing.T) {
	clearConfigEnv(t)
	// Switching the guard off silently would be worse than refusing to start.
	t.Setenv("CALDAV_SETUP_TOKEN", "   ")
	_, err := Load("")
	assert.Error(t, err)
}

func TestValidate_SetupTokenMinimumLength(t *testing.T) {
	cfg := &Config{BaseURL: "http://localhost:8080", Registration: RegistrationConfig{SetupToken: "admin"}}
	assert.ErrorContains(t, cfg.Validate(), "CALDAV_SETUP_TOKEN must be at least 16 characters")

	cfg.Registration.SetupToken = "0123456789abcdef"
	assert.NoError(t, cfg.Validate())

	cfg.Registration.SetupToken = ""
	assert.NoError(t, cfg.Validate(), "empty = guard off, always valid")
}
