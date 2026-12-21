package http

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/jherrma/caldav-server/internal/infrastructure/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHealthHandler_Liveness(t *testing.T) {
	app, _, _ := setupTestApp(t)

	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	assert.Equal(t, fiber.StatusOK, resp.StatusCode)

	var respData struct {
		Status string `json:"status"`
	}
	err = json.NewDecoder(resp.Body).Decode(&respData)
	require.NoError(t, err)
	assert.Equal(t, "ok", respData.Status)
}

func TestHealthHandler_Readiness(t *testing.T) {
	app, _, _ := setupTestApp(t)

	req := httptest.NewRequest(http.MethodGet, "/ready", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	assert.Equal(t, fiber.StatusOK, resp.StatusCode)

	var respData struct {
		Status string `json:"status"`
		Data   struct {
			Checks map[string]string `json:"checks"`
		} `json:"data"`
	}
	err = json.NewDecoder(resp.Body).Decode(&respData)
	require.NoError(t, err)
	assert.Equal(t, "ok", respData.Status)
	assert.Equal(t, "ok", respData.Data.Checks["database"])
}

// pingFailingDB is a database whose Ping fails, as when the server lost its
// connection: the readiness probe must then answer 503 (#277, finding 6).
type pingFailingDB struct{ database.Database }

func (pingFailingDB) Ping() error { return errors.New("connection refused") }

func TestHealthHandler_ReadinessDegraded(t *testing.T) {
	app := fiber.New()
	app.Get("/ready", NewHealthHandler(pingFailingDB{}).Readiness)

	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/ready", nil))
	require.NoError(t, err)
	assert.Equal(t, fiber.StatusServiceUnavailable, resp.StatusCode)

	var respData struct {
		Status string `json:"status"`
		Data   struct {
			Checks map[string]string `json:"checks"`
		} `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&respData))
	assert.Equal(t, "degraded", respData.Status)
	assert.Equal(t, map[string]string{"database": "failed"}, respData.Data.Checks)
}
