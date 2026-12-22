# Internal Server Architecture

This directory contains the core business logic and implementation details of the CalDAV/CardDAV server, following a **Clean Architecture** (Hexagonal Architecture) pattern.

## Directory Structure

### [domain/](domain/)

- **Purpose**: Contains the core business entities and the logic that is intrinsic to the domain.
- **Contents**:
  - `user/` — User, RefreshToken, EmailVerification, AppPassword, CalDAV/CardDAV credentials, repository interfaces.
  - `calendar/` — Calendar, CalendarObject (with the denormalized task columns, #170), Event, CalendarSubscription, SyncChangelog, the component-set and task rules, repository interfaces, validation.
  - `addressbook/` — AddressBook, AddressObject, Photo, SyncChangelog, repository interfaces.
  - `contact/` — Contact domain model.
  - `sharing/` — CalendarShare, AddressBookShare, sharing repository interfaces.
  - `system_setting.go`, `repository_system.go` — System-level settings and repository.
- **Dependencies**: No other layer; only libraries (go-ical, go-vcard, rrule-go, uuid, GORM types and tags). This is the heart of the application.

### [usecase/](usecase/)

- **Purpose**: Implements the application-specific business rules.
- **Subdirectories**:
  - `auth/` — Login, register, verify, refresh, logout, password management, OAuth (initiate/callback/link/unlink).
  - `calendar/` — CRUD, public sharing (enable, get status, regenerate token), export.
  - `event/` — CRUD, move between calendars, upcoming occurrences across calendars.
  - `task/` — Tasks (VTODO, #170): per-list CRUD, complete/uncomplete, the cross-list page and the summary counts. Edits change the stored VTODO in place.
  - `addressbook/` — CRUD, create contact, export.
  - `contact/` — CRUD, search, move, photo handling, DTO mapping.
  - `contactdate/` — Upcoming birthdays and contact dates, and their reminders (#254).
  - `birthday/` — The generated birthday calendar and its background job (#254).
  - `alarm/` — Upcoming reminders, acknowledgements and their cleanup job (#169).
  - `ownerzone/` — Time zone of a calendar's owner, for floating times.
  - `search/` — Unified search over events, contacts, calendars and address books.
  - `synclog/` — Prune job of the WebDAV-Sync change log (#268).
  - `apppassword/` — CRUD, CalDAV/CardDAV credential management.
  - `user/` — Get/update profile, delete account, get/update preferences, default time zone.
  - `sharing/` — Calendar and address book share create/list/update/revoke.
  - `importexport/` — Calendar import, contact import, backup export.
  - `about/` — Open-source attribution list (embedded, generated manifest).
  - `mcptoken/` — Mint, list, revoke and verify the long-lived bearer tokens MCP clients authenticate with.
  - `subscription/` — Remote calendar subscriptions: the SSRF-guarded feed fetcher, the feed parser, the sync engine and the background refresh worker.
- **Dependencies**: Only depends on `domain`.

### [adapter/](adapter/)

- **Purpose**: Translates data between the internal layers and the external world.
- **Contents**:
  - `http/` — REST handlers (auth, user, system, calendar, event, task, addressbook, contact, sharing, app password, credentials, MCP tokens, import/export, health), DTOs, middleware (auth, rate limiter).
  - `mcp/` — Model Context Protocol server: JSON-RPC dispatcher, Streamable HTTP transport, tools and resources. A facade over the existing use cases — no persistence or permission logic of its own.
  - `repository/` — GORM implementations for all domain repository interfaces.
  - `auth/` — JWT, OAuth (OIDC). Basic Auth for DAV clients is in `webdav/handler.go`.
  - `middleware/` — CORS, rate limiting.
  - `webdav/` — CalDAV/CardDAV protocol backends, WebDAV-Sync, handler dispatcher.
- **Dependencies**: Depends on `domain` and `usecase`.

### [infrastructure/](infrastructure/)

- **Purpose**: Contains the purely technical implementations and external libraries.
- **Contents**:
  - `database/` — SQLite and PostgreSQL drivers, connection management, GORM auto-migrations.
  - `server/` — Fiber server setup, route registration, global middleware configuration.
  - `email/` — SMTP email sender.
  - `logging/` — Security event logger.
- **Dependencies**: Can depend on any other layer, but mostly provides implementation details for `adapter`.

### [config/](config/)

- **Purpose**: Manages application configuration.
- **Contents**:
  - Loading settings from environment variables and YAML files.
  - Default configuration values.
  - Configuration validation.
- **Dependencies**: None.

### [version/](version/)

- **Purpose**: The build version, set with `-ldflags` (`dev` otherwise).

## Request Flow

### REST API

1. **Infrastructure**: Server (Fiber) accepts a request and passes it through middleware to an **HTTP Adapter** (Handler).
2. **Adapter (HTTP)**: Validates input, converts it to a **Usecase** request object.
3. **Usecase**: Executes business logic, interacts with **Domain** entities and calls **Repository** interfaces.
4. **Adapter (Repository)**: The concrete implementation of the repository interface handles the actual database interaction.
5. **Usecase**: Returns a result back to the **Adapter (HTTP)**.
6. **Adapter (HTTP)**: Formats the result into an HTTP response (JSON). Auth, user, system, app-password, about and health responses are wrapped in `{ "status": "ok", "data": ... }` via `SuccessResponse()`; calendar, event, task, address book, contact, sharing, credential, import, MCP-token, search and subscription handlers return raw JSON.

### CalDAV/CardDAV Protocol

1. DAV client sends a PROPFIND/REPORT/PUT/DELETE request.
2. **Adapter (webdav/handler)**: Validates Basic Auth credentials (app password or CalDAV/CardDAV credential).
3. **Adapter (webdav/handler)**: Then routes to CalDAV or CardDAV backend.
4. **Adapter (webdav/caldav_backend or carddav_backend)**: Translates WebDAV operations to domain/repository calls.
5. Response is formatted as WebDAV XML.
