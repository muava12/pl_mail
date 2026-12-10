# Slice D — Dependency inventory and parity risk register

Goal: judge whether a full-parity port of plMail (Symfony/PHP + Twig/Turbo → Go + React) is feasible, and list what the plan must budget for. This slice inventories dependencies only, no features.

Reference: `/tmp/plmail-ref` @ `476bb7f3` (read-only, untouched). Method: `rg`/`find` with bounded output. Every Go/JS equivalent below is **[inferred]** from memory, not checked against docs in this session.

Hard numbers seen (baseline for all rows): `composer.lock` 152 prod packages, 59 direct in `composer.json:11-69`; `importmap.php` 47 non-app JS packages; `src/` 2007 files; `templates/` 411 twig; `assets/controllers/` 167 JS files; `migrations/` 248 files with 1564 `addSql` calls.

---

## 1. PHP dependencies (direct, non-dev → what it is used for → equivalent → risk)

`composer.json:9-69`. Line numbers below are `composer.json` lines.

| pkg | used for (evidence) | Go/JS equivalent [inferred] | risk |
|---|---|---|---|
| `doctrine/orm` (13) | 86 entities in `src/Entity` (19k lines), 21 `OneToMany`, 4 `ManyToMany`, 6 lifecycle listeners (`src/Infrastructure/Event/Listener/`) | Go: `sqlc`/`sqlx`/`bun` + hand-written units of work; JS/React side none | **HIGH** — unit of work + identity map not portable (§3) |
| `doctrine/doctrine-bundle` (11) | wiring, `schema_filter` hiding 5 raw-SQL tables (`config/packages/doctrine.yaml:24`), custom types `encrypted_string`, `tsrange` (`doctrine.yaml:31-40`) | ent/xo/gorm | HIGH — custom DBAL types need reimplementation |
| `doctrine/doctrine-migrations-bundle` (12) | 248 migration classes, 1564 raw SQL statements | `golang-migrate`, `goose`, `atlas` | MED — must replay raw SQL, not generate |
| `dragonmantank/cron-expression` (14) | 24 files (scheduler/cron parse) | `robfig/cron`, `adhocore/gronx` | LOW |
| `endroid/qr-code` (15) | 4 files (2FA/TOTP enrolment QR) | `skip2/go-qrcode`, JS `qrcode` | LOW |
| `giggsey/libphonenumber-for-php-lite` (16) | 2 files (contact phone normalize) | `nyaruka/phonenumbers` | LOW |
| `knplabs/knp-paginator-bundle` (17) | 2 files (mail list paging) | none; hand-build query paging | LOW |
| `league/oauth2-client` (18) | 8 files (OAuth flows) | `golang.org/x/oauth2` | LOW |
| `league/oauth2-google` (19) | Google provider | `x/oauth2/google` | LOW |
| `thenetworg/oauth2-azure` (66) | 2 files (Microsoft provider) | `x/oauth2/microsoft` (still needs Azurite quirks) | LOW |
| `lexik/jwt-authentication-bundle` (20) | 3 files + `config/packages/lexik_jwt_authentication.yaml` (JMAP bearer tokens) | `golang-jwt/jwt` | MED — token shape must stay identical for existing clients |
| `minishlink/web-push` (21) | 4 files + `src/Service/Push` (7 files) | `SherClockHolmes/webpush-go` | MED — VAPID key/endpoint compat |
| `phpdocumentor/reflection-docblock` (22) + `phpstan/phpdoc-parser` (23) | 0 direct `src/` hits; pulled by Symfony Form/property-info to type entity properties | none needed | LOW (drops out) |
| `sabre/vobject` (24) | 12 files — iCalendar/vCard parse+serialize (CalDAV, ICS import/export) | Go: `emersion/go-ical`, `arran4/golang-ical`; JS `ical.js` | **HIGH** — Sabre is RFC-strict (VTIMEZONE, RRULE edge cases); replays of reminders/exports will drift |
| `scheb/2fa-bundle` (26) + `-totp` (27) + `-backup-code` (25) + `-trusted-device` (28) | 28 files; TOTP, backup codes, trusted-device cookies | Go: `pquerna/otp`; trusted-device cookie scheme hand-built | MED |
| `symfony/asset` (29) + `symfony/asset-mapper` (30) | importmap frontend, Tailwind bundle | Vite (React) — asset pipeline replaced wholesale | MED — with React the whole pipeline changes |
| `symfony/console` (31) | 118 command files, 18.3k lines in `src/Command` | `spf13/cobra`, `urfave/cli` | MED — 118 commands must be re-expressed |
| `symfony/doctrine-messenger` (32) | DB-backed queue transport (pulls `symfony/messenger`) | Redis/NATS/pgmq + own worker | **HIGH** (§3) |
| `symfony/dotenv` (33) | `.env` loading | `godotenv` | LOW |
| `symfony/expression-language` (34) | 0 `src/` hits; `allow_if` in `config/packages/security.yaml` | none; rules become code | LOW |
| `symfony/flex` (35) | recipe installer, build-time only | n/a | none |
| `symfony/form` (36) | 35 files, `src/Form` 28 files/4046 lines, 120 `form_*` twig calls | React Hook Form + Zod / Go `go-playground/validator` | **HIGH** (§3) |
| `symfony/framework-bundle` (37) | kernel, DI, HTTP kernel, event dispatcher | `chi`/`gin`/`echo` + `wire`/`fx` | MED — container semantics differ |
| `symfony/html-sanitizer` (38) | 3 files (sanitize incoming HTML mail) | Go: `microcosm-cc/bluemonday` | MED — allow-list must match, else XSS or lost markup |
| `symfony/http-client` (39) | 45 files (provider APIs, WebFinger, AI) | `net/http` + `resty` | LOW |
| `symfony/intl` (40) | 2 files (locale/region names) | `x/text/language` | LOW |
| `symfony/mailer` (41) | 3 files + `config/packages/mailer.yaml` (notify/feedback mail out) | `wneessen/go-mail` | LOW |
| `symfony/mercure-bundle` (42) | 52 files reference Mercure; hub is a separate Go binary (`Dockerfile:22`, `compose.yaml:88-91`) | hub unchanged; Go publisher is trivial HTTP | LOW (hub stays) |
| `symfony/mime` (43) | MIME encode for outbound | `go-message`, `enmime` | MED |
| `symfony/monolog-bundle` (44) | logging + `src/Infrastructure/Doctrine/Logging` | `log/slog` | LOW |
| `symfony/notifier` (45) | ntfy/web-push channels (`compose.yaml:131` ntfy) | `net/http` calls | LOW |
| `symfony/process` (46) | child processes (imap/jmap listeners, mercure, consumers) | `os/exec` | LOW — Go supersedes |
| `symfony/property-access` (47) + `property-info` (48) | form/property mapping, serializer metadata | reflection/struct tags | MED (part of §3 form loss) |
| `symfony/rate-limiter` (49) | 12 files (`config/packages/rate_limiter.yaml`) | `golang.org/x/time/rate` + store | MED — must share state across instances |
| `symfony/runtime` (50) | FrankenPHP worker bootstrap (`config/preload.php`) | n/a | none |
| `symfony/scheduler` (51) | 1 provider, child process `scheduler_default` (`src/Service/System/Work/BackgroundProcesses.php:165`) | `robfig/cron` inside the same binary | LOW |
| `symfony/security-bundle` (52) | `config/packages/security.yaml`, 2 voters, 115 `#[IsGranted]` | hand-built middleware | MED |
| `symfony/serializer` (53) | 5 files (messenger envelope (de)serialization) | `encoding/json` | LOW |
| `symfony/stimulus-bundle` (54) + `ux-autocomplete` (59) + `ux-turbo` (60) | 167 Stimulus controllers, TomSelect autocomplete, Turbo Streams | React components (replaced, not mapped) | **HIGH** (§3) |
| `symfony/string` (55) | slug/unicode helpers | `x/text` | LOW |
| `symfony/translation` (56) | 70 files, `translations/` 18 files, 6 locales | `nicksnyder/go-i18n` (Go) or `i18next` (JS) | MED — locale set must stay |
| `symfony/twig-bundle` (57) + `twig/twig` (68) + `twig/extra-bundle` (67) | 411 twig, 234 macros in 55 files, 362 blocks | React JSX (replaced) | **HIGH** (§3) |
| `symfony/uid` (58) | 4 files (`Uuid`/`Ulid` types on entities) | `google/uuid`, `oklog/ulid` | LOW — column types must match |
| `symfony/validator` (61) | 18 files of constraint annotations | `go-playground/validator` / Zod | MED — messages/user-facing text differ |
| `symfony/web-link` (62) | preload/HTTP hints | manual headers | LOW |
| `symfony/yaml` (63) | 40+ config yaml, mail presets (`config/mail_presets.yaml`) | config files in Go (YAML/TOML) | LOW |
| `symfonycasts/tailwind-bundle` (64) | Tailwind compile at request time | Vite plugin | LOW |
| `tijsverkoyen/css-to-inline-styles` (65) | 2 files — inlining CSS into outbound HTML mail | Go: `vanng822/go-premailer` | MED — output CSS must match, clients are unforgiving |
| `zbateson/mail-mime-parser` (4.0, 69) | 1 file (already replaced by `postal-mime` client-side for display) | Go: `enmime`; JS `postal-mime` | MED |

