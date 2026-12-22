package apppassword_test

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jherrma/caldav-server/internal/adapter/repository"
	"github.com/jherrma/caldav-server/internal/domain/user"
	"github.com/jherrma/caldav-server/internal/infrastructure/database"
	"github.com/jherrma/caldav-server/internal/infrastructure/logging"
	"github.com/jherrma/caldav-server/internal/usecase/apppassword"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// The CalDAV and CardDAV credential use cases against the real repositories
// on in-memory SQLite (#277, finding 23). The two kinds are separate code with
// the same rules, so every case runs for both through davKind.

type storedCred struct {
	UUID, Name, Username, PasswordHash, Permission string
	UserID                                         uint
	ExpiresAt                                      *time.Time
}

type davKind struct {
	name   string
	create func(ctx context.Context, userID uint, in apppassword.CreateCalDAVCredentialInput) (id string, err error)
	list   func(ctx context.Context, userID uint) []storedCred
	revoke func(ctx context.Context, userID uint, id string) error
}

func davKinds(t *testing.T) (*gorm.DB, []davKind) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(database.Models()...))
	logger := logging.NewSecurityLogger(slog.New(slog.NewJSONHandler(io.Discard, nil)))

	calRepo := repository.NewCalDAVCredentialRepository(db)
	cardRepo := repository.NewCardDAVCredentialRepository(db)
	calCreate := apppassword.NewCreateCalDAVCredentialUseCase(calRepo, logger)
	calList := apppassword.NewListCalDAVCredentialsUseCase(calRepo)
	calRevoke := apppassword.NewRevokeCalDAVCredentialUseCase(calRepo, logger)
	cardCreate := apppassword.NewCreateCardDAVCredentialUseCase(cardRepo, logger)
	cardList := apppassword.NewListCardDAVCredentialsUseCase(cardRepo)
	cardRevoke := apppassword.NewRevokeCardDAVCredentialUseCase(cardRepo, logger)

	return db, []davKind{
		{
			name: "caldav",
			create: func(ctx context.Context, userID uint, in apppassword.CreateCalDAVCredentialInput) (string, error) {
				out, err := calCreate.Execute(ctx, userID, in)
				if err != nil {
					return "", err
				}
				assert.Equal(t, in.Username, out.Username)
				return out.ID, nil
			},
			list: func(ctx context.Context, userID uint) []storedCred {
				creds, err := calList.Execute(ctx, userID)
				require.NoError(t, err)
				out := []storedCred{}
				for _, c := range creds {
					out = append(out, storedCred{c.UUID, c.Name, c.Username, c.PasswordHash, c.Permission, c.UserID, c.ExpiresAt})
				}
				return out
			},
			revoke: func(ctx context.Context, userID uint, id string) error {
				return calRevoke.Execute(ctx, userID, id, "127.0.0.1", "test")
			},
		},
		{
			name: "carddav",
			create: func(ctx context.Context, userID uint, in apppassword.CreateCalDAVCredentialInput) (string, error) {
				out, err := cardCreate.Execute(ctx, userID, apppassword.CreateCardDAVCredentialInput{
					Name: in.Name, Username: in.Username, Password: in.Password, Permission: in.Permission,
					ExpiresAt: in.ExpiresAt,
				})
				if err != nil {
					return "", err
				}
				assert.Equal(t, in.Username, out.Username)
				return out.ID, nil
			},
			list: func(ctx context.Context, userID uint) []storedCred {
				creds, err := cardList.Execute(ctx, userID)
				require.NoError(t, err)
				out := []storedCred{}
				for _, c := range creds {
					out = append(out, storedCred{c.UUID, c.Name, c.Username, c.PasswordHash, c.Permission, c.UserID, c.ExpiresAt})
				}
				return out
			},
			revoke: func(ctx context.Context, userID uint, id string) error {
				return cardRevoke.Execute(ctx, userID, id, "127.0.0.1", "test")
			},
		},
	}
}

func newCredUser(t *testing.T, db *gorm.DB, name string) *user.User {
	t.Helper()
	u := &user.User{UUID: uuid.NewString(), Email: name + "@example.com", Username: name, PasswordHash: "x", IsActive: true}
	require.NoError(t, db.Create(u).Error)
	return u
}

