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

**On a schedule.** box-03 runs both jobs from systemd timers, as user `user`, through
`ops/run-scheduled.sh`. That wrapper writes `backups/run.log` with a start line and an exit status,
rotates the log at 5 MiB with one predecessor, and calls `ops/notify.sh` when the job fails. The
drill is safe to run on the live box apart from the minutes it uses one throwaway database's worth
of disk.

| Unit | When (box time, UTC) | Runs |
| --- | --- | --- |
| `plmail-backup.timer` → `plmail-backup.service` | daily 03:30 | `scripts/backup.sh`, keeps 7 archives |
| `plmail-drill.timer` → `plmail-drill.service` | Sunday 04:30 | `scripts/restore-drill.sh --latest` |

```bash
sudo systemctl start plmail-backup.service   # one backup now
sudo systemctl start plmail-drill.service    # one drill now
systemctl list-timers 'plmail-*'             # when they run next
```

Both timers carry `Persistent=true`, so a run missed while the box was down happens at the next
boot instead of vanishing. A failed run exits non-zero and calls `ops/notify.sh`, which posts to
ntfy or Telegram with the values in `ops/notify.conf` (mode 600): `PLMAIL_NTFY_TOPIC`, with an
optional `PLMAIL_NTFY_URL` and `PLMAIL_NTFY_TOKEN`, or the `PLMAIL_TELEGRAM_BOT_TOKEN` and
`PLMAIL_TELEGRAM_CHAT_ID` pair. That file is still unset on box-03, so a failure today writes a
`FAIL ... NOT DELIVERED` line to `backups/alerts.log` and reaches no phone. Adding the channel is
the owner's step; the delivery path itself was exercised against a local HTTP sink.

The units and both ops scripts live in this repository as `deploy/t39/systemd/` and
`deploy/t39/ops/`, with `notify.conf.example` for the config. On box-03 they are installed in
`/etc/systemd/system/` and `/data/home/appdata/plmail-go/ops/`.

## Rollback

1. Remove the DNS record and tunnel rule (Cloudflare).
2. `docker compose down` on cloudra01.
3. Restore the last good archive if the data is suspect: `scripts/restore.sh <archive>`.
4. Delete the database only if its data was test data, and say so first.
