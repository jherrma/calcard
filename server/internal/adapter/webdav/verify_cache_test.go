package webdav

import (
	"bytes"
	"context"
	"encoding/base64"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	authadapter "github.com/jherrma/caldav-server/internal/adapter/auth"
	"github.com/jherrma/caldav-server/internal/adapter/repository"
	"github.com/jherrma/caldav-server/internal/config"
	"github.com/jherrma/caldav-server/internal/domain/user"
	"github.com/jherrma/caldav-server/internal/infrastructure/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
)

// countingCache is a verifyCache whose bcrypt comparisons are counted.
func countingCache(ttl time.Duration, max int) (*verifyCache, *atomic.Int64) {
	c := newVerifyCache(ttl, max)
	var n atomic.Int64
	c.compare = func(hash, password []byte) error {
		n.Add(1)
		return bcrypt.CompareHashAndPassword(hash, password)
	}
	return c, &n
}

func minHash(t *testing.T, password string) string {
	t.Helper()
	h, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	require.NoError(t, err)
	return string(h)
}

func TestVerifyCacheRemembersOnlySuccesses(t *testing.T) {
	c, compares := countingCache(time.Minute, 10)
	hash := minHash(t, "right")

	assert.False(t, c.matches(hash, "wrong"))
	assert.False(t, c.matches(hash, "wrong"))
	assert.Equal(t, int64(2), compares.Load(), "a failure must pay bcrypt every time")

	assert.True(t, c.matches(hash, "right"))
	assert.True(t, c.matches(hash, "right"))
	assert.True(t, c.cached(hash, "right"))
	assert.Equal(t, int64(3), compares.Load(), "a verified pair is answered from the cache")

	assert.False(t, c.matches(hash, "wrong"), "a cached success never answers another password")
	other := minHash(t, "right")
	assert.False(t, c.cached(other, "right"), "a new hash of the same password is a new key")
}

func TestVerifyCacheExpires(t *testing.T) {
	c, compares := countingCache(time.Minute, 10)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	c.now = func() time.Time { return now }
	hash := minHash(t, "pw")

	require.True(t, c.matches(hash, "pw"))
	now = now.Add(59 * time.Second)
	require.True(t, c.matches(hash, "pw"))
	assert.Equal(t, int64(1), compares.Load())

	now = now.Add(time.Second)
	assert.False(t, c.cached(hash, "pw"), "an entry is gone at its TTL")
	require.True(t, c.matches(hash, "pw"))
	assert.Equal(t, int64(2), compares.Load())
}

func TestVerifyCacheIsBounded(t *testing.T) {
	c, _ := countingCache(time.Minute, 3)
	for i := 0; i < 10; i++ {
		c.remember("hash", string(rune('a'+i)))
		assert.LessOrEqual(t, len(c.entries), 3)
	}
	assert.True(t, c.cached("hash", "j"), "the newest entry survives a full sweep")
}

func TestVerifyCacheDisabledWithoutTTL(t *testing.T) {
	c, compares := countingCache(0, 10)
	hash := minHash(t, "pw")
	require.True(t, c.matches(hash, "pw"))
	require.True(t, c.matches(hash, "pw"))
	assert.Equal(t, int64(2), compares.Load())
	assert.False(t, c.cached(hash, "pw"))
}

func TestVerifyCacheKeysDifferPerProcess(t *testing.T) {
	a, b := newVerifyCache(time.Minute, 10), newVerifyCache(time.Minute, 10)
	assert.NotEqual(t, a.mac("h", "p"), b.mac("h", "p"))
	assert.NotEqual(t, a.mac("h", "p"), a.mac("h\x00p", ""), "the separator keeps hash and password apart")
}

