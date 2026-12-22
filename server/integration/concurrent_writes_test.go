//go:build integration

package integration_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestConcurrentContactDeletes (#291): several users creating and deleting
// contacts at the same time, each in an address book of their own, never get
// an error. On SQLite the delete's transaction reads before it writes, and
// used to answer 500 "database is locked" when another request wrote in
// between.
func TestConcurrentContactDeletes(t *testing.T) {
	const users, rounds = 4, 50
	type account struct{ token, contacts string }
	accounts := make([]account, users)
	for i := range accounts {
		token := registerAndLogin(t, fmt.Sprintf("concurrent-delete-%d@example.test", i), "ConcurrentPass!123", "Concurrent")
		_, book := createAddressBook(t, token, "Concurrent")
		accounts[i] = account{token, "/addressbooks/" + book + "/contacts"}
	}

	failures := make(chan string, 2*users*rounds)
	var wg sync.WaitGroup
	for i, a := range accounts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := range rounds {
				name := fmt.Sprintf("Contact %d-%d", i, n)
				status, body := restCall(t, http.MethodPost, a.contacts, a.token, map[string]any{"formatted_name": name, "given_name": name})
				var contact struct {
					ID string `json:"id"`
				}
				if status != http.StatusCreated || json.Unmarshal(body, &contact) != nil || contact.ID == "" {
					failures <- fmt.Sprintf("create %s: %d %s", name, status, body)
					continue
				}
				if status, body = restCall(t, http.MethodDelete, a.contacts+"/"+contact.ID, a.token, nil); status != http.StatusNoContent {
					failures <- fmt.Sprintf("delete %s: %d %s", name, status, body)
				}
			}
		}()
	}
	wg.Wait()
	close(failures)
	var failed []string
	for f := range failures {
		failed = append(failed, f)
	}
	require.Emptyf(t, failed, "%d of %d requests failed", len(failed), 2*users*rounds)

	for _, a := range accounts {
		var list struct {
			Total int `json:"Total"`
		}
		require.Equal(t, http.StatusOK, doJSONRaw(t, http.MethodGet, a.contacts, a.token, nil, &list))
		assert.Zero(t, list.Total, "every contact is deleted")
	}
}