Platform extensions required (`composer.json:10`, plus `10-app.ini`): `ctype`, `iconv`, `pcntl` (declared). Image also carries `pdo_pgsql`, `intl`, `apcu`, `sodium` (`Dockerfile:111` `frankenphp/conf.d/10-app.ini`). No `ext-imap` — IMAP is a hand-written socket client (`src/Infrastructure/ImapClient`, 25 files/2995 lines), so the Go port must port that client, not a library.

## 2. JavaScript dependencies

Two surfaces, no `assets/package.json` — the frontend is AssetMapper/importmap only. Root `package.json` is **e2e-only** (`package.json:2,24-30`: `@playwright/test`, `@types/node`, `typescript 7`), nothing the app ships.

| pkg (importmap.php line) | used for (evidence) | equivalent [inferred] | risk |
|---|---|---|---|
| `@hotwired/turbo` 8.0.23 (24) | 161 templates with turbo markup, 60 `*stream*` templates, 322 `data-turbo` hits | React router + own streaming layer; no equivalent | **HIGH** |
| `@hotwired/stimulus` 3.2.2 (21), `@symfony/stimulus-bundle` (22) | 167 controllers in `assets/controllers/` | React hooks/components | **HIGH** |
| `idiomorph` 0.7.4 (28) | morph DOM on turbo stream updates | React reconciliation is a different contract | MED |
| `openpgp` 6.3.2 (33) | E2E mail crypto: `assets/crypto/compose.js:84-86`, `keyring.js`, `message.js` | `openpgpjs` stays; Go cannot do this client-side work | **KEEP AS-IS** |
| `pkijs` (43) + `asn1js` (44) + `pvtsutils`/`pvutils`/`bytestreamjs` (45-47) | S/MIME: `assets/crypto/smime.js` | same lib in React bundle | KEEP |
| `postal-mime` 2.7.6 (40) | client-side MIME parse: `assets/crypto/message.js:55,130` | same | KEEP |
| `@scure/bip39` (34,35), `@noble/hashes/*`, `@noble/ciphers/aes` (30-32,36-39,48) | recovery phrase + PBKDF2/HKDF key derivation | same (audited) | KEEP — never reimplement |
| `dompurify` 3.4.16 (41) | sanitize rendered HTML mail in browser | same | KEEP |
| `@cantoo/pdf-lib` + `standard-fonts` + `upng` + `pako` (17-21) | `assets/pdf_geometry.js`, `pdf_viewer_controller.js`, `pdf_sign_controller.js` | same + `pdfjs-dist` | MED |
| `tom-select` + `@orchidjs/sifter` + `unicode-variants` (6-12) | `address_chips_controller.js`, `select_controller.js`, `compose_controller.js` | `react-select`/`downshift` | MED |
| `sortablejs` 1.15.6 (13) | drag ordering (folders/labels) | `dnd-kit` | LOW |
| `emoji-picker-element` (14) | `emoji_picker_controller.js` | `emoji-mart` | LOW |
| `html-to-image` (16) | feedback screenshot | same | LOW |
| `uqr` 0.1.2 (42) | 2FA QR render | `qrcode.react` | LOW |
| `color` + `color-string`/`convert`/`name` + `simple-swizzle`/`is-arrayish` (22-29) | transitive of pdf-lib | drop | none |
| `@fortawesome/fontawesome-free` 7.3.0 (23) | icons | `lucide-react` or keep | LOW |
| `tslib` (20) | transitive | n/a | none |

