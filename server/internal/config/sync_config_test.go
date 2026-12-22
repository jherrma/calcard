package config

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSyncChangeLogRetention (#268): default 90 days, env override, 0 = off,
// negative = default, a value that is no duration refused by Load, a
// positive value below a day refused by Validate.
func TestSyncChangeLogRetention(t *testing.T) {
	clearConfigEnv(t)
	cfg, err := Load("")
	require.NoError(t, err)
	assert.Equal(t, 2160*time.Hour, cfg.Sync.ChangeLogRetention)

	for value, want := range map[string]time.Duration{"720h": 720 * time.Hour, "0": 0, "-1h": 2160 * time.Hour} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("CALDAV_SYNC_CHANGE_LOG_RETENTION", value)
			cfg, err := Load("")
			require.NoError(t, err)
			assert.Equal(t, want, cfg.Sync.ChangeLogRetention)
		})
	}

	t.Run("not a duration", func(t *testing.T) {
		t.Setenv("CALDAV_SYNC_CHANGE_LOG_RETENTION", "ninety days")
		_, err := Load("")
		assert.ErrorContains(t, err, `field "ChangeLogRetention"`)
		assert.ErrorContains(t, err, `invalid duration "ninety days"`)
	})

	valid := func(r time.Duration) error {
		return (&Config{BaseURL: "http://localhost:8080", Sync: SyncConfig{ChangeLogRetention: r}}).Validate()
	}
	assert.NoError(t, valid(0))
	assert.NoError(t, valid(24*time.Hour))
	assert.EqualError(t, valid(23*time.Hour), "configuration errors:\n  - CALDAV_SYNC_CHANGE_LOG_RETENTION must be 0 or at least 24h")
}
