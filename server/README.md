# CalDAV/CardDAV Server Backend

This is the backend for the CalCard project, a modern, self-hostable CalDAV/CardDAV server written in Go.

## Setup

1.  Ensure you have Go 1.27+ installed.
2.  Navigate to this directory: `cd server`
3.  Download dependencies: `go mod download`
4.  Run the server: `go run ./cmd/server` (SQLite in `./data`, port 8080). A config file is read only when it is named: `go run ./cmd/server --config config.yaml` or `CALDAV_CONFIG_PATH`

## Configuration

### WebDAV HTTP Methods

The server uses Fiber v3, which by default only allows standard HTTP methods. To support CalDAV/CardDAV, the following methods have been explicitly enabled in `internal/infrastructure/server/server.go`:

- `PROPFIND`
- `PROPPATCH`
- `MKCOL`
- `COPY`
- `MOVE`
- `LOCK`
- `UNLOCK`
- `REPORT`
- `MKCALENDAR` (standard CalDAV method)

If you add new WebDAV-based features, ensure the required methods are added to the `fiber.Config.RequestMethods` slice.

### OAuth2/OpenID Connect Setup

The server supports logging in via OAuth2/OIDC providers (Google, Microsoft, etc.).

#### 1. Configure Providers in `config.yaml`

Create a `config.yaml` file (start the server with `--config config.yaml`), and set `base_url`, which OAuth requires. Add your provider credentials:

```yaml
oauth:
  google:
    client_id: "YOUR_GOOGLE_CLIENT_ID"
    client_secret: "YOUR_GOOGLE_CLIENT_SECRET"
    issuer: "https://accounts.google.com"
  microsoft:
    client_id: "YOUR_MICROSOFT_CLIENT_ID"
    client_secret: "YOUR_MICROSOFT_CLIENT_SECRET"
    issuer: "https://login.microsoftonline.com/common/v2.0"
```

#### 2. Register Applications

You must register an application with each provider to obtain the Client ID and Secret.

**Redirect URLs:**
The server listens on `http://localhost:8080` by default. You must whitelist the callback URL for each provider:

- **Google**: `http://localhost:8080/api/v1/auth/oauth/google/callback`
- **Microsoft**: `http://localhost:8080/api/v1/auth/oauth/microsoft/callback`

_(Replace `http://localhost:8080` with your actual public base URL if deployed)_

**Google Setup:**