// cachedAuthApp is setupTestApp with access to the handler, so the test can
// count the bcrypt comparisons its verification cache runs.
func cachedAuthApp(t testing.TB, ttl time.Duration) (*fiber.App, database.Database, *atomic.Int64) {
	t.Helper()
	cfg := &config.Config{DataDir: t.TempDir(), Database: config.DatabaseConfig{Driver: "sqlite"}, JWT: config.JWTConfig{Secret: "test-secret"}}
	db, err := database.New(cfg)
	require.NoError(t, err)
	require.NoError(t, db.Migrate(database.Models()...))
	t.Cleanup(func() { _ = db.Close() })

	app := fiber.New(fiber.Config{RequestMethods: append(fiber.DefaultMethods, "PROPFIND", "REPORT")})
	userRepo := repository.NewUserRepository(db.DB())
	h := NewHandler(
		NewCalDAVBackend(repository.NewCalendarRepository(db.DB()), userRepo, repository.NewCalendarShareRepository(db.DB())),
		NewCardDAVBackend(repository.NewAddressBookRepository(db.DB()), userRepo, repository.NewAddressBookShareRepository(db.DB())),
		userRepo,
		repository.NewAppPasswordRepository(db.DB()),
		repository.NewCalDAVCredentialRepository(db.DB()),
		repository.NewCardDAVCredentialRepository(db.DB()),
		authadapter.NewJWTManager(&cfg.JWT),
	)
	cache, compares := countingCache(ttl, verifyCacheMaxEntries)
	h.verify = cache
	app.Group("/dav", h.Authenticate()).All("/*", h.Handler())
	return app, db, compares
}

// TestBasicAuthVerificationCache (#268, finding 1): a client repeating one
// credential pays bcrypt once, while revoking it, changing the password or
// deactivating the account takes effect on the very next request.
func TestBasicAuthVerificationCache(t *testing.T) {
	app, db, compares := cachedAuthApp(t, verifyCacheTTL)
	ctx := context.Background()
	userRepo := repository.NewUserRepository(db.DB())
	appPwdRepo := repository.NewAppPasswordRepository(db.DB())
	credRepo := repository.NewCalDAVCredentialRepository(db.DB())

	u := &user.User{UUID: "cache-uuid", Email: "cache@example.com", Username: "cacheuser", PasswordHash: minHash(t, "primary-pass"), IsActive: true}
	require.NoError(t, userRepo.Create(ctx, u))
	// Several app passwords, so an uncached check would run one bcrypt each.
	for i, pw := range []string{"app-one", "app-two", "app-three"} {
		require.NoError(t, appPwdRepo.Create(ctx, &user.AppPassword{
			UUID: "ap-" + pw, UserID: u.ID, Name: pw, PasswordHash: minHash(t, pw), Scopes: `["caldav","carddav"]`, CreatedAt: time.Now().Add(time.Duration(i) * time.Second),
		}))
	}
	cred := &user.CalDAVCredential{UUID: "cred-uuid", UserID: u.ID, Name: "cred", Username: "credcache", PasswordHash: minHash(t, "cred-pass"), Permission: "read-write", CreatedAt: time.Now()}
	require.NoError(t, credRepo.Create(ctx, cred))

	propfind := func(identifier, password string) int {
		body := `<?xml version="1.0" encoding="utf-8" ?><D:propfind xmlns:D="DAV:"><D:prop><D:current-user-principal/></D:prop></D:propfind>`
		req, _ := http.NewRequest("PROPFIND", "/dav/cacheuser/", bytes.NewReader([]byte(body)))
		req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(identifier+":"+password)))
		req.Header.Set("Content-Type", "application/xml")
		resp, err := app.Test(req, davTestTimeout)
		require.NoError(t, err)
		return resp.StatusCode
	}
	burst := func(identifier, password string) int64 {
		before := compares.Load()
		for i := 0; i < 5; i++ {
			require.Equal(t, fiber.StatusMultiStatus, propfind(identifier, password))
		}
		return compares.Load() - before
	}

	t.Run("the third app password costs three bcrypts once, then none", func(t *testing.T) {
		assert.Equal(t, int64(3), burst("cache@example.com", "app-three"))
		assert.Equal(t, int64(0), burst("cache@example.com", "app-three"))
	})
	t.Run("the account password is cached behind the app passwords", func(t *testing.T) {
		assert.Equal(t, int64(4), burst("cacheuser", "primary-pass"))
		assert.Equal(t, int64(0), burst("cacheuser", "primary-pass"))
	})
	t.Run("a dedicated credential is cached", func(t *testing.T) {
		assert.Equal(t, int64(1), burst("credcache", "cred-pass"))
		assert.Equal(t, int64(0), burst("credcache", "cred-pass"))
	})
	t.Run("a wrong password is never cached", func(t *testing.T) {
		before := compares.Load()
		assert.Equal(t, fiber.StatusUnauthorized, propfind("cacheuser", "nope"))
		assert.Equal(t, fiber.StatusUnauthorized, propfind("cacheuser", "nope"))
		assert.Equal(t, int64(8), compares.Load()-before, "each attempt is compared with the three app passwords and the account password")
	})
	t.Run("a revoked app password is refused at once", func(t *testing.T) {
		ap, err := appPwdRepo.GetByUUID(ctx, "ap-app-three")
		require.NoError(t, err)
		now := time.Now()
		ap.RevokedAt = &now
		require.NoError(t, appPwdRepo.Update(ctx, ap))
		assert.Equal(t, fiber.StatusUnauthorized, propfind("cache@example.com", "app-three"))
	})
	t.Run("a revoked credential is refused at once", func(t *testing.T) {
		require.NoError(t, credRepo.Revoke(ctx, cred.ID))
		assert.Equal(t, fiber.StatusUnauthorized, propfind("credcache", "cred-pass"))
	})
	t.Run("a changed account password is refused at once", func(t *testing.T) {
		require.NoError(t, db.DB().Model(&user.User{}).Where("id = ?", u.ID).Update("password_hash", minHash(t, "new-primary")).Error)
		assert.Equal(t, fiber.StatusUnauthorized, propfind("cacheuser", "primary-pass"))
		assert.Equal(t, fiber.StatusMultiStatus, propfind("cacheuser", "new-primary"))
	})
	t.Run("a deactivated account is refused at once", func(t *testing.T) {
		require.Equal(t, fiber.StatusMultiStatus, propfind("cache@example.com", "app-one"))
		require.NoError(t, db.DB().Model(&user.User{}).Where("id = ?", u.ID).Update("is_active", false).Error)
		assert.Equal(t, fiber.StatusUnauthorized, propfind("cache@example.com", "app-one"))
	})
}

