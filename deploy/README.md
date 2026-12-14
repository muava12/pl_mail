# Deploy the Go server

Goal: get `ghcr.io/muava12/pl_mail-go` running on the host `cloudra01`, serving
the React bundle and `/healthz` on port 8099, against the Postgres that host
already runs. Nothing here is executed for you, and nothing here touches DNS.

Status today: **`mail.otomates.my.id` is not active.** No DNS record, no reverse
proxy and no tunnel ingress point at this stack yet. Until one exists, the
container is reachable only on the host's own addresses. Do not add the domain
before TLS termination is in place: the binary speaks plain HTTP.

## What the image is

`server/Dockerfile` builds three stages: Node 24 builds `web/dist`, Go 1.26
builds a static `plmail` binary, and Alpine carries the two together (binary at
`/usr/local/bin/plmail`, bundle at `/srv/web`, user `plmail`, uid 10001). No PHP
and no Postgres in it.

`deploy/compose.yaml` runs exactly one service, `plmail-go`. Postgres is the
host's own and is not defined there. It is not needed for `/healthz` to answer:
the server opens a pool only for `plmail dbping` and `plmail import`.

## Prerequisites on cloudra01

1. Docker Engine with the compose plugin (`docker compose version`).
2. The host's Postgres running, with the frozen schema applied. The binary never
   creates tables (`server/internal/store/store.go:3`), and it applies no DDL on
   its own: load `server/db/schema.sql` once with `psql`, the way
   `server/scripts/db-check.sh:43` does. Regenerate the file with
   `server/scripts/make-schema.sh` (`server/db/README.md`).
3. A GitHub token with `read:packages`, to pull from GHCR (the package is
   private). Only needed on the host, once:

   ```bash
   echo "$GHCR_TOKEN" | docker login ghcr.io -u muava12 --password-stdin
   ```

## Deploy

1. Put the repository (or just `deploy/`) on the host and `cd` to its root.

2. Write the environment file. Compose loads `.env` from the project directory,
   which is `deploy/` when you pass `-f deploy/compose.yaml`; `--env-file` is
   the explicit form of the same thing and the one to use if the file lives
   anywhere else.

   ```bash
   cat > deploy/.env <<'EOF'
   # The host's Postgres, seen from inside the container: host.docker.internal,
   # NOT 127.0.0.1 (inside the container that is the container itself).
   DATABASE_URL=postgresql://app:app@host.docker.internal:5432/app?sslmode=disable
   PLMAIL_ADDR=:8099
   PLMAIL_PORT=8099
   PLMAIL_IMAGE=ghcr.io/muava12/pl_mail-go:latest
   EOF
   chmod 600 deploy/.env
   ```

   Pin `PLMAIL_IMAGE` to a `vX.Y.Z` or `sha-<commit>` tag when the host must not
   drift. `latest` moves only on a `v*` tag.

3. Pull and start:

   ```bash
   docker compose -f deploy/compose.yaml pull
   docker compose -f deploy/compose.yaml up -d
   ```

4. Verify, on the host:

   ```bash
   curl -fsS http://127.0.0.1:8099/healthz            # -> ok
   docker compose -f deploy/compose.yaml ps           # -> healthy
   curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:8099/.well-known/jmap
   ```

   The last call must print `401`. A `200` there would mean the app-password
   check is gone; a `404` would mean the request fell through to the shell.

   Then check the database from inside the image, which is the only step that
   proves `DATABASE_URL` is right:

   ```bash
   docker compose -f deploy/compose.yaml run --rm plmail-go dbping
   ```

   `run` appends `dbping` to the image's entrypoint, and the subcommand reads
   `DATABASE_URL` from the container environment.

5. Open it in a browser at `http://<host>:8099/`. Expect the themed shell with
   the React placeholders (`/`, `/threads`, `/settings`).

## The app password a JMAP client uses

A JMAP client authenticates with an app password, and only its SHA-256 digest is
stored in `api_token`. The plaintext is not recoverable afterwards, so a box's
password file is minted, never hand-edited:

```bash
docker compose -f deploy/compose.yaml run --rm \
  -v "$PWD:/host" plmail-go \
  app-password -email owner@example.org -name "mail client" -write /host/app_password
```

`-v "$PWD:/host"` is what makes `-write` land on the host rather than on the
container's throwaway filesystem. The secret is printed once on stdout and
written to that path with mode 600. Every other app password is left alone, so a
second run does not sign out a phone that already works.

Point the deployment at the same file with `PLMAIL_APP_PASSWORD_FILE`, which is
what the **Self test** screen reads. It hashes the file and looks the digest up
in `api_token`, so an operator reads `no valid app password; file <path> does
not match any token` instead of a bare 401. Without the variable the row says no
file is configured, because there is then nothing to compare.

## When the domain gets switched on

Order matters, because the app is HTTP-only until something terminates TLS in
front of it:

1. Put a TLS terminator in front of `127.0.0.1:8099`: a Cloudflare tunnel in
   front of the host, or Caddy/nginx on the host itself.
2. Add the `mail.otomates.my.id` DNS record as part of that same step. A
   proxied CNAME for the tunnel, or an A record if a host reverse proxy
   terminates TLS itself.
3. Only then add the ingress rule pointing at `http://127.0.0.1:8099`.
4. Re-run the verification in Deploy step 4 through the public name, and confirm the
   `plmail_theme` cookie survives the proxy unchanged.

## Rollback

```bash
PLMAIL_IMAGE=ghcr.io/muava12/pl_mail-go:sha-<previous commit> \
  docker compose -f deploy/compose.yaml up -d
```

No data lives in the container: the schema, the mailbox rows and the sync ledger
are all in Postgres, which this stack never modifies structurally.

## Rebuilding by hand

```bash
# From the repository root. The context is the root because the Dockerfile
# copies web/ and server/.
docker build -f server/Dockerfile -t ghcr.io/muava12/pl_mail-go:local .
```

Do not push a hand-built image over a release tag. Let
`.github/workflows/go-image.yml` publish: `git tag vX.Y.Z && git push origin vX.Y.Z`.