1.  Go to the [Google Cloud Console](https://console.cloud.google.com/).
2.  Create a new project or select an existing one.
3.  Navigate to **APIs & Services > Credentials**.
4.  Create **OAuth client ID** credentials.
5.  Select **Web application**.
6.  Add the Redirect URI mentioned above.
7.  Copy the Client ID and Client Secret to your `config.yaml`.

**Microsoft Setup:**

1.  Go to the [Azure Portal](https://portal.azure.com/).
2.  Search for **App registrations** and create a new registration.
3.  Set the Redirect URI (Web) to the URL mentioned above.
4.  Once created, note the **Application (client) ID**.
5.  Under **Certificates & secrets**, create a new client secret and copy the value.
6.  Update your `config.yaml`.

**Custom OIDC Provider Setup:**

You can configure a generic OpenID Connect provider (e.g., Keycloak, Auth0, Zitadel).

1.  Add the `custom` section to your `config.yaml`:

```yaml
oauth:
  custom:
    client_id: "YOUR_CUSTOM_CLIENT_ID"
    client_secret: "YOUR_CUSTOM_CLIENT_SECRET"
    issuer: "https://your-oidc-provider.com/realms/your-realm"
```

2.  Ensure your provider supports OpenID Connect discovery (`/.well-known/openid-configuration`).
3.  Whitelist the callback URL: `http://localhost:8080/api/v1/auth/oauth/custom/callback`.

## Testing

### Unit and handler tests

The default `go test` run covers the domain, use-case, and adapter layers, including handler-level tests that use Fiber's in-memory transport. It stays fast enough for a tight edit/test loop:

```bash
cd server
go test ./...
```

### Integration tests

A separate, end-to-end suite lives in `server/integration/`. It boots the real Fiber server in-process on a random localhost port via `server.New(cfg, db)` and exercises the live stack over a real TCP socket — REST, CalDAV, and CardDAV — with real GORM queries against a fresh SQLite DB in a temporary directory (or PostgreSQL, with `CALCARD_TEST_DB_DRIVER=postgres`; see `integration/CLAUDE.md`). Nothing is mocked.

The suite is gated behind the `integration` build tag so the default `go test ./...` run stays quick.

```bash
cd server

# Run the integration suite (in-process server, real HTTP, real sockets):
go test -tags=integration ./integration/... -v

# Same, with the race detector:
go test -tags=integration -race ./integration/... -v
```

What's covered, among others:

- First-boot: `GET /system/settings` reports `admin_configured=false` on a pristine DB, then flips to `true` once the first user self-registers.
- Auth: register (admin + a second self-registered user), login, refresh, change password, logout (and the token invalidation that goes with it).
- REST CRUD: calendars, events (with recurrence payloads), address books, contacts — create, update, delete.
- Full backup roundtrip: seed calendars + events + address books + contacts, download the ZIP from `GET /users/me/export`, delete the seeded collections, recreate empty ones, re-import each `.ics` / `.vcf`, and assert every UID / event summary / contact FN comes back.
- CalDAV: PROPFIND principal → calendar home → collection, PUT / GET / PUT-update / DELETE of a VEVENT, cross-verification through the REST event list, and one `REPORT sync-collection`.
- CardDAV: the same shape for a VCARD under `/dav/{username}/addressbooks/...`.

SSO (OAuth) is intentionally out of scope for the integration suite.

See `server/integration/CLAUDE.md` for guidance on adding new integration tests (shared helpers, the email-vs-username DAV auth gotcha, how to get DAV credentials via app passwords, etc.).

## Building for Release

### Prerequisites

- Go 1.27+
- GCC and SQLite dev libraries (for CGO/SQLite support)
- Node.js 26+ and pnpm (for the web interface)

### Backend

1.  Build a statically linked binary:

    ```bash
    CGO_ENABLED=1 go build -a -ldflags '-linkmode external -extldflags "-static"' -o server ./cmd/server
    ```

    The resulting `server` binary is self-contained and can be deployed to any compatible Linux host.

    The server version (MCP `serverInfo.version`, `GET /system/settings` `version`) defaults to `dev`. To set it, add
    `-X github.com/jherrma/caldav-server/internal/version.Version=<version>` to the
    `-ldflags`. The Docker build does this from `--build-arg VERSION=<version>`
    (`docker-release.sh` passes the release tag).

### Frontend

1.  Install dependencies and build the SPA:

    ```bash
    cd webinterface
    pnpm install --frozen-lockfile
    pnpm generate
    ```

2.  The build output is in `webinterface/.output/public/`. The server serves it itself when it is copied to `public/` in its working directory (as the Docker image does). To host it on another origin with a static file server or reverse proxy, set `NUXT_PUBLIC_API_BASE_URL` to the backend **while building** (it is baked into the bundle) and enable CORS on the server.

### Docker

The simplest way to build and run the server is with Docker Compose:

```bash
# SQLite (default)
cd docker-compose && docker compose up -d

# PostgreSQL
cd docker-compose && docker compose -f docker-compose.postgres.yml up -d
```

The Dockerfile produces a minimal Alpine-based image with a statically linked binary. Key environment variables:

| Variable | Default | Description |
|----------|---------|-------------|
| `CALDAV_SERVER_HOST` | `0.0.0.0` | Listen address |
| `CALDAV_SERVER_PORT` | `8080` | Listen port |
| `CALDAV_JWT_SECRET` | — | Secret for signing JWTs, at least 16 characters. When empty, one is generated and stored in the database |
| `CALDAV_BASE_URL` | — | Public-facing URL. Required with SMTP/OAuth; when empty, returned URLs follow the request's Host |
| `CALDAV_DATA_DIR` | `/data` | Data directory (SQLite DB, uploads) |
| `CALDAV_DB_HOST` | — | PostgreSQL host (omit for SQLite) |
| `CALDAV_DB_PORT` | `5432` | PostgreSQL port |
| `CALDAV_DB_USER` | — | PostgreSQL user |
| `CALDAV_DB_PASSWORD` | — | PostgreSQL password |
| `CALDAV_DB_NAME` | `caldav` | PostgreSQL database name |

See [`CONFIGURATION.md`](../CONFIGURATION.md) for the full configuration reference.

## Architecture

The project follows Clean Architecture principles:

- `internal/domain`: Core entities and business rules.
- `internal/usecase`: Application-specific business logic.
- `internal/adapter`: Interface adapters (HTTP handlers, database repositories).
- `internal/infrastructure`: External tools and frameworks (database setup, configuration).
