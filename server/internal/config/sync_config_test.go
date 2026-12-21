package config

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// TestSyncChangeLogRetention (#268): default 90 days, env override, 0 = off,
// negative = default, a positive value below a day refused.
func TestSyncChangeLogRetention(t *testing.T) {
	t.Cleanup(os.Clearenv)
	os.Clearenv()
	cfg, err := Load("")
	assert.NoError(t, err)
	assert.Equal(t, 2160*time.Hour, cfg.Sync.ChangeLogRetention)

	for value, want := range map[string]time.Duration{"720h": 720 * time.Hour, "0": 0, "-1h": 2160 * time.Hour} {
		os.Setenv("CALDAV_SYNC_CHANGE_LOG_RETENTION", value)
		cfg, err = Load("")
		assert.NoError(t, err)
		assert.Equal(t, want, cfg.Sync.ChangeLogRetention, value)
	}

	valid := func(r time.Duration) error {
		return (&Config{BaseURL: "http://localhost:8080", Sync: SyncConfig{ChangeLogRetention: r}}).Validate()
	}
	assert.NoError(t, valid(0))
	assert.NoError(t, valid(24*time.Hour))
	assert.ErrorContains(t, valid(23*time.Hour), "CALDAV_SYNC_CHANGE_LOG_RETENTION must be 0 or at least 24h")
}