Net: the React port inherits **no** Turbo/Stimulus machinery but must keep **10 crypto/PDF/HTML libs untouched** — those are the parity-critical JS surface, and they must run outside the app's markup assumptions.

## 3. Framework features with no direct Go/React equivalent

| Feature | Where used (evidence) | Usage count | What the port must hand-build |
|---|---|---|---|
| Doctrine ORM unit of work / identity map / lazy proxies | 86 entity files; 361 files inject `EntityManagerInterface`; 772 `->flush(`; 6 lifecycle listener classes (`src/Infrastructure/Event/Listener/*ChangeLog*`, `ArrivalStamper`, `TaskChangeLogAppendRepository`) | 772 flush sites, 448 query-builder callsites, 48 files with native SQL | Explicit transaction boundaries, change-log hooks, and a hand-written equivalent of `postFlush` side effects (binned counters, arrival stamps). No Go ORM replicates UoW semantics; expect semantic drift, not a port. |
| Symfony Messenger | `config/packages/messenger.yaml:27-257` — 10 transports (`export`, `ingest`, `ingest_backlog`, `enrich_live`, `release`, `enrich`, `enrich_backlog`, `bulk`, `maintenance`, `failed`); 60 message classes `src/Infrastructure/Messaging/Message`; 60 handlers; 4 middleware, 2 stamps; consumers spawned by `src/Command/System/WorkCommand.php:32` (`app:work` supervisor, 25s grace) | 138 dispatch sites in 92 files | A queue with per-queue retry backoff (`delay 5000 × 3, max_retries 5, max_delay 300000`, `messenger.yaml:54-63`), a failure transport with replay, per-queue worker isolation, and the `ConsumeIsolatedCommand`/`HandleOneMessageCommand` operator tooling (`src/Command/Messenger`). Choose `pgmq`/Redis Streams/NATS plus own worker pool. |
| Symfony Forms | 35 files `AbstractType`/`FormType`; `src/Form` 28 files 4046 lines; 80 `Fields::` mapping calls; 120 `form_*` twig helpers; custom theme `templates/_layout/form/modal_form_theme.html.twig`; 71 `createForm`/`handleRequest` | 35 form types | Field-by-field validation, error placement, CSRF, and the turbo-modal submit contract. In React this becomes forms + Zod; in Go, request structs + validator. Two independent layers to keep in sync. |
| Twig macros / inheritance | 234 macros across 55 files; 362 `{% block %}`, 71 `{% extends %}`, 354 `{% include %}`, 88 `{% embed %}`; 61 files `src/Twig` (5304 lines: extensions + functions) | 234 macros, 411 templates | Every Twig function/filter implemented in `src/Twig` becomes a JS helper or Go template func. `{% embed %}` sites encode layout variants that do not translate mechanically. |
| Turbo Streams | 60 `*stream*` twig templates; 161 templates with turbo markup; `src/Controller/RendersTurboStreams.php`; `symfony/ux-turbo` | 60 stream templates | A streaming transport (SSE/WebSocket) plus a client-side patch protocol. React re-render is not equivalent to out-of-band DOM replacement; the plan must pick one explicitly. |
| FrankenPHP worker mode | `Dockerfile:4` `dunglas/frankenphp:1-php8.4`; `frankenphp/worker.Caddyfile` (`worker { file ./public/index.php }`); `config/preload.php`; `ext-pcntl`; `symfony/runtime` | whole request path | Go is natively a long-lived worker — this feature is **deleted, not ported**. But its observable behaviours must be preserved: preloaded opcache warmth, graceful drain (`WorkCommand` GRACE_SECONDS 25), and the assumption that no request-scoped state leaks between requests. PHP code was written against that; Go must enforce it. |
| Mercure hub + cookie auth | hub binary `Dockerfile:22-23` (v1, RFC 9068), `src/Infrastructure/Mercure`, `MercureCookieSubscriber`, 52 files | 52 files | Nothing to build (hub is Go), but the Go backend must mint the same JWT `mercure` cookie format. |
| Service container / autowiring | `config/services.yaml` (parameters + env `default:` processors), `#[Autowire]` in `BackgroundProcesses.php:100-104` | — | `wire`/`fx` explicit wiring; env defaults (`app.e2e_server_plaintext`, `app.demo_mode`) must keep the same fallbacks (`services.yaml:14-40`). |

