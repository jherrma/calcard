package webdav

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/jherrma/caldav-server/internal/adapter/repository"
	"github.com/jherrma/caldav-server/internal/domain/calendar"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPrunedSyncTokenIsValidSyncTokenError (#268, finding 6): once the change
// log is pruned past a client's token, its sync-collection REPORT is the 403
// valid-sync-token of any unknown token, and an initial sync hands out the
// current token, which still works.
func TestPrunedSyncTokenIsValidSyncTokenError(t *testing.T) {
	f := newQueryCountFixture(t)
	cal, first := f.seedCalendar(t, f.user, "pruned", 3)
	require.NoError(t, f.db.Model(&calendar.SyncChangeLog{}).Where("calendar_id = ?", cal.ID).Update("created_at", time.Now().AddDate(-1, 0, 0)).Error)
	n, err := repository.NewCalendarRepository(f.db).PruneChangeLog(context.Background(), time.Now().AddDate(0, -1, 0))
	require.NoError(t, err)
	require.Equal(t, int64(3), n)

	url := "/dav/qcuser/calendars/pruned/"
	status, body, _ := f.do(t, "REPORT", url, "", syncBody(first))
	assert.Equal(t, http.StatusForbidden, status)
	assert.Contains(t, body, "valid-sync-token")

	status, body, _ = f.do(t, "REPORT", url, "", syncBody(""))
	require.Equal(t, http.StatusMultiStatus, status)
	var current calendar.Calendar
	require.NoError(t, f.db.First(&current, cal.ID).Error)
	assert.Contains(t, body, current.SyncToken)
	status, _, _ = f.do(t, "REPORT", url, "", syncBody(current.SyncToken))
	assert.Equal(t, http.StatusMultiStatus, status)
}