// TestBasicAuthVerificationCacheSkipsOnlyBcrypt (#268, finding 1): the cache
// answers only "does this password match this hash"; every other check of a
// Basic login still runs on a cached credential: an app password's scope, a
// DAV credential's expiry and protocol binding, and the account's existence.
// Each case first proves the credential is answered from the cache (a burst
// costs no bcrypt), then that it is refused all the same.
func TestBasicAuthVerificationCacheSkipsOnlyBcrypt(t *testing.T) {
	app, db, compares := cachedAuthApp(t, verifyCacheTTL)
	ctx := context.Background()
	userRepo := repository.NewUserRepository(db.DB())
	appPwdRepo := repository.NewAppPasswordRepository(db.DB())
	calCredRepo := repository.NewCalDAVCredentialRepository(db.DB())
	cardCredRepo := repository.NewCardDAVCredentialRepository(db.DB())

	u := &user.User{UUID: "skip-uuid", Email: "skip@example.com", Username: "skipuser", PasswordHash: minHash(t, "primary-pass"), IsActive: true}
	require.NoError(t, userRepo.Create(ctx, u))

	propfind := func(path, identifier, password string) int {
		body := `<?xml version="1.0" encoding="utf-8" ?><D:propfind xmlns:D="DAV:"><D:prop><D:resourcetype/></D:prop></D:propfind>`
		req, _ := http.NewRequest("PROPFIND", path, bytes.NewReader([]byte(body)))
		req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(identifier+":"+password)))
		req.Header.Set("Content-Type", "application/xml")
		req.Header.Set("Depth", "0")
		resp, err := app.Test(req, davTestTimeout)
		require.NoError(t, err)
		return resp.StatusCode
	}
	principal := "/dav/skipuser/"
	calendars := "/dav/skipuser/calendars/"
	addressbooks := "/dav/skipuser/addressbooks/"
	// warm verifies the credential once (bcrypt), then shows that a repeat
	// is answered from the cache without any bcrypt.
	warm := func(t *testing.T, path, identifier, password string) {
		t.Helper()
		require.Equal(t, fiber.StatusMultiStatus, propfind(path, identifier, password))
		before := compares.Load()
		require.Equal(t, fiber.StatusMultiStatus, propfind(path, identifier, password))
		require.Zero(t, compares.Load()-before, "the credential is cached")
	}

	t.Run("a cached app password is refused outside its scope", func(t *testing.T) {
		require.NoError(t, appPwdRepo.Create(ctx, &user.AppPassword{
			UUID: "ap-cal-only", UserID: u.ID, Name: "cal", PasswordHash: minHash(t, "cal-only"), Scopes: `["caldav"]`, CreatedAt: time.Now(),
		}))
		warm(t, calendars, "skipuser", "cal-only")
		before := compares.Load()
		assert.Equal(t, fiber.StatusForbidden, propfind(addressbooks, "skipuser", "cal-only"))
		assert.Zero(t, compares.Load()-before, "matched from the cache, refused by the scope check")
		assert.Equal(t, fiber.StatusMultiStatus, propfind(calendars, "skipuser", "cal-only"))
	})

	t.Run("a cached CalDAV credential is refused once it expires", func(t *testing.T) {
		later := time.Now().Add(time.Hour)
		cred := &user.CalDAVCredential{UUID: "cal-exp", UserID: u.ID, Name: "exp", Username: "calexpiring", PasswordHash: minHash(t, "cal-pass"), Permission: "read-write", ExpiresAt: &later, CreatedAt: time.Now()}
		require.NoError(t, calCredRepo.Create(ctx, cred))
		warm(t, calendars, "calexpiring", "cal-pass")
		require.NoError(t, db.DB().Model(&user.CalDAVCredential{}).Where("id = ?", cred.ID).Update("expires_at", time.Now().Add(-time.Minute)).Error)
		assert.Equal(t, fiber.StatusUnauthorized, propfind(calendars, "calexpiring", "cal-pass"))
	})

	t.Run("a cached CardDAV credential keeps its protocol binding, expiry and revocation", func(t *testing.T) {
		later := time.Now().Add(time.Hour)
		card := &user.CardDAVCredential{UUID: "card-cache", UserID: u.ID, Name: "card", Username: "cardcache", PasswordHash: minHash(t, "card-pass"), Permission: "read-write", ExpiresAt: &later, CreatedAt: time.Now()}
		require.NoError(t, cardCredRepo.Create(ctx, card))
		warm(t, addressbooks, "cardcache", "card-pass")

		before := compares.Load()
		assert.Equal(t, fiber.StatusForbidden, propfind(calendars, "cardcache", "card-pass"), "bound to CardDAV paths")
		assert.Zero(t, compares.Load()-before, "matched from the cache, refused by the protocol binding")

		require.NoError(t, db.DB().Model(&user.CardDAVCredential{}).Where("id = ?", card.ID).Update("expires_at", time.Now().Add(-time.Minute)).Error)
		assert.Equal(t, fiber.StatusUnauthorized, propfind(addressbooks, "cardcache", "card-pass"), "expired")

		require.NoError(t, db.DB().Model(&user.CardDAVCredential{}).Where("id = ?", card.ID).Update("expires_at", later).Error)
		require.Equal(t, fiber.StatusMultiStatus, propfind(addressbooks, "cardcache", "card-pass"))
		require.NoError(t, cardCredRepo.Revoke(ctx, card.ID))
		assert.Equal(t, fiber.StatusUnauthorized, propfind(addressbooks, "cardcache", "card-pass"), "revoked")
	})

	t.Run("a cached DAV credential of a deleted account is refused", func(t *testing.T) {
		gone := &user.User{UUID: "gone-uuid", Email: "gone@example.com", Username: "goneuser", PasswordHash: minHash(t, "gone-pass"), IsActive: true}
		require.NoError(t, userRepo.Create(ctx, gone))
		cred := &user.CalDAVCredential{UUID: "gone-cred", UserID: gone.ID, Name: "g", Username: "gonecred", PasswordHash: minHash(t, "gone-cred-pass"), Permission: "read-write", CreatedAt: time.Now()}
		require.NoError(t, calCredRepo.Create(ctx, cred))
		require.Equal(t, fiber.StatusMultiStatus, propfind("/dav/goneuser/", "gonecred", "gone-cred-pass"))
		before := compares.Load()
		require.Equal(t, fiber.StatusMultiStatus, propfind("/dav/goneuser/", "gonecred", "gone-cred-pass"))
		require.Zero(t, compares.Load()-before, "the credential is cached")
		// Only the user row goes, so the credential lookup still succeeds and
		// the cache still matches: the account lookup must refuse it.
		require.NoError(t, db.DB().Delete(&user.User{}, gone.ID).Error)
		assert.Equal(t, fiber.StatusUnauthorized, propfind("/dav/goneuser/", "gonecred", "gone-cred-pass"))
	})

	t.Run("a cached account password of a deleted account is refused", func(t *testing.T) {
		warm(t, principal, "skipuser", "primary-pass")
		require.NoError(t, userRepo.Delete(ctx, u.ID))
		assert.Equal(t, fiber.StatusUnauthorized, propfind(principal, "skipuser", "primary-pass"))
		assert.Equal(t, fiber.StatusUnauthorized, propfind(principal, "skip@example.com", "primary-pass"))
	})
}