## 4. Postgres coupling

| Item | Evidence | Count |
|---|---|---|
| `vector` extension (pgvector) | `migrations/Version20260826210000.php:117`, `migrations/Version20260901120000.php:146`; optional image `compose.pgvector.yaml:5-11`, `docker/postgres/Dockerfile` | 2 migrations create it; embeddings stored in raw-SQL table `message_embedding` (`doctrine.yaml:24` schema_filter) |
| `pg_trgm` | `migrations/Version20260811161000.php:53` | 1; backs 4–5 trigram indexes |
| `btree_gist` | `migrations/Version20260731222453.php:72` | 1; backs `CREATE INDEX idx_ceo_span ON calendar_event_occurrence USING gist (calendar_id, span)` (`:73`) |
| unaccent | **not** a Postgres extension here — only PHP-side (`src/Service/Calendar/Proposal/DeterministicDateDetector.php`) | 0 |
| Generated `tsvector` column | `migrations/Version20260716100955.php:23-27` (generated), later replaced by trigger-maintained `search_vector` (`Version20261105120000.php:62,92`) | 1 column, 1 trigger function `plmail_message_search_vector()` |
| GIN indexes | `Version20260720080158.php:43`, `Version20260805100000.php:67` (jsonb `remote_instances`), `Version20260811161000.php:55-57+`, `Version20261105120000.php:98-99,127`, `Version20261016130000.php:54` | 13 `USING gin` DDL statements, distinct names: `idx_message_search_vector`, `idx_message_subject_trgm`, `idx_message_body_text_trgm`, `idx_message_body_html_text_trgm`, `idx_message_from_name_trgm`, `idx_message_from_address_trgm`, `idx_calendar_event_remote_instances`, `idx_message_referenced_ids` |
| GiST index | `Version20260731222453.php:73` | 1 (`idx_ceo_span`, calendar occurrence span) |
| PL/pgSQL functions | `plmail_refresh_thread_binned()`, `plmail_message_label_binned()`, `plmail_thread_label_binned()`, `plmail_message_binned()`, `plmail_message_binned_deleted()`, `plmail_embed_distance()`, `plmail_message_search_vector()` | 12 `CREATE [OR REPLACE] FUNCTION` statements |
| Triggers | `message_label_binned_insert/delete`, `thread_label_binned_insert/delete`, `message_binned_insert/move/delete` (twice: `Version20261119150000.php:59,71`), `trg_message_search_vector` | 11 `CREATE TRIGGER` |
| Raw SQL bulk | 248 migration files, 1564 `addSql` statements, 48 `src/` files using native SQL/DBAL | — |
| Connection preload | `compose.yaml:126` `shared_preload_libraries=pg_stat_statements` | 1 |
| DBAL custom types | `encrypted_string` (`src/Infrastructure/Doctrine/Type/EncryptedStringType`), `tsrange` mapping (`doctrine.yaml:36-40`) | 2 |

