package server

import (
	"bytes"
	"context"
	"net/http"
	"testing"

	"github.com/jherrma/caldav-server/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDefaultBodyLimit pins the request body cap a server gets without a
// configured security.max_request_size (#277, finding 6): 10 MB, the size
// CONFIGURATION.md documents and CardDAV advertises as max-resource-size.
func TestDefaultBodyLimit(t *testing.T) {
	require.Equal(t, int64(10*1024*1024), config.DefaultMaxRequestSize)
	s := newBackgroundTestServer(t, config.AlarmConfig{}, config.SubscriptionConfig{})
	// Over a real socket: fiber's app.Test reports an oversized body as an
	// error instead of the 413 a client receives.
	addr, err := s.Start("127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Shutdown(context.Background()) })

	post := func(size int64) int {
		t.Helper()
		resp, err := http.Post("http://"+addr+"/api/v1/auth/login", "application/json", bytes.NewReader(make([]byte, size)))
		require.NoError(t, err)
		defer resp.Body.Close()
		return resp.StatusCode
	}

	assert.Equal(t, http.StatusRequestEntityTooLarge, post(config.DefaultMaxRequestSize+1),
		"one byte over the default cap is refused")
	assert.NotEqual(t, http.StatusRequestEntityTooLarge, post(config.DefaultMaxRequestSize),
		"a body of exactly the cap is accepted (and then refused as bad JSON)")
}
