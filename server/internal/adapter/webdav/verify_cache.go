package webdav

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// Defaults of the Basic-auth verification cache (#268, finding 1).
const (
	// verifyCacheTTL is how long a successful bcrypt comparison is remembered.
	// A DAV client syncing a collection sends a burst of requests (PROPFIND,
	// REPORT, one GET or multiget per changed object) with the same
	// credential; each used to pay a cost-10/12 bcrypt (45-180 ms of CPU).
	verifyCacheTTL = 5 * time.Minute
	// verifyCacheMaxEntries bounds the memory the cache can take (an entry is
	// a 32-byte key and a time). When it is full, expired entries are swept
	// and, if that frees nothing, the cache is emptied: a miss only costs one
	// bcrypt, so dropping everything is always safe.
	verifyCacheMaxEntries = 10000
)

// verifyCache remembers which (stored bcrypt hash, password) pairs were
// verified recently, so a DAV client's burst of requests pays for bcrypt once
// instead of once per request.
//
// It caches the COMPARISON, not the authentication: every request still looks
// up the account and its credentials exactly as before and runs every other
// check (revoked app password, expired or revoked DAV credential, scope,
// deactivated account). Only the bcrypt.CompareHashAndPassword of a hash the
// lookup returned is answered from the cache. That keeps every invalidation
// rule without a hook anywhere else:
//   - a revoked app password or DAV credential is no longer returned by its
//     lookup, so its hash is never compared again;
//   - a changed or reset password (account, app password, credential) has a new
//     hash, so the old entry's key can never match again;
//   - a deleted or deactivated account fails its lookup or the IsActive check.
//
// Only successes are cached; a wrong password always pays the full bcrypt, so
// guessing is not made cheaper, and the unknown-identifier dummy compare keeps
// its cost.
//
// The key is HMAC-SHA256(per-process random key, hash || 0x00 || password):
// neither the password nor a fast unsalted digest of it is kept in memory, and
// a key computed in one process is meaningless in another.
type verifyCache struct {
	key     [32]byte
	ttl     time.Duration
	max     int
	now     func() time.Time
	compare func(hash, password []byte) error

	mu      sync.Mutex
	entries map[[32]byte]time.Time // key -> expiry
}

// newVerifyCache returns a cache with a fresh random HMAC key. ttl <= 0
// disables caching: every comparison runs bcrypt.
func newVerifyCache(ttl time.Duration, maxEntries int) *verifyCache {
	c := &verifyCache{
		ttl:     ttl,
		max:     maxEntries,
		now:     time.Now,
		compare: bcrypt.CompareHashAndPassword,
		entries: map[[32]byte]time.Time{},
	}
	if _, err := rand.Read(c.key[:]); err != nil {
		// crypto/rand does not fail on supported platforms; without a key the
		// cache must not be used at all.
		c.ttl = 0
	}
	return c
}

func (c *verifyCache) mac(hash, password string) [32]byte {
	m := hmac.New(sha256.New, c.key[:])
	m.Write([]byte(hash))
	m.Write([]byte{0})
	m.Write([]byte(password))
	var out [32]byte
	copy(out[:], m.Sum(nil))
	return out
}

// cached reports whether (hash, password) was verified within the TTL. It
// never runs bcrypt.
func (c *verifyCache) cached(hash, password string) bool {
	if c == nil || c.ttl <= 0 || hash == "" {
		return false
	}
	k := c.mac(hash, password)
	c.mu.Lock()
	defer c.mu.Unlock()
	exp, ok := c.entries[k]
	if !ok {
		return false
	}
	if !c.now().Before(exp) {
		delete(c.entries, k)
		return false
	}
	return true
}

// matches reports whether password matches the bcrypt hash: from the cache
// when the pair was verified within the TTL, else by bcrypt, remembering a
// success.
func (c *verifyCache) matches(hash, password string) bool {
	if c.cached(hash, password) {
		return true
	}
	compare := bcrypt.CompareHashAndPassword
	if c != nil && c.compare != nil {
		compare = c.compare
	}
	if compare([]byte(hash), []byte(password)) != nil {
		return false
	}
	c.remember(hash, password)
	return true
}

func (c *verifyCache) remember(hash, password string) {
	if c == nil || c.ttl <= 0 || hash == "" {
		return
	}
	k := c.mac(hash, password)
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.entries[k]; !ok && len(c.entries) >= c.max {
		for key, exp := range c.entries {
			if !now.Before(exp) {
				delete(c.entries, key)
			}
		}
		if len(c.entries) >= c.max {
			c.entries = map[[32]byte]time.Time{}
		}
	}
	c.entries[k] = now.Add(c.ttl)
}