Consequence: the database is **not** portable to a neutral schema. Counters (`binned`), search, trigram fuzzy match, and vector distance live in MySQL/Postgres-side code that any Go port must keep running as SQL. Reimplementing them in Go is both slower and a parity hazard.

## 5. HTTP surface, routes per area

`631` `#[Route]` attributes under `src/`, imported by `config/routes.yaml:9-21` (`routing.controllers` + `src/Jmap/Controller`). Counts are attributes per directory (`rg -c '#\[Route'`).

| Area | Dir | Routes | Note |
|---|---|---|---|
| Settings | `src/Controller/Settings` (52 files) | 209 | Largest; per-toggle endpoints (compose action order, categories, clock, aliases, api tokens, appearance) |
| Mail | `src/Controller/Mail` (28 files) | 124 | Compose, list, search, attachments, labels, remote images, translation |
| Admin | `src/Controller/Admin` | 78 | users, OIDC, integrations, AI, queue monitor |
| Crypto (E2E/S-MIME keys) | `src/Controller/Crypto` | 44 | key management, encrypted send/receive |
| Contacts | `src/Controller/Contacts` | 27 | incl. CardDAV forms |
| Task | `src/Controller/Task` | 25 | |
| Calendar | `src/Controller/Calendar` | 24 | |
| CalDAV | `src/Controller/CalDav` | 11 | |
| Integration | `src/Controller/Integration` | 10 | |
| Auth | `src/Controller/Auth` | 10 | OAuth, 2FA |
| Insight | `src/Controller/Insight` | 9 | |
| Sharing | `src/Controller/Sharing` | 7 | |
| Layout | `src/Controller/Layout` | 7 | |
| Webhook | `src/Controller/Webhook` | 6 | JMAP push, provider callbacks |
| Onboarding | `src/Controller/Onboarding` | 5 | |
| Demo / Setup / Monitoring | 3 dirs | 4 / 3 / 2 | |
| Root controllers | `src/Controller/*.php` (6 files) | 17 | branding 9, health, libravatar, mercure auth, what's new |
| **JMAP API** | `src/Jmap/Controller` | 9 | gateway to 84 method classes in `src/Jmap/Method`; firewall `^/(jmap\|\.well-known/jmap)` (`config/packages/security.yaml:17-18`) |
| **Total** | | **631** | + 118 console commands (`src/Command`) |

