# GEMINI.md

This file provides guidance to Gemini when working with code in this repository.

## Project Overview

This is a CalDAV/CardDAV server project with a Go backend and web interface. The server implements RFC 4791 (CalDAV) and RFC 6352 (CardDAV) protocols for calendar and contact synchronization.

## Project Structure

```
/
├── README.md                 # Quick start, deployment, API doc pointers
├── CONFIGURATION.md          # Every YAML key and CALDAV_* environment variable
├── docs/                     # README screenshots, release-note drafts
├── docker-compose/           # Example compose files (SQLite, PostgreSQL)
├── e2e/                      # Python end-to-end suite and benchmarks against a running server
├── server/                   # Go backend implementation
│   ├── cmd/server/           # Application entrypoint
│   ├── configs/              # Configuration examples
│   ├── integration/          # End-to-end integration tests (build tag `integration`)
│   ├── internal/             # Internal packages
│   │   ├── adapter/          # HTTP handlers, repositories, WebDAV
│   │   ├── domain/           # Domain models and interfaces
│   │   ├── infrastructure/   # Database, email, server setup
│   │   └── usecase/          # Business logic use cases
│   └── Dockerfile            # Docker build configuration
└── webinterface/             # Nuxt 4 SPA frontend
```

## AGENT.md Files

`AGENT.md` files are placed throughout the project to provide context-specific guidance:

- `/AGENT.md` - Root level project overview
- `/server/AGENT.md` - Server directory structure, startup sequence, API surface
- `/server/internal/AGENT.md` - Backend architecture overview
- `/server/internal/adapter/AGENT.md` - Adapter layer details
- `/server/internal/domain/AGENT.md` - Domain layer details
- `/server/internal/infrastructure/AGENT.md` - Infrastructure layer details
- `/server/internal/usecase/AGENT.md` - Use case layer details
- `/server/internal/usecase/auth/AGENT.md` - Authentication use cases
- `/webinterface/AGENT.md` - Frontend architecture and conventions

**Always check relevant AGENT.md files when working in a specific area of the codebase.** Bugs and features are tracked as GitHub issues.

## Development Commands

```bash
# Build the server
cd server && go build ./...

# Run tests
cd server && go test ./...
cd server && go test -tags=integration ./integration/...

# Frontend typecheck and specs
cd webinterface && pnpm install && pnpm nuxt typecheck && pnpm test

# Run with Docker (SQLite)
cd docker-compose && docker compose up

# Run with Docker (PostgreSQL)
cd docker-compose && docker compose -f docker-compose.postgres.yml up
```

## Key Technologies

- **Backend**: Go 1.27+, Fiber v3, GORM
- **Database**: SQLite (default), PostgreSQL (production)
- **Protocols**: CalDAV (RFC 4791), CardDAV (RFC 6352), WebDAV-Sync
- **Auth**: JWT, OAuth2/OIDC
- **Frontend**: Nuxt 4 (SPA mode), Vue 3, TypeScript, Pinia, PrimeVue, Tailwind CSS
