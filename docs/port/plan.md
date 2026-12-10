# plMail → Go + React: full-parity port plan

Goal: a port of plMail with parity of every feature, backend in Go, frontend in React.
Reference: `https://github.com/karatektus/pl_mail` at commit `476bb7f3b0b18abee8594c70bd0a1ca67644451b` (release v0.5.0).
Working fork: `https://github.com/muava12/pl_mail`, cloned at `/home/mimin/projects/pl_mail`,
with `upstream` pointing at the original repo.

This plan is the deliverable. No port code is written yet.

## What changes

The PHP/Symfony server becomes a Go server that speaks the same JMAP API and stores the same data in
Postgres. The Twig/Turbo/Stimulus UI becomes a React app that talks JMAP. Everything else, meaning
IMAP sync, calendar sync, contacts, file integrations, crypto, AI, admin, keeps its behaviour.

Parity target is the feature list of the reference commit, not the feature list of an older release.

## Size, measured

Measured with `find`/`wc`/`rg` on the reference clone. Not estimated.

| Layer | Files | Lines |
| --- | --- | --- |
| `src/Service` | 638 | 147k |
| `src/Domain` | 406 | (inside the 335k src total) |
| `src/Infrastructure` | 211 | |
| `src/Jmap` | 157 | 26k |
| `src/Controller` | 145 | 35k |
| `src/Repository` | 126 | 24k |
| `src/Command` | 118 | 18k |
| `src/Entity` | 86 | 19k |
| `src/Form` | 28 | 4k |
| `src/Security` | 26 | 2.5k |
| `src` total | 2007 | 335k |
| `tests` | 1049 | 261k |
| `templates` (twig) | 411 | 52k |
| `assets` (js+ts) | | 61k |
| migrations | 248 | |

Surface counts: 19 controller areas, 19 JMAP method areas (79 method classes), 118 console commands,
60 message handlers, 48 files with Twig macros, 128 files emitting Turbo Streams, 70 files with
Doctrine lifecycle callbacks, 2FA + OIDC + 9 file-provider integrations.

### Corrected by the UI inventory

The inventory cited file:line and overturned three numbers that came from the README:

| Claim | Corrected fact | Evidence |
| --- | --- | --- |
| 41 themes | **39** theme cases: 7 classic plus 32 logo palettes | `src/Domain/Enum/Theme/Theme.php:9-55` |
| 6 locales | **5** real locales (en, de, fr, zh_CN, ja) plus `en_PI` as a test pseudo-locale | `config/packages/translation.yaml:6` |
| ~690 e2e tests in ~95 files | **193** Playwright spec files; the `e2e.yml` comment is stale | `find tests/e2e -name '*.spec.ts'` |

Also measured: 411 twig files are **350 `_`-prefixed partials and 61 pages**, 125 of them use
`<turbo-frame>`; 215 JS files, of which 167 are Stimulus controllers; **no JS bundler at all** (an
importmap of CDN packages plus Tailwind compiled inside PHP); 1001 PHPUnit test classes; 8 rate
limiters, each with a comment naming the incident that added it.

Size conclusion: this is a port of roughly 600k lines of behaviour, not a rewrite of a small app.
A single person doing all of it is a months-long project. The phases below exist so each one ships
something usable.

## Ecosystem decisions