func TestDAVCredentialCreateStoresAHashedCredential(t *testing.T) {
	db, kinds := davKinds(t)
	ctx := context.Background()
	for _, k := range kinds {
		t.Run(k.name, func(t *testing.T) {
			owner := newCredUser(t, db, "owner"+k.name)
			expires := time.Now().Add(48 * time.Hour).UTC().Truncate(time.Second)

			id, err := k.create(ctx, owner.ID, apppassword.CreateCalDAVCredentialInput{
				Name: "  Phone  ", Username: "phone" + k.name, Password: "longenough1", ExpiresAt: &expires,
			})
			require.NoError(t, err)

			creds := k.list(ctx, owner.ID)
			require.Len(t, creds, 1)
			c := creds[0]
			assert.Equal(t, id, c.UUID)
			assert.Equal(t, "Phone", c.Name, "the name is trimmed")
			assert.Equal(t, "read-write", c.Permission, "the default permission")
			assert.Equal(t, owner.ID, c.UserID)
			require.NotNil(t, c.ExpiresAt)
			assert.True(t, expires.Equal(*c.ExpiresAt))
			assert.NotEqual(t, "longenough1", c.PasswordHash, "never stored in clear")
			assert.NoError(t, bcrypt.CompareHashAndPassword([]byte(c.PasswordHash), []byte("longenough1")))

			_, err = k.create(ctx, owner.ID, apppassword.CreateCalDAVCredentialInput{
				Name: "Tablet", Username: "tablet" + k.name, Password: "longenough2", Permission: "read",
			})
			require.NoError(t, err)
			perms := map[string]string{}
			for _, c := range k.list(ctx, owner.ID) {
				perms[c.Name] = c.Permission
			}
			assert.Equal(t, map[string]string{"Phone": "read-write", "Tablet": "read"}, perms)
		})
	}
}

func TestDAVCredentialCreateRefusals(t *testing.T) {
	db, kinds := davKinds(t)
	ctx := context.Background()
	past := time.Now().Add(-time.Minute)
	for _, k := range kinds {
		t.Run(k.name, func(t *testing.T) {
			owner := newCredUser(t, db, "refuse"+k.name)
			_, err := k.create(ctx, owner.ID, apppassword.CreateCalDAVCredentialInput{
				Name: "Taken", Username: "taken" + k.name, Password: "longenough1",
			})
			require.NoError(t, err)

			valid := apppassword.CreateCalDAVCredentialInput{Name: "Laptop", Username: "laptop" + k.name, Password: "longenough1"}
			for _, tc := range []struct {
				name   string
				change func(in *apppassword.CreateCalDAVCredentialInput)
				want   string
			}{
				{"no name", func(in *apppassword.CreateCalDAVCredentialInput) { in.Name = "   " },
					"name is required and must be at most 100 characters"},
				{"an expiry in the past", func(in *apppassword.CreateCalDAVCredentialInput) { in.ExpiresAt = &past },
					"expires_at must be in the future"},
				{"an upper-case username", func(in *apppassword.CreateCalDAVCredentialInput) { in.Username = "Laptop" + k.name },
					user.ErrDAVCredentialUsernameCharset.Error()},
				{"a taken username", func(in *apppassword.CreateCalDAVCredentialInput) { in.Username = "taken" + k.name },
					"username 'taken" + k.name + "' is already in use"},
				{"an unknown permission", func(in *apppassword.CreateCalDAVCredentialInput) { in.Permission = "admin" },
					"permission must be 'read' or 'read-write'"},
				{"a short password", func(in *apppassword.CreateCalDAVCredentialInput) { in.Password = "short" },
					"password must be at least 8 characters"},
				{"a password over 72 bytes", func(in *apppassword.CreateCalDAVCredentialInput) { in.Password = strings.Repeat("x", 73) },
					user.ErrPasswordTooLong.Error()},
			} {
				in := valid
				tc.change(&in)
				_, err := k.create(ctx, owner.ID, in)
				assert.EqualError(t, err, tc.want, tc.name)
			}
			assert.Len(t, k.list(ctx, owner.ID), 1, "no refused request stored a credential")
		})
	}
}

func TestDAVCredentialRevoke(t *testing.T) {
	db, kinds := davKinds(t)
	ctx := context.Background()
	for _, k := range kinds {
		t.Run(k.name, func(t *testing.T) {
			owner := newCredUser(t, db, "rev"+k.name)
			stranger := newCredUser(t, db, "stranger"+k.name)
			id, err := k.create(ctx, owner.ID, apppassword.CreateCalDAVCredentialInput{
				Name: "Phone", Username: "revphone" + k.name, Password: "longenough1",
			})
			require.NoError(t, err)

			assert.EqualError(t, k.revoke(ctx, stranger.ID, id), "credential not found",
				"another user's credential answers like an unknown one")
			assert.EqualError(t, k.revoke(ctx, owner.ID, uuid.NewString()), "credential not found")
			require.Len(t, k.list(ctx, owner.ID), 1, "a refused revoke changes nothing")
			assert.Empty(t, k.list(ctx, stranger.ID), "the list is per user")

			require.NoError(t, k.revoke(ctx, owner.ID, id))
			assert.Empty(t, k.list(ctx, owner.ID))
			assert.EqualError(t, k.revoke(ctx, owner.ID, id), "credential not found", "revoking twice")

			// The username is free again once revoked (F24).
			_, err = k.create(ctx, owner.ID, apppassword.CreateCalDAVCredentialInput{
				Name: "Phone again", Username: "revphone" + k.name, Password: "longenough1",
			})
			assert.NoError(t, err)
		})
	}
}
