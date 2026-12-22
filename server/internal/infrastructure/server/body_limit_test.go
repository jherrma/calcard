package server

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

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

	// A raw connection, not http.Post: the server answers 413 as soon as it
	// has read the headers and closes the connection while the body is still
	// being written, so net/http's client often reports "connection reset by
	// peer" instead of the response. Here the body is written in its own
	// goroutine (its write error ignored) and the answer read independently.
	post := func(size int64) int {
		t.Helper()
		conn, err := net.Dial("tcp", addr)
		require.NoError(t, err)
		defer conn.Close()
		require.NoError(t, conn.SetDeadline(time.Now().Add(30*time.Second)))

		_, err = fmt.Fprintf(conn, "POST /api/v1/auth/login HTTP/1.1\r\nHost: %s\r\n"+
			"Content-Type: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n", addr, size)
		require.NoError(t, err)
		written := make(chan struct{})
		go func() {
			defer close(written)
			_, _ = io.CopyN(conn, zeroReader{}, size)
		}()

		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		require.NoError(t, err)
		_ = resp.Body.Close()
		_ = conn.Close() // unblocks a writer the server stopped reading from
		<-written
		return resp.StatusCode
	}

	assert.Equal(t, http.StatusRequestEntityTooLarge, post(config.DefaultMaxRequestSize+1),
		"one byte over the default cap is refused")
	assert.NotEqual(t, http.StatusRequestEntityTooLarge, post(config.DefaultMaxRequestSize),
		"a body of exactly the cap is accepted (and then refused as bad JSON)")
}

// zeroReader is an endless source of zero bytes.
type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}
