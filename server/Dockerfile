# Image for the Go server and the React bundle it serves, in one artefact.
#
# Build from the REPOSITORY ROOT, not from server/, because the web build lives
# in web/ and the Go module lives in server/:
#
#   docker build -f server/Dockerfile -t ghcr.io/muava12/pl_mail-go:latest .
#
# The PHP image (Dockerfile at the root) is untouched by this file. Both are
# built from the same context, so .dockerignore at the root decides what either
# one sees.

# ── 1. the React bundle ──────────────────────────────────────────────────────
# Node matches .nvmrc (24). The bundle writes dist/.vite/manifest.json, which the
# Go server reads at startup to find the hashed entry and CSS
# (server/internal/webui/webui.go:New) — a build without the manifest makes the
# server exit instead of serving a half-broken page.
FROM node:24-alpine AS web

WORKDIR /src/web

# Lockfile first: the dependency layer stays cached until package-lock.json
# changes, which is most of the build time.
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund

COPY web/ ./
RUN npm run build

# ── 2. the Go binary ────────────────────────────────────────────────────────
FROM golang:1.26-alpine AS gobuild

WORKDIR /src/server

COPY server/go.mod server/go.sum ./
RUN go mod download

COPY server/ ./

# Static binary, so the runtime stage needs no libc and no toolchain.
# -trimpath keeps the build path out of the binary; -s -w strips the debug
# tables, which nothing in a shipped image needs.
RUN CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /out/plmail ./cmd/plmail

# ── 3. the runtime ──────────────────────────────────────────────────────────
# Alpine, not distroless: the healthcheck in deploy/compose.yaml calls wget, and
# the wget that ships here is busybox's, so no extra package is needed for it.
# ca-certificates is not optional — the port talks TLS to IMAP servers.
FROM alpine:3.22

RUN apk add --no-cache ca-certificates \
    && adduser -D -H -u 10001 plmail

COPY --from=gobuild /out/plmail /usr/local/bin/plmail
COPY --from=web /src/web/dist /srv/web

# The listener and the webroot default to the same values the binary uses
# (-addr :8099, -webroot web/dist), overridden only where the paths differ
# inside the image: the bundle is at /srv/web, not ./web/dist.
ENV PLMAIL_ADDR=:8099 \
    PLMAIL_WEBROOT=/srv/web

EXPOSE 8099

# No healthcheck here on purpose: the probe depends on the listen address, and
# deploy/compose.yaml already owns it for every deployed container. Two probes
# would be two places to fix when the port changes.
# The server also does not need Postgres to answer /healthz (it opens a pool
# only for `plmail dbping` and `plmail import`), so a healthy container is not
# a claim that the database is reachable — see deploy/README.md.

USER plmail

ENTRYPOINT ["/usr/local/bin/plmail"]