HTML/UI routes ≈ 622; JMAP is 9 routes but the heavier contract (session, upload/download, event source, per-method semantics).

Sizing read: the JSON UI surface (622) is larger than the API surface by route count but far cheaper per route; JMAP's 9 routes carry protocol conformance risk comparable to a whole area.

## 6. Top 10 parity risks (1 = would sink the port)

| # | Risk | Evidence |
|---|---|---|
| 1 | **Business logic volume, not framework**: `src/Service` alone is 638 files / 147k lines; no mechanical mapping to Go. This, not Symfony, sets the timeline. | `src/Service` (638 files/147 094 lines), `src/Domain` (406/30 085), `src/Controller` (145/34 712) |
| 2 | **Doctrine unit of work**: 772 `->flush(` sites, 361 files injecting `EntityManagerInterface`, 6 lifecycle listeners writing side-effect rows. Go has no identity map; re-deriving transaction boundaries changes counter and change-log behaviour. | `rg -c -- '->flush(' src` = 772; `src/Infrastructure/Event/Listener/*`; `src/Domain/Trait/TimestampableTrait.php` |
| 3 | **Messenger topology** (10 queues, per-queue retry curves, DB failure transport, 60 handlers, 138 dispatch sites, isolated-consume tooling). Rebuilding it wrong makes sends queue behind syncs again — the exact bug the 3-queue split fixed. | `config/packages/messenger.yaml:12-257`; `src/Infrastructure/Messaging` (129 files); `src/Command/System/WorkCommand.php:32` |
| 4 | **Postgres-side logic**: 12 functions, 11 triggers, 13 GIN indexes, generated tsvector, pgvector distance, exclusion/gist span index. Ports that move this into app code lose parity on search ranking, binned counts and calendar occurrence overlap. | `migrations/Version20261022160000.php:58-173`, `Version20261105120000.php:62-127`, `Version20260731222453.php:73` |
| 5 | **Twig + Turbo + Stimulus as one system**: 411 twig, 234 macros, 60 turbo-stream templates, 167 Stimulus controllers, `idiomorph` morphing. React replaces all of it, so any parity claim needs a visual/behavioural harness, not a diff. | `templates/` 411 twig; `assets/controllers` 167 JS; `importmap.php:24,28` |
| 6 | **Client-side E2E crypto must be preserved byte-for-byte**: `openpgp`, `pkijs` S/MIME, `postal-mime`, `@scure/bip39`, `@noble/*` KDF. Backend cannot absorb it; React bundle must keep these libs and their key storage (`assets/crypto/`). | `assets/crypto/compose.js:84`, `assets/crypto/smime.js`, `assets/crypto/message.js:55`, `importmap.php:30-49` |
| 7 | **JMAP protocol conformance**: 84 method classes, RFC 8620/8621 semantics, push via `JmapPushController`, JWT bearer via `lexik/jwt`. A partial JMAP breaks every mobile client; there is no graceful degradation. | `src/Jmap/Method` 84 files; `src/Jmap/Controller` 9 routes; `config/packages/security.yaml:17-18` |
| 8 | **Symfony Forms semantics** (35 types, 120 twig form calls, custom modal theme, CSRF) — two hand-built layers (React + Go) must agree on validation text and error placement. | `src/Form` 28 files/4046 lines; `templates/_layout/form/modal_form_theme.html.twig` |
| 9 | **Mail protocol clients are hand-written**: IMAP socket client (25 files) plus `src/Service/Imap` (33 files/9584) and provider APIs (Gmail/Graph) via 45 `http-client` files. Provider quirks are encoded in PHP, not a library; Go pieces exist (`emersion/go-imap`) but the patch history does not transfer. | `composer.json:10` (no `ext-imap`); `src/Infrastructure/ImapClient`; `src/Service/Imap` |
| 10 | **Test suite is the only parity oracle, and it does not port**: 1049 test files/261k lines are PHPUnit+kernel-bound. The plan needs a black-box conformance suite (HTTP + JMAP + DB state) before any slice claims parity. | `tests/` 1049 files; `phpunit.dist.xml`; `playwright.config.ts` (e2e stays viable, it is protocol-level) |

