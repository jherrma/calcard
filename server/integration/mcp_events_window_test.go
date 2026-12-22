//go:build integration

package integration_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestMCPGetEventsOpenWindow (#293): get_events without start and/or end reads
// that side unbounded, against the real database (SQLite or PostgreSQL). It
// used to answer an empty list whenever end was missing. REST without `end`
// still answers an empty list.
func TestMCPGetEventsOpenWindow(t *testing.T) {
	jwt, _ := registerAndLoginFull(t, "mcp-window@example.com", "MCPpassword123!", "MCP Window")
	token := mcpToken(t, jwt, "window client")
	_, calUUID := createCalendar(t, jwt, "MCP Window calendar", "#3b82f6")
	create := func(body map[string]any) {
		t.Helper()
		require.Equal(t, http.StatusCreated, doJSONRaw(t, http.MethodPost, "/calendars/"+calUUID+"/events", jwt, body, nil))
	}
	create(map[string]any{"summary": "Late", "start": "2032-03-01T09:00:00Z", "end": "2032-03-01T10:00:00Z"})
	create(map[string]any{"summary": "Early", "start": "2001-03-01T09:00:00Z", "end": "2001-03-01T10:00:00Z"})
	create(map[string]any{"summary": "Weekly", "start": "2031-01-01T09:00:00Z", "end": "2031-01-01T10:00:00Z",
		"recurrence": map[string]any{"frequency": "WEEKLY", "count": 3}})

	get := func(window map[string]any) ([]string, map[string]any) {
		t.Helper()
		window["calendar_id"] = calUUID
		payload, isErr := mcpTool(t, token, "get_events", window)
		require.False(t, isErr, "get_events: %v", payload)
		found := []string{}
		for _, raw := range payload["events"].([]any) {
			ev := raw.(map[string]any)
			found = append(found, ev["title"].(string)+" "+ev["start"].(string)[:10])
		}
		return found, payload
	}

	all := []string{"Early 2001-03-01", "Weekly 2031-01-01", "Weekly 2031-01-08", "Weekly 2031-01-15", "Late 2032-03-01"}
	for _, tc := range []struct {
		name   string
		window map[string]any
		want   []string
	}{
		{"NoBounds", map[string]any{}, all},
		{"StartOnly", map[string]any{"start": "2031-01-08"}, all[2:]},
		{"EndOnly", map[string]any{"end": "2031-01-08T09:00:00Z"}, all[:2]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, payload := get(tc.window)
			assert.Equal(t, tc.want, got)
			assert.NotContains(t, payload, "truncated")
		})
	}

	t.Run("RESTWithoutEndStaysEmpty", func(t *testing.T) {
		for _, query := range []string{"", "?start=2000-01-01T00:00:00Z", "?expand=false"} {
			assert.Empty(t, listEvents(t, jwt, calUUID, query), "query %q", query)
		}
		assert.Len(t, listEvents(t, jwt, calUUID, "?end=2031-01-08T09:00:00Z"), 2, "end alone reads from the beginning")
	})

	t.Run("EndlessSeriesIsCutAt200", func(t *testing.T) {
		create(map[string]any{"summary": "Daily", "start": "2031-01-01T06:00:00Z", "end": "2031-01-01T06:30:00Z",
			"recurrence": map[string]any{"frequency": "DAILY"}})
		got, payload := get(map[string]any{})
		require.Len(t, got, 200)
		assert.Equal(t, []string{"Early 2001-03-01", "Daily 2031-01-01", "Weekly 2031-01-01", "Daily 2031-01-02"}, got[:4])
		assert.Equal(t, true, payload["truncated"])

		got, _ = get(map[string]any{"start": "2032-03-01T00:00:00Z"})
		require.Len(t, got, 200)
		assert.Equal(t, []string{"Daily 2032-03-01", "Late 2032-03-01", "Daily 2032-03-02"}, got[:3])
	})
}
