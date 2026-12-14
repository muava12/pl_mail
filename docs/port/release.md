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
  `openssl rand -base64 32`. A key that is set and is not base64 of 32 bytes stops the boot with a
  sentence naming the length it found (issue #175); a key that is not set at all is still supported,
  and then the server starts with a random session key and every session ends at the next restart.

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

## Browser suite: a stored session, and the two commands

The Go app's browser checks signed in through the login form, because each one started its own
server and could seed an owner for it (`server/scripts/inbox-proof.sh` and its siblings). The
deployed app cannot be seeded that way. Its account signs in with a password and a TOTP code, and a
suite that needs either of those cannot be rerun by anybody.

So the suite starts from a stored session instead: the real sealed `plmail_session` cookie, minted
once with the server's own sealing (`internal/auth`), written as the `storageState` file Playwright
loads. No step in the suite types a password, and the first thing it asserts is that the app
answered instead of the login form.

- **Where it lives.** `/data/home/appdata/plmail-go/ops/browser-state.json` on box-03, mode 600, one
  cookie for `https://mail.otomates.my.id`, no `origins`. `PLMAIL_E2E_STATE` overrides the path.
- **What it is.** A live credential for the session's whole life, which is 30 days
  (`auth.SessionTTL`). `server/scripts/e2e-go.sh` refuses a file that is missing, group-readable,
  without the cookie, or past its expiry, and names the command below when it does.
- **When it ends.** A password change, a password reset, or the expiry. The cookie carries a
  fingerprint of the password hash, not the hash, and the app compares that print on every request,
  so a new password refuses every cookie the old one minted. Mint again, run again.

**1. Mint the session.** Build the tool, run it inside the container that already holds
`APP_ENCRYPTION_KEY` and `DATABASE_URL` (so neither is copied anywhere), and install the file at
the path above. It prints the path, the address and the expiry, never the cookie. The build is
static on purpose: the container is alpine, and a binary built with cgo says
`no such file or directory` there.

```bash
CGO_ENABLED=0 GOOS=linux go build -trimpath -o /tmp/plmail-session ./server/cmd/plmail-session
scp -q /tmp/plmail-session box-03:/tmp/plmail-session
ssh box-03 'set -eu
C=plmail-go-t39-plmail-go-1
EMAIL=$(docker exec plmail-go-t39-db-1 psql -U app -d app -tAc "select email from \"user\" order by id limit 1")
docker cp /tmp/plmail-session $C:/tmp/plmail-session >/dev/null
docker exec $C /tmp/plmail-session -email "$EMAIL" -out /tmp/browser-state.json -origin https://mail.otomates.my.id
docker cp $C:/tmp/browser-state.json /tmp/browser-state.json >/dev/null
docker exec -u root $C rm -f /tmp/plmail-session /tmp/browser-state.json
install -m 600 /tmp/browser-state.json /data/home/appdata/plmail-go/ops/browser-state.json
rm -f /tmp/browser-state.json /tmp/plmail-session
ls -l /data/home/appdata/plmail-go/ops/browser-state.json'
```

**2. Run the suite.** It reads that file and never signs in.

```bash
server/scripts/e2e-go.sh              # --state-only checks the file and stops
```

The browser is a laptop's, not the box's, when the box carries no Playwright browsers: copy the
file once (`scp box-03:/data/home/appdata/plmail-go/ops/browser-state.json
~/.config/plmail/e2e-go/browser-state.json`, then `chmod 600`), and run
`PLMAIL_E2E_STATE=~/.config/plmail/e2e-go/browser-state.json server/scripts/e2e-go.sh`. The copy is
the same credential, so it lives in a directory only its owner can read.

**What it covers.** The flows the owner clicks on the domain: the inbox draws the rows the list
route answers for this session, a row opens its own thread, the avatar menu opens with the
reference's five rows and Escape closes it and returns focus, Settings → Accounts lists the
account and the Add account form's OAuth tab replaces the password panel (Cancel saves nothing), and
Settings → Security shows the two-factor state and the recovery-code count the API answers.

**What it does not cover.** Anything that writes: no save, no delete, no send. Nothing on the admin
queue, no mobile width, no attachment, and no login or logout path. Those need a database of the
run's own, which is what the proof scripts under `server/scripts` start; this suite runs against a
deployment that holds the owner's real mail, so it opens forms and saves nothing.

## Backup and restore, exercised

A backup nobody has restored is a hypothesis, so the cutover (#116) waits on a drill run that
prints PASS. Three scripts under `scripts/` do it, and they default to the box-03 proof stack
(compose project `plmail-go-t39`, `/data/home/appdata/plmail-go`, volumes `pgdata` and `blobs`).
Every value is an environment override (`PLMAIL_COMPOSE_DIR`, `PLMAIL_DB_NAME`,
`PLMAIL_BLOB_VOLUME`, `PLMAIL_BACKUP_DIR` — default `${PLMAIL_COMPOSE_DIR}/backups` — and
`PLMAIL_KEEP`), so the same scripts serve the production box without an edit.

**Take one.**

```bash
scripts/backup.sh                 # newest archive in $PLMAIL_BACKUP_DIR, keeps 7
```

It writes one `plmail-<project>-<UTC stamp>.tar.gz` holding `db.dump` (`pg_dump --format=custom`,
schema, data and pgvector), `blobs.tar.gz` (the blob volume read-only), `manifest.txt` (host,
images, server version, row counts) and `sha256sums.txt`. The live stack is untouched: `pg_dump`
takes `ACCESS SHARE` locks, the volume is mounted `:ro`, and the archive only appears once all four
members exist, so a failed run leaves nothing restorable behind.

**Put it back.**

```bash
scripts/restore.sh <archive.tar.gz> [database] [blob-volume]
```

Checksums are verified before the first write, the database is restored with
`--single-transaction` (all of it or none of it), and the blob volume defaults to
`<project>_blobs_restored`. It refuses a target that already holds tables, and a non-empty volume,
unless `PLMAIL_FORCE=1` says to overwrite.

**Prove it.**

```bash
scripts/restore-drill.sh --latest # restores into plmail_drill_<stamp> and drops it again
```

The drill restores the newest archive into a throwaway database and a throwaway volume in the same
cluster, compares `message`, `mailbox`, `account` and `user` against the live source, compares the
blob file count and bytes, prints the table, and exits non-zero on any mismatch. Run on box-03 on
2026-12-12:

```text
table          source   restored result
message           883        883     ok
mailbox             1          1     ok
account             1          1     ok
user                1          1     ok
blobs              source   restored     ok
  files                 7          7
  bytes            257674     257674

note      source unchanged since the archive was taken

DRILL PASS  plmail-plmail-go-t39-20261212T205832Z.tar.gz restores to the same counts as instabox-box-03
```

The drill shares its restore code with `scripts/restore.sh` deliberately: a drill that proves a path
the operator never runs proves nothing.

**What neither command proves.** The archive is four files taken a second apart, not one atomic
snapshot: a message that lands between `pg_dump` and the tar of the blob volume is in the dump with
its attachment missing. Closing that window means stopping writes, which is why the drill counts
files and rows instead of claiming a consistent snapshot. The archive also carries no
`APP_ENCRYPTION_KEY`, on purpose: a dump of sealed `enc:v1` values without the key is useless to a
thief, and the key is useless inside the same archive as the ciphertext. Back the key up separately
and restore it into the compose environment by hand. Nor does a row count show that the restored
stack serves mail: that is the smoke test above, run against the restored stack.

**On a schedule.** The drill is safe to run from cron on the live box, apart from the minutes it uses
one throwaway database's worth of disk. A nightly `backup.sh` and a weekly
`restore-drill.sh --latest` are the schedule; a failure needs to reach the owner, which is the alert
half of #118.

## Rollback

1. Remove the DNS record and tunnel rule (Cloudflare).
2. `docker compose down` on cloudra01.
3. Restore the last good archive if the data is suspect: `scripts/restore.sh <archive>`.
4. Delete the database only if its data was test data, and say so first.