Deletable, not ported (net savings): `frankenphp/*`, `src/Command/System/WorkCommand.php` + `ProcessSupervisor`, `src/Infrastructure/Messaging/{Middleware,Stamp}`, `src/Twig` (61 files) once JSX takes over, `src/Form` (28 files) once forms are React.

## 7. Suggested slice split for this area (dependencies/risk)

Decision docs and spikes, so slices are small and front-loaded; none of them produce product features.

| # | Slice | Days [guess] |
|---|---|---|
| D1 | Stack ADR + dependency map: pin Go HTTP/router, DB layer (sqlc vs ent vs bun), queue, auth, i18n; record every "no equivalent" from §1/§3 | 3 |
| D2 | Postgres ownership spike: prove the 12 functions / 11 triggers / 13 GIN indexes can be replayed by `goose`, and that a Go service reading `message_embedding` matches PHP output | 4 |
| D3 | Queue design spike: prototype the 10-queue topology with per-queue retry curves and a failure transport; replay `export` vs `ingest` isolation | 5 |
| D4 | Frontend strategy spike: React + Turbo-free streaming prototype covering one streaming screen + one form + one crypto path (openpgp) | 5 |
| D5 | Parity oracle: black-box conformance harness (HTTP + JMAP + DB) that fails when behaviour drifts | 4 |

Total ≈ 21 dev-days for the risk groundwork, before any feature port. 5 PR slices.

## Limits of this report

- Go/JS equivalents and all day estimates are **inferred/guess**, not verified against docs this session.
- Route counts come from `#[Route]` attributes; routes defined only in YAML or generated (e.g. `HealthController`) may add a few.
- Not read: full `composer.lock` transitive graph beyond naming, `tests/` internals, `docs/`, `CODE-REVIEW.md`.
- Nothing in `/tmp/plmail-ref` was modified; no writes, no test runs inside the clone.
