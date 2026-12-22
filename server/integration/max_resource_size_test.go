//go:build integration

package integration_test

import (
	"bufio"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jherrma/caldav-server/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCardDAVMaxResourceSizeFollowsConfig (#280): address books advertise the
// configured security.max_request_size as CARDDAV:max-resource-size, and that
// is the size a PUT is really held to. The property was always 10 MB before.
func TestCardDAVMaxResourceSizeFollowsConfig(t *testing.T) {
	for name, limit := range map[string]int{
		"below the default": 64 * 1024,
		"above the default": 11 * 1024 * 1024,
	} {
		t.Run(name, func(t *testing.T) {
			base, shutdown := bootServerWithConfig(t, func(cfg *config.Config) {
				cfg.Security.MaxRequestSize = int64(limit)
			})
			t.Cleanup(shutdown)

			const email, pass = "size@example.test", "SizeSecret!123"
			registerOn(t, base, email, pass, "Size User")
			auth := "Basic " + base64.StdEncoding.EncodeToString([]byte(email+":"+pass))
			var me struct {
				Data struct {
					Username string `json:"username"`
				} `json:"data"`
			}
			require.Equal(t, http.StatusOK,
				callOn(t, base, http.MethodGet, "/api/v1/users/me", loginTokenOn(t, base, email, pass), nil, nil, &me))
			home := "/dav/" + me.Data.Username + "/addressbooks/"
			book := home + "sized/"

			dav := func(method, path, body string, headers map[string]string) (int, string) {
				t.Helper()
				req, err := http.NewRequest(method, base+path, strings.NewReader(body))
				require.NoError(t, err)
				req.Header.Set("Authorization", auth)
				for k, v := range headers {
					req.Header.Set(k, v)
				}
				resp, err := httpClient.Do(req)
				require.NoError(t, err)
				defer resp.Body.Close()
				raw, err := io.ReadAll(resp.Body)
				require.NoError(t, err)
				return resp.StatusCode, string(raw)
			}

			status, out := dav("MKCOL", book, `<mkcol xmlns="DAV:" xmlns:C="urn:ietf:params:xml:ns:carddav"><set><prop>`+
				`<resourcetype><collection/><C:addressbook/></resourcetype><displayname>Sized</displayname>`+
				`</prop></set></mkcol>`, map[string]string{"Content-Type": "application/xml"})
			require.Equal(t, http.StatusCreated, status, out)

			// The book itself and the home listing are answered by different code.
			for depth, path := range map[string]string{"0": book, "1": home} {
				status, out = dav("PROPFIND", path, `<propfind xmlns="DAV:"><prop>`+
					`<max-resource-size xmlns="urn:ietf:params:xml:ns:carddav"/></prop></propfind>`,
					map[string]string{"Depth": depth, "Content-Type": "application/xml"})
				require.Equal(t, http.StatusMultiStatus, status, out)
				assert.Containsf(t, out, fmt.Sprintf(">%d</", limit), "PROPFIND Depth %s on %s", depth, path)
			}

			// A contact of exactly the advertised size is stored.
			head := "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:sized\r\nFN:Sized\r\nN:Sized;;;;\r\nNOTE:"
			tail := "\r\nEND:VCARD\r\n"
			card := head + strings.Repeat("x", limit-len(head)-len(tail)) + tail
			status, out = dav(http.MethodPut, book+"sized.vcf", card, map[string]string{"Content-Type": "text/vcard"})
			assert.Equal(t, http.StatusCreated, status, out)

			// One byte more is refused. Only the headers are sent: the server
			// answers from Content-Length and closes, which would reset a
			// client still writing the body before it could read the 413.
			addr := strings.TrimPrefix(base, "http://")
			conn, err := net.Dial("tcp", addr)
			require.NoError(t, err)
			defer conn.Close()
			require.NoError(t, conn.SetDeadline(time.Now().Add(10*time.Second)))
			_, err = fmt.Fprintf(conn, "PUT %sover.vcf HTTP/1.1\r\nHost: %s\r\nAuthorization: %s\r\n"+
				"Content-Type: text/vcard\r\nContent-Length: %d\r\n\r\n", book, addr, auth, limit+1)
			require.NoError(t, err)
			resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			assert.Equal(t, http.StatusRequestEntityTooLarge, resp.StatusCode)
		})
	}
}