// BenchmarkBasicAuthDAVRequest measures one authenticated PROPFIND with an app
// password stored at the production cost (12), with and without the cache.
func BenchmarkBasicAuthDAVRequest(b *testing.B) {
	for _, tc := range []struct {
		name string
		ttl  time.Duration
	}{{"uncached", 0}, {"cached", verifyCacheTTL}} {
		b.Run(tc.name, func(b *testing.B) {
			app, db, _ := cachedAuthApp(b, tc.ttl)
			ctx := context.Background()
			userRepo := repository.NewUserRepository(db.DB())
			hash, _ := bcrypt.GenerateFromPassword([]byte("primary"), bcrypt.DefaultCost)
			u := &user.User{UUID: "bench", Email: "bench@example.com", Username: "benchuser", PasswordHash: string(hash), IsActive: true}
			if err := userRepo.Create(ctx, u); err != nil {
				b.Fatal(err)
			}
			apHash, _ := bcrypt.GenerateFromPassword([]byte("app-secret"), 12)
			if err := repository.NewAppPasswordRepository(db.DB()).Create(ctx, &user.AppPassword{UUID: "bench-ap", UserID: u.ID, Name: "b", PasswordHash: string(apHash), Scopes: `["caldav","carddav"]`, CreatedAt: time.Now()}); err != nil {
				b.Fatal(err)
			}
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				req, _ := http.NewRequest("PROPFIND", "/dav/benchuser/", bytes.NewReader([]byte(`<?xml version="1.0"?><D:propfind xmlns:D="DAV:"><D:prop><D:current-user-principal/></D:prop></D:propfind>`)))
				req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("benchuser:app-secret")))
				req.Header.Set("Content-Type", "application/xml")
				resp, err := app.Test(req, davTestTimeout)
				if err != nil || resp.StatusCode != fiber.StatusMultiStatus {
					b.Fatalf("status %v err %v", resp, err)
				}
			}
		})
	}
}
