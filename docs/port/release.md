# Release plan: image → cloudra01 → mail.otomates.my.id

Not executed. This is the checklist for the last step, with the gates that must be open first and the
steps that cannot be undone without asking.

## Gates: the app is not deployable yet

A container shipped today would serve an empty shell. It has no login, no account setup, no JMAP
method dispatch over HTTP, and no data path from Postgres to the UI. Deploying it would put a broken
app on a public domain, which is worse than a delayed launch.

Open these first:

| Gate | Where it lands | State |
| --- | --- | --- |
| Login, first-run setup, app passwords | P15 auth slice | not started |
| JMAP dispatch over HTTP (`/jmap/api`) | P03 | library chosen, no route wired |
| `Email/query` + `Email/get` handlers | GO-1 slice | in progress |
| React mail rows, thread view | UI-1/UI-2 slices | in progress |
| One real mailbox imported end to end | P01 + P02 | proven only against `imapmemserver` |

## Deploy notes the box-03 run (#39) paid for

Two requirements a deployer must meet. Both are cheaper to read here than to learn from a failed boot.

- **Postgres 18.** `server/db/schema.sql` runs `SET transaction_timeout = 0`, which Postgres 16 rejects with
  `unrecognized configuration parameter "transaction_timeout"`. Use Postgres 18, which is what
  `compose.pgvector.yaml` and `compose.go-port.yaml` run. Do not edit the frozen schema to fit an older
  server.
- **`APP_ENCRYPTION_KEY` is base64.** `server/internal/enc/secretbox.go` decodes it with
  `base64.StdEncoding` and rejects a hex key. Generate one with
  `openssl rand -base64 32`. Without a usable key the server starts with a random session key and every
  session ends at the next restart.

## Step 1: image on GHCR

- `server/Dockerfile`: multi-stage, web build then Go build, final image with the binary and `web/dist`.
- `.github/workflows/go-image.yml`: build and push `ghcr.io/muava12/pl_mail-go` on a `v*` tag and on
  `workflow_dispatch`, using `GITHUB_TOKEN` with `packages: write`.
- Reversible: an image push harms nothing. Old tags can be deleted.

## Step 2: deploy on cloudra01

Host: `cloudra01`. Everything below runs over mcpproxy `ssh:*` (never `filesystem:*`, which only reaches
`sumo-a`).

1. Create `/opt/plmail-go/compose.yaml` from `deploy/compose.yaml`.
2. A Postgres the app may use: either the host's shared instance with its own database and role, or the
   `compose.go-port.yaml` database with a volume. Password comes from a host `.env`, never from chat.
3. `docker compose pull && docker compose up -d`, then check `/healthz` on the host.
4. Verify with a real request: `curl -s localhost:8099/healthz` and a JMAP session call with an app
   password.

**Irreversible-ish:** starting a service and writing a database on a shared host. It is reversible with
`compose down`, but the Postgres data is not something to recreate casually, so this step gets an
explicit go before it runs.

## Step 3: reachable at mail.otomates.my.id

Use mcpproxy `cloudflare` (see the `cloudflare-tunnel-expose` skill): add a tunnel ingress rule pointing
at the compose service's port, then a proxied CNAME `mail.otomates.my.id` to the tunnel.

**Irreversible in effect:** a DNS record and a tunnel rule change what the public internet resolves.
They are editable back, but the change window exposes whatever the container serves. Explicit go
required, and the domain must not point at the app until the gates above are open.

## Step 4: smoke test on the domain

- `https://mail.otomates.my.id/healthz` returns 200.
- The shell loads with `data-theme` painted server-side.
- A JMAP session call with an app password returns a Session object.
- The inbox renders rows from an imported mailbox.

## Rollback

1. Remove the DNS record and tunnel rule (Cloudflare).
2. `docker compose down` on cloudra01.
3. Delete the database only if its data was test data, and say so first.