| Need | Choice | Evidence |
| --- | --- | --- |
| IMAP client and server | `github.com/emersion/go-imap/v2` (`imapclient`, `imapserver`), MIT | [pkg.go.dev](https://pkg.go.dev/github.com/emersion/go-imap/v2/imapserver), v2.0.0-beta.9 |
| JMAP protocol layer | **`github.com/yno9/go-jmapserver` v0.1.4** (settled by the bakeoff) | `docs/port/bakeoff.md`, spike in `server/spike/yno9/` |
| JMAP wire types | `git.sr.ht/~rockorager/go-jmap`, pulled in by the framework | `server/spike/yno9/go.sum` |
| Prior art, JMAP over IMAP+SMTP in Go | `monperrus/jmap-proxy-go` | [repo](https://github.com/monperrus/jmap-proxy-go) |
| Database | Postgres, same extensions, same schema shape | migrations create `pg_trgm`, `vector`, `btree_gist` |
| React stack | Vite + TypeScript + React Router + TanStack Query, TipTap for compose | [inferred] standard choice, no plMail constraint |
| Realtime | keep Mercure | the hub is **already a Go binary** embedded in the worker: `Dockerfile:11-20` |

The reference has no JS build step. It ships an importmap of CDN packages and compiles Tailwind
inside PHP. The React port adds a bundler and takes over the CSS pipeline. That is a change, not a
translation.

The JMAP choice is settled: `go-jmapserver` v0.1.4. The bakeoff ran on 2026-12-10 and its evidence is
in `docs/port/bakeoff.md`, with a committed spike and check in `server/spike/yno9/`. Two candidates
failed for reasons that have nothing to do with taste:

- `naust-jmap` resolves to a module with **zero Go files** at `@latest`; only a README, a LICENSE and
  two empty directories.
- `yarilo/v2` is a whole mail server needing Go 1.27.4, Redis and Prometheus, not a library to embed.

## Landing order and dependencies

Independent branches from trunk: P01, P06, P15.
Everything else waits for the PR named in `Depends on`.

| PR | Name | Depends on | Days [guess] | Review gate |
| --- | --- | --- | --- | --- |
| P00 | Scaffold, domain model, JMAP bakeoff | — | 5 | yes |
| P01 | IMAP client and sync state machine | P00 | 12 | |
| P02 | Message store, MIME, search index | P01 | 15 | |
| P03 | JMAP core: session, auth, Email/Mailbox/Thread | P02 | 12 | |
| P04 | Send path: SMTP, submission, drafts | P03 | 8 | |
| P05 | Filters and rules engine | P03 | 8 | |
| P06 | React shell: layout, themes, i18n, shortcuts | P00 | 9 | yes |
| P07 | React inbox, thread, search | P03, P06 | 10 | yes |
| P08 | React compose, attachments, blobs | P04, P07 | 6 | yes |
| P09 | Real-time push and notifications | P03, P07 | 4 | |
| P10 | Calendar: store, recurrence, views | P03 | 15 | yes |
| P11 | Calendar sync: Google, Microsoft, CalDAV | P10 | 12 | |
| P12 | Contacts: vCard, autocomplete, merge | P02, P03 | 8 | |
| P13 | File integrations, 9 drivers | P02, P03 | 10 | |
| P14 | Settings and admin area | P03, P06 | 18 | yes |
| P15 | Auth: OAuth, OIDC, 2FA, device pairing | P00 | 10 | yes |
| P16 | Long tail: tasks, templates, sharing, insight, webhooks | P14, P15 | 10 | yes |
| P17 | Crypto: PGP keyring, S/MIME, WKD | P02 | 15 | |
| P18 | AI features: search, draft, summarise, translate, tabs | P03 | 8 | |
| P19 | Backup, restore, data migration from plMail | P02 | 6 | |
| P20 | Parity harness and release gate | all | 8 | yes |

Sum: 209 dev-days of estimate `[guess]` from this session's line counts. **Superseded** by the worker
reports, which slice the work finer and come out higher: see *Slice-level sizes* below. Revised plan
budget is 300 to 400 dev-days, which is about 20 months for one person and 7 months for three.

## Per-PR detail

Each PR is one change with its own evidence. A PR counts as verified only when its unit, live and
perf boxes are all checked. `n/a` needs a written reason.

### P00 — Scaffold, domain model, JMAP bakeoff

- [ ] Depends on: nothing. Branch from trunk.
- [ ] Files: `go.mod`, `cmd/plmail/main.go`, `internal/`, `migrations/0001_baseline.sql`, `web/`
  (Vite + TS + React), `docker-compose.yml`, `GLOSSARY-MAP.md`, `docs/adr/0003-*.md`
- [ ] Change: server answers `GET /healthz` and a minimal `GET /.well-known/jmap`; React shell
  renders `Hello`; the JMAP bakeoff compares `naust-jmap`, `go-jmapserver`, `jmapcore` on
  Email/get + Email/query against the reference schema.
- [ ] Result you see: `docker compose up` serves the React shell over TLS, and the bakeoff note names
  the winner with the code that produced it.
- [ ] Unit: `go test ./...` and `npm run test` in `web/` both pass.
- [ ] Live: `curl -k https://localhost/healthz` returns 200; `curl -k https://localhost/.well-known/jmap`
  with a `plmail_…` token returns a Session with `capabilities`.
- [ ] Perf: n/a, nothing to measure.

### P01 — IMAP client and sync state machine

- [ ] Depends on: P00.
- [ ] Files: `internal/imap/`, `internal/store/sync_state.go`, `migrations/0002_sync_state.sql`.
- [ ] Change: one sync worker per account. State machine per mailbox:
  `disconnected → connecting → idling → catching_up → error`, stored in `sync_state` with
  `uidvalidity`, `uidnext`, `highestmodseq`. Reference behaviour: `src/Service/Imap/ImapAccountSyncer.php`,
  `src/Service/Imap/MailboxSyncer.php`, `src/Infrastructure/ImapClient/ImapMailboxState.php`.
- [ ] Result you see: `plmail sync --account 1` fills a mailbox, and a kill -9 during sync resumes
  from the stored UID instead of refetching.
- [ ] Unit: state-machine table test; `imapserver` as an in-process fake.
- [ ] Live: sync a real 10k-message mailbox, run it twice, second run fetches 0 new UIDs.
  A kill -9 mid-catchup resumes and converges to the same message count.
- [ ] Perf: messages per second on the 10k mailbox, measured on the same host as the reference
  baseline. Fail if below the reference. Reference baseline is measured first and recorded here.

### P02 — Message store, MIME, search index

- [ ] Depends on: P01.
- [ ] Files: `internal/store/message.go`, `internal/mime/`, `migrations/0003_search.sql`,
  `internal/search/`.
- [ ] Change: MIME parsing to body parts with `tsvector` for full text, `pg_trgm` for fuzzy,
  `vector` for semantic. Postgres extensions match the reference (`pg_trgm`, `vector`, `btree_gist`).
  Reference behaviour: `zbateson/mail-mime-parser` usage plus `symfony/html-sanitizer`.
- [ ] Result you see: `plmail index --rebuild` fills the search index, and `from:x subject:y has:attachment`
  returns the same hit count as the reference on the same data.
- [ ] Unit: MIME fixtures for the 10 hardest real-world messages; query-syntax parser tests.
- [ ] Live: search a migrated mailbox with the 6 query operators, diff hit counts against the
  reference server on the same dump.
- [ ] Perf: `Email/query` p95 over 100k messages. Baseline measured on the reference PHP server first.

### P03 — JMAP core: session, auth, Email/Mailbox/Thread

- [ ] Depends on: P02.
- [ ] Files: `internal/jmap/`, `internal/auth/apppassword.go`, `migrations/0004_accounts.sql`.
- [ ] Change: app passwords (`plmail_<64 hex>`, SHA-256 only, `lastUsedAt` at most every 5 minutes),
  Bearer and Basic, `Email/get|query|changes`, `Mailbox/*`, `Thread/*`, `SearchSnippet/get`,
  `Identity/get`. Reference: `docs/CLIENT_DEVELOPMENT.md` §3, `src/Jmap/Controller/JmapSessionController.php`.
- [ ] Result you see: `ltt.rs` and `Sterna` connect and read the inbox, unchanged.
- [ ] Unit: RFC 8620 request envelope, `createdIds`, result references, error shape
  (`urn:ietf:params:jmap:error:unauthorized` with `WWW-Authenticate`).
- [ ] Live: point the two known JMAP clients at the Go server and open the inbox.
- [ ] Perf: p95 of a 4-call `Email/query` + `Email/get` batch. Reference baseline first.

### P04 — Send path

- [ ] Depends on: P03.
- [ ] Files: `internal/smtp/`, `internal/submission/`, `migrations/0005_submission.sql`.
- [ ] Change: `EmailSubmission/set` with envelope and `onSuccessUpdateEmail`, undo-send delay,
  drafts, aliases per identity. Reference: `src/Service/Mail`, `src/Jmap/Method/Mail/EmailSubmissionSetMethod.php`.
- [ ] Result you see: draft saved, message sent, mailbox updated to `$sent` in one call chain.
- [ ] Unit: submission failure paths, partial failure `notCreated` maps.
- [ ] Live: send through a real SMTP relay to a test address and read it back over IMAP.
- [ ] Perf: time from `EmailSubmission/set` to message visible in the sent mailbox. Baseline first.

### P05 — Filters and rules engine

- [ ] Depends on: P03.
- [ ] Files: `internal/rule/`, `migrations/0006_rules.sql`.
- [ ] Change: any/all/none tree, plain-English restatement, count against real mail before save,
  apply to mail that arrived earlier, and the header-rule vs model-rule precedence. Reference:
  `src/Service/Rule` (10 files, 1.7k lines).
- [ ] Result you see: the rule editor counts and restates a nested rule before it is saved, and the
  re-sort of a mailbox converges in the background.
- [ ] Unit: tree evaluation truth table; precedence order test.
- [ ] Live: create a nested rule, apply it to existing mail, verify counts match the preview.
- [ ] Perf: messages per second while re-sorting a 10k mailbox. Baseline first.

### P06 — React shell

- [ ] Depends on: P00.
- [ ] Files: `web/src/app/`, `web/src/theme/`, `web/src/i18n/`, `web/src/routes.tsx`.
- [ ] Change: routing, layout, 39 themes and 10 logo motifs as tokens, motion tiers, 5 locales,
  keyboard shortcut layers as a table rather than conditionals. Reference: `assets/` (167 Stimulus
  controllers), `templates/_layout`, `src/Domain/Enum/Theme/Theme.php:9-55`.
- [ ] Result you see: the app shell loads with the theme and locale chosen from settings, and
  shortcuts are listed in one table a new developer can read.
- [ ] Constraint: the reference paints appearance **server-side** into `<html>` attributes
  (`templates/_layout/app.html.twig:27-33`) and falls back to a cookie for anonymous visitors. The
  Go server must emit the same attributes, or React re-skins on every navigation.
- [ ] Unit: theme token snapshot for all 39 themes and 10 motifs; locale key coverage check.
- [ ] Live: switch theme and locale in the running app, reload, both persist and no flash appears.
- [ ] Perf: first paint of the shell. Baseline is the reference PHP shell, measured first.

### P07 — React inbox, thread, search

- [ ] Depends on: P03, P06.
- [ ] Files: `web/src/mail/`, `web/src/search/`, `web/src/thread/`.
- [ ] Change: unified inbox, inbox tabs, thread view with collapsed replies, search-as-you-type with
  marked match windows, drag to folder/label/starred/unread. Reference: `templates/mail` (45),
  `templates/thread` (16), `templates/search`.
- [ ] Constraint: four behaviours come from Turbo and must be rebuilt in React Router, not translated:
  back-button layers (`assets/history_layer.js`), optimistic row removal (`optimistic_rows.js`),
  cross-page selection (`mail_selection.js`), and the DOM merge that keeps scroll position. The
  ported e2e specs assert all four.
- [ ] Result you see: a demo-data inbox behaving like the reference screenshots.
- [ ] Unit: interaction tests for drag targets that accept or refuse, tab persistence across a new
  message.
- [ ] Live: keyboard-only pass through inbox, thread, search. Drag a thread onto a folder and a label.
- [ ] Perf: inbox first paint and thread open, both against the reference baseline.

### P08 — React compose and attachments

- [ ] Depends on: P04, P07.
- [ ] Files: `web/src/compose/`, `web/src/blob/`.
- [ ] Change: rich text compose, autocomplete, undo send, attach from local and from integrations.
  Reference: `templates/compose` (18).
- [ ] Result you see: reply, forward, attach, send, and undo-send within the timeout.
- [ ] Unit: undo-send timer and cancel; attachment size and type limits.
- [ ] Live: compose a message with two attachments and one Drive file, send it, read it back.
- [ ] Perf: keystroke-to-paint in a 5k-word draft. Reference baseline first.

### P09 — Real-time push and notifications

- [ ] Depends on: P03, P07.
- [ ] Files: `internal/push/`, `internal/sse/`, `web/src/notifications/`.
- [ ] Change: keep Mercure. The reference already runs the Mercure 1.0 hub as a **Go binary** inside
  the worker (`Dockerfile:11-20`), so the port reuses it. Build only `PushSubscription/*`, the
  topic-grant token minting, the React client, browser notifications and web-push.
  Reference: `src/Infrastructure/Mercure`, `src/Service/Push`, `minishlink/web-push`.
- [ ] Result you see: new mail appears without reload, notification fires when the tab is hidden.
- [ ] Unit: subscription state changes; reconnect with `Last-Event-ID`.
- [ ] Live: send mail from another account, watch the browser update within 2 seconds.
- [ ] Perf: delivery latency p95 from IMAP arrival to browser paint. Baseline first.

### P10 — Calendar

- [ ] Depends on: P03.
- [ ] Files: `internal/calendar/`, `migrations/0007_calendar.sql`, `web/src/calendar/`.
- [ ] Change: JSCalendar store, server-side recurrence materialisation to a bounded horizon,
  `CalendarEvent/query` with `expandRecurrences`, week grid, invitations answered in place, share and
  booking links. Reference: `src/Service/Calendar`, `src/Jmap/Method/Calendar` (6 methods),
  `templates/calendar` (29).
- [ ] Result you see: month view drawn from one query per month, and an invitation answered in place
  lands in the calendar.
- [ ] Unit: recurrence expansion at DST boundaries; occurrence id opacity.
- [ ] Live: create a weekly event with an override, answer an invitation, open the month view.
- [ ] Perf: one-month query time over 5k events. Baseline first.

### P11 — Calendar sync

- [ ] Depends on: P10.
- [ ] Files: `internal/calendar/sync/`, `internal/oauth/`.
- [ ] Change: two-way sync with Google, Microsoft and CalDAV, token refresh, sync failure reporting.
  Reference: `src/Service/Calendar` plus `league/oauth2-google`, `thenetworg/oauth2-azure`.
- [ ] Result you see: an event created locally appears upstream and the reverse.
- [ ] Unit: token expiry path; delta sync after a revoked token.
- [ ] Live: three real accounts, one per provider, each doing create, update, delete both ways.
- [ ] Perf: sync round time for 1k events. Baseline first.

### P12 — Contacts

- [ ] Depends on: P02, P03.
- [ ] Files: `internal/contacts/`, `migrations/0008_contacts.sql`, `web/src/contacts/`.
- [ ] Change: vCard mapping, `ContactCard/*`, autocomplete, duplicates, merge with undo, contact
  photos. Reference: `src/Service/Contacts/VCardMapper.php` (1.4k lines), `templates/contacts` (18).
- [ ] Result you see: import a 1k-card address book, autocomplete in compose, merge two duplicates
  and undo it.
- [ ] Unit: vCard round trip on the fixtures from the reference tests.
- [ ] Live: import, autocomplete, merge, undo on a real address book.
- [ ] Perf: autocomplete p95 over 10k contacts. Baseline first.

### P13 — File integrations

- [ ] Depends on: P02, P03.
- [ ] Files: `internal/integration/`, `internal/integration/drivers/`.
- [ ] Change: one driver interface, 9 drivers (Drive, Photos, OneDrive, Dropbox, Nextcloud, OpenCloud,
  Immich, Paperless-ngx, WebDAV), token manager, URL validator, trusted host list. Reference:
  `src/Service/Integration/IntegrationDriverRegistry.php` and siblings.
- [ ] Result you see: browse and attach a file from each configured provider.
- [ ] Unit: driver contract tests run against a fake server per driver family.
- [ ] Live: attach one file from each provider a token exists for.
- [ ] Perf: browse latency per provider. Baseline first.

### P14 — Settings and admin

- [ ] Depends on: P03, P06.
- [ ] Files: `web/src/settings/`, `web/src/admin/`, `internal/admin/`.
- [ ] Change: the 52 settings controllers and 90 settings templates become settings screens with one
  schema; admin shows workers, queue, push health, logs and release notices. Reference:
  `src/Controller/Settings`, `src/Controller/Admin` (15 controllers, 44 templates).
- [ ] Constraint: settings live in five stores, and the port must keep all five. User embeddables
  (`Appearance`, `AiPreferences`, `MessageList`, `CategorySorting`), the `user.settings` jsonb bag for
  the long tail, per-account settings on `Account`, instance entities (`OidcConfig`, `FcmConfig`,
  `WorkerSettings`, `UpdateCheck`), plus YAML and env. Evidence: `src/Entity/User/User.php:107-108,356`.
- [ ] Result you see: every reference setting has a screen and persists across restart.
- [ ] Unit: settings schema test asserting one entry per reference setting, so a missing setting fails.
- [ ] Live: change 10 settings, restart, verify all 10 persisted.
- [ ] Perf: settings page load. Baseline first.

### P15 — Auth, OAuth, OIDC, 2FA, device pairing

- [ ] Depends on: P00.
- [ ] Files: `internal/auth/`, `internal/oidc/`, `internal/oauth/`, `web/src/auth/`.
- [ ] Change: password login, TOTP and backup codes, trusted devices, OIDC with Authentik and
  Keycloak, OAuth for Gmail and Microsoft, app-password management UI, device pairing. Reference:
  `src/Security` (26 files), `src/Service/Oidc` (9), `src/Service/OAuth` (6), `scheb/2fa-*`.
- [ ] Constraint: four credential kinds sit on four firewalls, and an app password opens **both** JMAP
  and CalDAV (`src/Security/ApiTokenAuthenticator.php:20-40`, `config/packages/security.yaml:15-86`).
- [ ] Constraint: 8 rate limiters, each with an incident comment, plus browser-side prelogin KDF
  stretching and 15 named stateless CSRF ids. Porting "just the login form" silently drops them
  (`config/packages/rate_limiter.yaml:2-120`, `config/packages/csrf.yaml:1-60`).
- [ ] Constraint: remember-me tokens are database rows, revoked by deleting the row
  (`config/packages/security.yaml:104-128`).
- [ ] Result you see: log in with password + TOTP, then with OIDC, then pair a phone.
- [ ] Unit: TOTP window, backup code single use, OIDC state and nonce, each rate limiter's window.
- [ ] Live: three real logins, one per method, on the running stack.
- [ ] Perf: n/a, interactive only.

### P16 — Long tail

- [ ] Depends on: P14, P15.
- [ ] Files: `internal/tasks/`, `internal/template/`, `internal/sharing/`, `internal/insight/`,
  `internal/webhook/`, `web/src/` screens per area.
- [ ] Change: tasks (`Task/*`, 22 service files), message templates, sharing links, insight page,
  webhooks, aliases, labels, push devices, demo mode, what's-new. Reference: controller areas `Task`,
  `Sharing`, `Insight`, `Webhook`, `Demo`, `Alias`, `Label`.
- [ ] Result you see: each area has its screens and its API methods, and the parity matrix row for the
  area is checked.
- [ ] Unit: one behaviour test per area.
- [ ] Live: one end-to-end scenario per area.
- [ ] Perf: n/a per area, covered by P03 numbers.

### P17 — Crypto

- [ ] Depends on: P02.
- [ ] Files: `internal/crypto/`, `migrations/0009_keys.sql`, `web/src/crypto/`.
- [ ] Change: PGP keyring, `ContactKey/lookup|get`, recipient policy, S/MIME signer, WKD lookup,
  decrypted-mail queue. Reference: `src/Service/Crypto` (4 controllers, 1.1k lines),
  `src/Jmap/Method/Keys` (7 classes).
- [ ] Result you see: a signed message verifies, an encrypted message decrypts, a WKD key resolves.
- [ ] Unit: fixtures for signed, encrypted and mixed messages; WKD z-base-32 parsing.
- [ ] Live: exchange signed and encrypted mail with a real PGP user.
- [ ] Perf: n/a, correctness only.

### P18 — AI features

- [ ] Depends on: P03.
- [ ] Files: `internal/ai/`, `internal/ai/jobs.go`, `web/src/ai/`.
- [ ] Change: Ollama or any OpenAI-compatible endpoint, semantic search, draft reply, thread summary,
  translation, tab sorting, `AiJob/*`. Off by default, each feature switched on separately. Reference:
  `src/Service/Ai`, `src/Jmap/Method/Ai` (2 classes).
- [ ] Result you see: with a local Ollama, semantic search returns labelled results after real matches.
- [ ] Unit: prompt assembly with the context-window cut; a long thread reports that it was cut.
- [ ] Live: run each of the 5 features against a local model.
- [ ] Perf: tokens per second is the model's, so record only the added latency. Baseline first.

### P19 — Backup, restore, data migration

- [ ] Depends on: P02.
- [ ] Files: `internal/backup/`, `cmd/plmail-migrate/main.go`.
- [ ] Change: config backup and restore, data migration from a running plMail database, secrets file
  handling `var/secrets/generated.env`. Reference: `src/Service/Backup`,
  `src/Service/Backup/ConfigBackupUserRestorer.php` (1.6k lines).
- [ ] Result you see: migrate a real plMail dump, start the Go server on it, open the inbox with all
  mail, labels and settings intact.
- [ ] Unit: migration on a fixture dump with an expected row count per table.
- [ ] Live: migrate a real dump and compare counts per table against the reference server.
- [ ] Perf: migration wall time for a 1GB dump. Baseline is the import, not a target.

### P20 — Parity harness and release gate

- [ ] Depends on: all.
- [ ] Files: `test/parity/`, `test/parity/matrix.md`, ported `tests/e2e`.
- [ ] Change: a parity matrix with one row per reference feature and evidence per row, plus the
  reference Playwright suite pointed at the Go server. Reference: 193 Playwright spec files in
  `tests/e2e`, and 1001 PHPUnit test classes in `tests/`.
- [ ] Result you see: a matrix where every row has a checked box and a link to its evidence.
- [ ] Unit: the matrix checker fails when a row has no evidence.
- [ ] Live: the ported e2e suite passes against the Go stack in Docker.
- [ ] Perf: a summary line comparing the 6 recorded baselines side by side.

## Review-gated PRs

P00, P06, P07, P08, P10, P14, P15, P16, P20 change something a person sees or feels. They wait for
the operator's review before merge. The rest merge on green checks.

## What stays unproven

- Every dev-day number. They are `[guess]`, derived from measured line counts. The four worker reports
  are the finer breakdown, and they disagree with the PR table by 40 percent in places.
- Whether `naust-jmap`, `go-jmapserver`, or `jmapcore` actually handles plMail's method set. P00
  settles it.
- Every perf baseline. All of them are measured in the PR that needs them, from the reference server
  on the same host and the same data. None exists yet.
- Whether the Go MIME and sanitizer stack matches the reference on real mail. P02 fixtures decide.
- Whether the 9 file-provider drivers exist in Go with the needed scopes. P13.

## Slice-level sizes, from the worker reports

Four inventory reports are in `docs/`, one per slice. They slice finer than the PR table above and
cost more, so the PR table is the landing order and the reports are the budget.

| Slice | Slices | Dev-days [guess] | Report |
| --- | --- | --- | --- |
| A mail core, sync, search, filters, body | 11 | 71 | `docs/port/inventory-mail-core.md` (249 lines) |
| B calendar, contacts, files, crypto | 36 | 110-150 | `docs/port/inventory-calendar-contacts.md` (159 lines) |
| C UI, auth, admin, build, tests | 9 | 61 | `docs/port/inventory-ui-auth-admin.md` (147 lines) |
| D dependencies and risk register | — | — | `docs/port/inventory-deps-risk.md` (193 lines) |

Sum of A+B+C: 242 to 282 dev-days, before the foundation work (P00), the data migration (P19), the
parity harness (P20), and coordination. The three numbers that moved the plan most:

1. **Calendar and crypto are bigger than the mail core.** Slice B is 110-150 days on its own. plMail
   runs a CalDAV **server** (`src/Controller/CalDav/CalDavController.php:69-353`), builds iTIP replies,
   expands recurrence with sabre's `RRuleIterator` to a `-1y/+2y` horizon, and runs PGP and WKD with the
   `gpg` binary. Slice B risk 1 is that no Go library matches sabre/vobject's quirks.
2. **Browser-side crypto must not change.** Private keys are wrapped in the browser (HKDF + AES-GCM,
   `assets/crypto/aead.js:116`) with OpenPGP 6.3.2. Any change to the wrapped-key format or the sealed
   draft envelope breaks existing keyrings irreversibly. React keeps those JS modules as they are.
3. **The rule AST has two evaluators that must agree** (`MailRuleEngine` in PHP, `EmailFilterCompiler`
   in SQL). The reference already calls this a drift trap, and it drifted once in the editor. The port
   must be one AST with two visitors, not two hand-written paths.

Smaller corrections from the reports: the mail delta is a full UID+FLAGS listing because the reference
uses **no CONDSTORE and no QRESYNC**; Gmail and Outlook converge on one `SyncAccountMessage` handler
with push webhooks, not polling loops; credentials are `enc:v1:` plus `sodium_crypto_secretbox`, which
`golang.org/x/crypto/nacl/secretbox` can read byte for byte.

## Gaps

The 4-worker inventory swarm finished, and all 4 workers wrote a report. 3 of them died at the step
that sends the final answer, so their summaries never arrived as messages and this session first
concluded, wrongly, that they had produced nothing. The report files were on disk all along.

| Slice | Report file | Final message |
| --- | --- | --- |
| A mail core | `docs/port/inventory-mail-core.md` | lost to a provider `400` |
| B calendar, contacts, files, crypto | `docs/port/inventory-calendar-contacts.md` | lost to a provider `400` |
| C UI, auth, admin, build | `docs/port/inventory-ui-auth-admin.md` | delivered |
| D dependencies and risk | `docs/port/inventory-deps-risk.md` | lost to a provider `400`; also redone by hand in this session |

Lesson for the next swarm: a worker's report belongs in a file, and a dropped final message is not a
dropped worker. Check the output paths before writing the aggregate.

## Decisions to record

`docs/adr/0003-plmail-port-to-go-and-react.md` is worth writing: the choice is hard to reverse,
surprising without context, and a real trade-off against staying on Symfony. Not written yet.
