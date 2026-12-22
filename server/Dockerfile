# syntax=docker/dockerfile:1
# NOTE: build context is the REPO ROOT (so the web stage can see ../webinterface).
# The compose files (docker-compose/) set `context: ..` / `dockerfile: server/Dockerfile`; to build
# by hand, run from the repo root: `docker build -f server/Dockerfile .`

# --- Web UI build stage ---
# The SPA output is architecture-independent, so build it once on the build host
# instead of once per target platform under QEMU.
FROM --platform=$BUILDPLATFORM node:26-alpine AS webbuilder
RUN npm i -g pnpm@10
WORKDIR /web
COPY webinterface/package.json webinterface/pnpm-lock.yaml ./
RUN --mount=type=cache,target=/root/.local/share/pnpm/store pnpm install --frozen-lockfile
COPY webinterface/ .
# Refresh the npm attribution manifest from the installed node_modules.
# Tolerant on purpose: public/open-source.json is committed and up to date, so a
# generator hiccup must not break the image — it only means the manifest stays at
# its committed state.
RUN pnpm run gen:licenses || echo "WARNING: frontend license generation failed; using the committed public/open-source.json"
# apiBaseUrl must be '' (same-origin). Set it explicitly empty so a stray .env
# can never win (an env var that is already defined is not overridden by dotenv),
# then fail the build if a localhost API URL still ended up in the bundle.
ENV NUXT_PUBLIC_API_BASE_URL=""
RUN pnpm generate \
    && ! grep -rqE 'apiBaseUrl:"https?://' .output/public

# --- Go build stage ---
FROM golang:1.27-alpine AS builder

RUN apk add --no-cache gcc musl-dev sqlite-dev

WORKDIR /app

# Cache dependencies
COPY server/go.mod server/go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download

# Build. Copy only what the binary and the license generator need, so edits to
# the compose files, scripts, integration tests or docs under server/ don't
# invalidate the (slow, CGO + QEMU on arm64) compile layer below.
COPY server/cmd ./cmd
COPY server/internal ./internal
COPY server/tools ./tools
# Refresh the Go attribution manifest that internal/usecase/about embeds.
# Tolerant on purpose: the manifest is committed, so the endpoint works even if
# this step is skipped or the module cache lacks a LICENSE file — a failure here
# only means the embedded list stays at its committed state.
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go run ./tools/genlicenses || echo "WARNING: Go license generation failed; using the committed internal/usecase/about/open_source_go.json"
# No `-a`: forcing a rebuild of every package (incl. the sqlite3 C code) would
# defeat the build cache mounted here.
ARG VERSION=dev
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=1 GOOS=linux go build -ldflags "-linkmode external -extldflags '-static' -X github.com/jherrma/caldav-server/internal/version.Version=${VERSION}" -o server ./cmd/server

# Runtime stage
FROM alpine:3.24

RUN apk add --no-cache ca-certificates tzdata

# Create non-root user
RUN addgroup -g 1000 caldav && \
    adduser -u 1000 -G caldav -s /bin/sh -D caldav

WORKDIR /app

# Copy binary
COPY --from=builder /app/server .
# Copy the built SPA so the Go server serves it same-origin (see registerWebUI).
COPY --from=webbuilder /web/.output/public ./public

# Create data directory
RUN mkdir -p /data && chown caldav:caldav /data

USER caldav

EXPOSE 8080

# 127.0.0.1, not localhost: that resolves to ::1 first, and the server listens
# on IPv4 only. The shell form reads the port from the container's environment.
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
    CMD wget --no-verbose --tries=1 --spider "http://127.0.0.1:${CALDAV_SERVER_PORT:-8080}/health" || exit 1

ENTRYPOINT ["./server"]
