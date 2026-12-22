package webdav

import (
	"testing"

	"github.com/jherrma/caldav-server/internal/config"
	"github.com/jherrma/caldav-server/internal/domain/addressbook"
	"github.com/stretchr/testify/assert"
)

// TestMapAddressBookAdvertisesRealMaxResourceSize is the regression test for
// #45: the advertised CARDDAV:max-resource-size must reflect what the server
// actually accepts (the global request cap, 10MB by default), not the old 100KB fiction
// that made spec-honoring clients pre-reject any contact with a photo.
func TestMapAddressBookAdvertisesRealMaxResourceSize(t *testing.T) {
	b := NewCardDAVBackend(nil, nil, nil)
	ab := &addressbook.AddressBook{Name: "Personal", Path: "personal"}

	got := b.mapAddressBook("testuser", ab, false)

	// The server's fallback body cap is config.DefaultMaxRequestSize
	// (TestDefaultBodyLimit in infrastructure/server pins that it is enforced).
	assert.Equal(t, config.DefaultMaxRequestSize, got.MaxResourceSize,
		"advertised max-resource-size must match the server's real request cap")
	assert.Equal(t, int64(10*1024*1024), got.MaxResourceSize, "the documented default is 10 MB")

	// A configured cap replaces the default (#280).
	b.WithMaxResourceSize(4096)
	assert.Equal(t, int64(4096), b.mapAddressBook("testuser", ab, false).MaxResourceSize)
}
