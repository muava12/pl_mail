# lilmail review — Go craft in the reference, against our `server/`

Read from source, not from write-ups. Every claim below names a file and a line in one of two trees.

- Reference: `https://github.com/vul-os/lilmail`, cloned `--depth 1` to `/tmp/lilmail`, commit `b26b2ae6f5f7` (2026-08-10), `VERSION` 1.14.0. 146 `.go` files, 20,825 lines not in tests, 15,488 in tests.
- Ours: `muava12/pl_mail`, `server/` at `origin/main`, commit `07defbfa2a2839` (2026-12-14). 212 `.go` files, 30,089 lines not in tests, 22,751 in tests.

These are different products and the comparison is not a scoreboard. lilmail is a single-binary mail client over IMAP, with a Fiber web UI, a `/v1` JSON API and a bbolt or Postgres key-value store. Ours is a JMAP server over Postgres behind the frozen PHP schema. lilmail is the reference the owner picked for Go craft, so the question is only this: which of their habits should we take, and which of ours should we keep.

Verdicts: **keep** (ours is at least as good, no change), **adopt** (their habit is better, a ticket follows), **ignore** (difference is real, the change does not earn its place). Every **adopt** row points at one section below and one issue.

## Findings

| # | Dimension | lilmail | ours | Verdict | Why |
|---|---|---|---|---|---|
| 1 | Dependency direction: the driver stops at the store | Every persistence call goes through one seam, `storage/kv.go:30` (`KV` interface), opened by `storage/kv.go:47`; no handler file contains SQL (`grep -rn "SELECT \|INSERT INTO" handlers/` finds comments only, `handlers/api/draft.go:13`, `handlers/api/searchquery.go:352`) | 65 SQL statements live outside `internal/store` in 16 files (`internal/auth/service.go` 11, `internal/contacts/store.go` 10, `internal/auth/account_settings.go` 9, `internal/calendar/reader.go` 6, `internal/ai/store.go` 6, …); 14 non-store files (9 packages) import `github.com/jackc/pgx/v5` | adopt | One seam means a schema change has one place to land. A driver import inside a handler package is a leak that grows. Sections 4 and 5. |
| 2 | Import graph shape | Acyclic, one direction: `config` (leaf) → `storage` → `handlers/api` → `handlers/web` → `handlers/jsonapi` (`grep -rh '"lilmail/' handlers/jsonapi/*.go` gives exactly those five) | Acyclic, `internal/{blob,enc,mailparse,sanitize,calendar,compose,contacts,jmap/query}` are leaves and `cmd/plmail` wires everything (`go list` edge list) | keep | Both trees hold the rule. Nothing to buy. |
| 3 | Error taxonomy: typed vs sentinel | Thin: 14 `errors.New` values in shipped code (`storage/kv.go:25`, `handlers/jsonapi/accounts.go:37-38`, `handlers/jsonapi/schedule_store.go:113`), 7 `errors.Is`/`errors.As` calls in total | Rich: 91 sentinel values, 111 `Is`/`As` calls, 5 named error structs (`internal/jmap/mail/handler.go:59`, `internal/jmap/query/args.go:34`, `internal/store/message_query.go:42`, `internal/ai/client.go:173`, `internal/jmap/calendar/handler.go:50`) | keep | A JMAP server has to answer per-method refusals by type (`handler.go:40-52` codes). lilmail has no such contract to meet, so its thinness is fit for its job, not a target for ours. |
| 4 | Boundary rule: the cause never rides the wire | Enforced in one helper: `handlers/jsonapi/jsonapi.go:497` maps a known `*fiber.Error` to its status and answers `"internal error"` for everything else; the cause was logged where it happened | Broken in `internal/jmap/mail`: `internal/jmap/mail/handler.go:846` sends `err.Error()` as a `serverFail` description for any error that is not a `MethodError`, and `handler.go:172` builds a `MethodError` whose description is the store's error text. The file's own comment (`handler.go:60-67`) forbids exactly this | adopt | The rule is already written down and already broken in the same file. `serverFail` descriptions reach a mail client; a failed pool dial puts a host and port there. Section 1. |
| 5 | Middleware: panic recovery | `app.Use(recover.New())` with a JSON error handler, `main.go:267` and `main.go:241-262` | No `recover()` in the tree (`grep -rn "recover()" server/ --include=*.go` is empty). A panic reaches the stdlib's own recover at `/usr/local/go/src/net/http/server.go:1944`, which logs and closes the connection | adopt | A client sees a dropped socket and no JSON. A 500 with the same body shape as every other refusal is one function. Section 2. |
| 6 | Middleware: request log | `app.Use(logger.New())`, `main.go:268`: one line per request with status and latency, path only | No access log. Log lines come from inside handlers (`grep -rn "log.Printf" internal/` 42 sites) and from the admin ring (`cmd/plmail/main.go:259-260`) | adopt | After an incident nobody can say which request was slow. Path only is the point: a query string can carry a credential. Section 2. |
| 7 | Middleware: security headers | One map applied to every response, `config/config.go:545` built at startup, mounted `main.go:271-276`: `X-Content-Type-Options`, `X-XSS-Protection`, `Referrer-Policy`, `X-Frame-Options`, `Content-Security-Policy` | One header, on one route: `internal/attach/attach.go:224` sets `X-Content-Type-Options`. No CSP, no frame policy, no referrer policy | adopt | Cheap and additive. The CSP value has to match the React build, so this section asks for the four headers that need no build input. Section 2. |
| 8 | Auth scoping across a request | Session cookie read per request (`handlers/jsonapi/jsonapi.go:195`), or brokered headers checked in `brokerMiddleware` (`handlers/jsonapi/broker.go:164`) before it | The JMAP surface proves the credential and reads the accounts it owns on every request, no cached account list (`cmd/plmail/main.go:207-212`, `internal/jmap/mail/handler.go` `Handle` resolving `accountID`) | keep | Ours is the stronger rule: an account created after boot answers on the next call instead of 401 forever. |
| 9 | Response encoding: typed structs vs maps | Typed wire structs, `models/email.go:7` (`Email`, 40 fields with `json` tags), handlers return them | `153` uses of `map[string]any` under `internal/jmap/` (68 of them in `internal/jmap/mail/handler.go`) | ignore | The JMAP object shapes are fixed by RFC 8621 and already carried by conformance tests. Replacing 153 map literals with structs is a large diff with a small, indirect gain. Revisit if a field-name typo ever reaches a client. |
| 10 | Store: schema and migrations | Schema created on open: `CREATE TABLE IF NOT EXISTS lilmail_kv` at `storage/postgres.go:28`. The store is a blob table, there is nothing else | Frozen `server/db/schema.sql` dumped with `pg_dump`, generated by `server/scripts/make-schema.sh`, verified by the `dbping` subcommand (`cmd/plmail/main.go:51-55`) | keep | Ours carries a real relational schema ported from PHP. Theirs has nothing to migrate, so there is no lesson to take. |
| 11 | Store: transactions and scanning | No transactions, no scanning helpers: `storage/postgres.go:44-90` scans inline in five short methods | Transactions written by hand per operation, `internal/store/counters.go:160-212` (`Begin`, `defer Rollback`, `Commit`) and a per-row `Scan` everywhere | keep | A `withTx` helper would be a small win, but lilmail offers no pattern to cite for it, and the eight hand-written transactions read plainly. No taste argument. |
| 12 | Config: one validated load, fail fast | One `Config` struct, defaults applied before `toml.DecodeFile` (`config/config.go:360-430`), then validation that refuses to start: an unusable `[encryption] key` returns an error at `config/config.go:492` | Env read in five packages (`cmd/plmail/main.go:989`, `internal/enc/secretbox.go:42`, `internal/auth/session.go:183`, `internal/store/store.go:45`, `internal/auth/session.go:75`). `APP_ENCRYPTION_KEY` is validated lazily on first use (`internal/enc/secretbox.go:38-60`), and an unusable key makes the server start anyway (`internal/auth/session.go:75-82`) | adopt | A server that starts and then fails every credential decrypt costs an operator a debugging session. Refuse to start when the key is set and unusable. Section 6. |
| 13 | Secrets sealing | One AES-256-GCM key for every secret, `handlers/api/auth.go:70` (`encryptBytes`), `handlers/api/auth.go:119-140` (`EncryptJSON`/`DecryptJSON`) | Keyring with per-key rows, per-recipient policy and a send-time seal (`internal/mailcrypto/seal.go`, `internal/store/keyring.go` 933 lines, `internal/enc/secretbox.go:35-60`) | keep | Ours is a superset: sealing decisions per recipient, not one key for everything. |
| 14 | Concurrency: worker lifetime | A ticker, a `stop` channel, a `done` channel and a `Stop()` that waits: `handlers/jsonapi/schedule.go:90-124` | `for { RunOnce(context.Background()); time.Sleep(30s) }` (`cmd/plmail/main.go:244-250`). No stop, no way to cancel, and the loop survives until the process dies | adopt | The same file already does it the right way for the CLI (`cmd/plmail/main.go:722-735`: ticker plus `stop` channel). Use that pattern, with a context. Section 3. |
| 15 | Concurrency: claims and locks | None needed: state is a key-value store, and the drain is a single goroutine | Two-int advisory locks with a documented class (`internal/store/store.go:24-31`), claim and release in `internal/store/store.go:202-231`, one-move-at-a-time in `internal/store/counters.go:168` | keep | Ours solves a problem they do not have, and solves it in the database where it belongs. |
| 16 | Testing: style and fakes vs real Postgres | 3 table tests and 22 `t.Run` subtests in 15,488 test lines. Fakes by package variable, `handlers/jsonapi/schedule.go:61` (`scheduleSMTPFactory`) | 13 table tests, 33 `t.Run` subtests in 22,751 test lines. 39 files behind `//go:build integration` run against a real Postgres with the frozen schema | keep | Ours is the more table-driven tree and the only one that can prove SQL. Their un-tagged fakes exist because there is little SQL to prove. |
| 17 | Testing: an invariant as a test | A source scanner that walks the module to `go.mod` and fails CI on a forbidden call, `storage/repogrep_test.go:50`, used to keep one HMAC signer (`storage/repogrep_test.go`, `TestNoOutboundWebhookSigner`). Also a route-to-document parity test, `handlers/jsonapi/api_docs_test.go:154` | No source-level invariant test. Rules live in comments (`internal/jmap/mail/handler.go:60-67`) and are not checked | adopt | Row 4 is a rule that a comment states and the code breaks. The test is 40 lines and it fails when the rule is broken. Section 1. |
| 18 | Testing: helpers | One documented helper per surface, `handlers/jsonapi/api_docs_test.go:47` (`newFullSurfaceApp`) | The same helper copied per package: 12 `testDSN` definitions and 2 `testPool` (`internal/store/store_integration_test.go:17`, `internal/auth/service_integration_test.go:20`, `internal/webui/integrations_integration_test.go:43`, …), two of them answering `""` differently | adopt | An agent writing a new integration test copies the wrong copy. One helper in a non-test package removes the choice. Section 8. |
| 19 | Logging: levels and structure | `log.Printf` everywhere, 103 sites, no `slog` (`grep -rn "slog\."` is empty) | `log.Printf` with package prefixes, 42 sites, no `slog` | ignore | Neither tree has levels. There is no citation here for a change, only preference. |
| 20 | Dependencies: vCard and iCalendar | `emersion/go-vcard`, `emersion/go-ical`, `emersion/go-webdav` (`go.mod`) | Hand-rolled vCard parse and print, `internal/contacts/vcard.go:95` (`ParseCard`) to `:357` (`Card.String`), with its own tests (`internal/contacts/vcard_test.go`) | ignore | Ours is tested and already maps to the frozen contact tables. Swapping in a library changes the mapping and buys nothing a user sees. |
| 21 | Dependencies: brute-force limits | A limiter on the login route, `main.go:350-366`, and on send and AI, `main.go:484` | Login has no throttle (`internal/auth/handlers.go:242-273`). The encryption screen does, hand-rolled: `internal/webui/encryption.go:64-100` (`unlockThrottle`) | adopt | A password guess loop is unbounded while a keyring passphrase guess loop is not, in the same binary. Section 7. |
| 22 | Naming and file size | Largest file 1,029 lines, `handlers/web/email.go`; then 957 `handlers/api/email.go`, 675 `handlers/ai/ai.go`, 611 `main.go`. Split per feature inside a surface (`folders.go`, `draft.go`, `idle.go`, `mime_builder.go`) | 7 files over 600 lines: `cmd/plmail/main.go` 1255, `internal/jmap/mail/handler.go` 1023, `internal/store/keyring.go` 933, `internal/webui/integrations.go` 824, `internal/auth/handlers.go` 781, `cmd/plmail/list_view.go` 682, `internal/sanitize/allowlist_gen.go` 647 (generated) | adopt | Say it honestly: their worst file is 1,029 lines, so small files are not their habit either. The usable part is the split rule inside a surface, applied to our two worst. Section 8. |

Counts: **keep** 8 (rows 2, 3, 8, 10, 11, 13, 15, 16). **adopt** 11 (rows 1, 4, 5, 6, 7, 12, 14, 17, 18, 21, 22). **ignore** 3 (rows 9, 19, 20).

## 1. Classify a failure by type before it reaches a client (#169)

Rule: a client-facing description is only ever the text of an error this server built for a client. Anything else becomes one fixed sentence and a log line.

Smallest change, three steps.

1. `internal/jmap/mail/handler.go`, add one helper beside `errorObject` (`handler.go:845`):

   ```go
   // serverFail is the one place an unexpected failure becomes a wire refusal.
   // The cause is logged and never described: a description reaches a mail client.
   func serverFail(what string, err error) *MethodError
   ```

   It logs `what` and `err`, and returns `&MethodError{Type: CodeServerFail, Description: "The server could not finish that.", cause: err}`.
2. Replace the 10 `&MethodError{Type: CodeServerFail, Description: err.Error(), …}` sites (`handler.go:172, 206, 481, 537, 570, 622, 862, 928, 948`) and the two substring classifiers (`internal/jmap/mail/draft_http.go:425`, `internal/jmap/mail/folders_http.go:71`) with `errors.As` on `*MethodError` and the helper above. The pattern to copy is already in our own tree: `internal/auth/handlers.go:765-769` logs the cause and answers one sentence.
3. Add the invariant as a test, the way lilmail does (`storage/repogrep_test.go:50`): a small scanner over `internal/jmap` that fails when `Description: err.Error()` appears again, and fails when the scanner finds nothing (a scan that matches nothing passes by doing nothing; their test guards that at `storage/repogrep_test.go`, `TestNoOutboundWebhookSigner`).

Acceptance: `go test ./internal/jmap/...` green; a new unit test feeds a fake store error containing `dial tcp 10.0.0.1:5432` and asserts the wire description does not contain it; the scanner test fails on a deliberately reintroduced `err.Error()`.

## 2. One middleware chain on the mux (#170)

lilmail mounts three middlewares before any route (`main.go:267-276`). We mount none (`cmd/plmail/main.go:262-270` builds the mux and mounts routes directly).

Smallest change, in `cmd/plmail/main.go`: wrap the mux once, in this order.

1. `recoverPanic(next http.Handler) http.Handler` that logs `runtime/debug.Stack()` and writes the same JSON body every other route writes (`{"error": "The server could not finish that."}`), status 500. Our error body shape is `internal/auth/handlers.go:770`.
2. `securityHeaders(next http.Handler) http.Handler` setting `X-Content-Type-Options: nosniff`, `Referrer-Policy: strict-origin-when-cross-origin`, `X-Frame-Options: SAMEORIGIN`. Take the list from `config/config.go:545-560`, but leave `Content-Security-Policy` out of this ticket: its value has to match the Vite bundle's inline scripts, which is a separate decision.
3. `accessLog(next http.Handler) http.Handler` logging method, `r.URL.Path` (never `r.URL.RequestURI()`), status and elapsed milliseconds. Status needs a small `http.ResponseWriter` wrapper that records the code. Read the path-only rule from `main.go:268` in lilmail, where the logger takes the route, not the URL.

Acceptance: `go test ./cmd/plmail/...` green; a new test registers a panicking handler and asserts a 500 with the JSON body; a second test asserts the access line carries the path and not a `?token=` query; a third asserts the three headers on a route.

## 3. Give the send queue a lifetime it can end (#171)

`cmd/plmail/main.go:244-250` runs forever with `context.Background()`. The same file already contains the pattern to copy, for the CLI progress printer: ticker plus `stop` channel (`main.go:722-735`). lilmail's `Stop()` also waits for the goroutine to exit (`handlers/jsonapi/schedule.go:116-124`), which is what makes a graceful shutdown real.

Smallest change.

1. Move the loop into `internal/sendqueue` as `func (w *Worker) Run(ctx context.Context, every time.Duration)`: a `time.NewTicker`, a `select` on `ctx.Done()` and `ticker.C`, one `RunOnce(ctx)` per tick, and a return when the context is done.
2. In `cmd/plmail/main.go:243`, use `ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)`, pass `ctx` to `Run` and to `http.Server`, and call `stop()` on return. Neither tree handles signals today, so this is an addition, not a port.

Acceptance: `go test ./internal/sendqueue/...` green; a unit test cancels the context and asserts `Run` returns within one tick; a manual check that `docker compose stop` lets the in-flight send finish.

## 4. Move `internal/auth`'s SQL into `internal/store` (#172)

`internal/auth` is the largest offender: 27 SQL statements across `service.go` (11), `account_settings.go` (9), `reset.go` (3), `twofactor.go` (2), `password_change.go` (1), `accounts.go` (1). lilmail keeps the driver out of its handlers entirely (`storage/kv.go:30`, `storage/kv.go:47`), and the shape to copy inside our own tree already exists: consumer-defined interfaces at `internal/ai/store.go:18` and `internal/webui/appearance.go:71` both say "Source is the persistence this package needs", and both accept `*pgxpool.Pool` or `pgx.Tx`.

Smallest change: one method per statement, on `*store.Store`. `internal/auth` keeps its `Source`-style interface with only the methods it calls, and loses its `pgx` and `pgxpool` imports. Nothing else changes: no call site moves, no behaviour is rewritten.

Acceptance: `bin/agent-test tests/...` if the PHP side is touched (it is not); for the Go side `go test ./internal/auth/... ./internal/store/...` green, including `internal/auth/service_integration_test.go`; `grep -rn "jackc/pgx" server/internal/auth --include=*.go` returns nothing outside `_test.go`; `scripts/check.sh` unchanged and passing.

## 5. Move `internal/calendar`, `internal/contacts` and `internal/admin` SQL into `internal/store` (#173)

Same rule, three smaller packages: `internal/calendar/reader.go` (6 statements, a `*pgxpool.Pool` field at `reader.go:50`), `internal/contacts/store.go` (10) plus `suggest.go` (1), `internal/admin/admin.go` (3). This is the same change as section 4, one package per commit, so a reviewer can read each in one sitting.

Acceptance per package: `go test ./internal/<pkg>/... ./internal/store/...` green with the integration tag where the tests need Postgres (`internal/contacts/store_integration_test.go`), and no `jackc/pgx` import left outside `_test.go` after the third package.

## 6. Refuse to start on a key that cannot work (#175)

Today `APP_ENCRYPTION_KEY` absent is a documented, supported state (`internal/auth/session.go:75-82`: in-process sessions, a warning). A key that is present and wrong is not: `internal/enc/secretbox.go:38-60` records the error on first use, and the server keeps running and failing every decrypt. lilmail refuses to load (`config/config.go:486-497`).

Smallest change: in `cmd/plmail/buildMux`, call `enc.KeyFromEnv()` once. Absent key: keep today's warning and continue. Key present but not base64 or not 32 bytes: `log.Fatalf` with the offending length, the way `config/config.go:492` words it. Do not print the key or any part of it.

Acceptance: `go test ./cmd/plmail/...` green; a test with `APP_ENCRYPTION_KEY=short` asserts a non-zero exit and a message naming the length; a test with the variable unset asserts the server still builds.

## 7. Throttle failed sign-ins the way the encryption screen already does (#176)

`internal/auth/handlers.go:242-273` answers `Wrong email address or password.` with no counter, while `internal/webui/encryption.go:64-100` throttles keyring unlocks in the same binary. lilmail limits the login route at `main.go:350-366`.

Smallest change: reuse `unlockThrottle`'s shape (`encryption.go:64-100`: a map of attempt timestamps behind a mutex, a window, a cap) for `login`, keyed on the submitted email plus the client address. Answer 429 with a sentence, not 401, so the client can tell a rate limit from a wrong password.

Acceptance: `go test ./internal/auth/...` green; a test drives the handler to the cap and asserts the 429 and that a correct password is still refused inside the window; a test asserts the window expires.

## 8. Split the two files that carry most of the load (#177), and stop copying the test DSN (#178)

**`cmd/plmail/main.go`, 1255 lines.** One file per concern: the subcommand switch (`main.go:52-116`), the mux wiring (`main.go:178-300`), the JMAP surface glue, and the CLI proofs (`imap-import`, `sweep`, `contacts-import`), which are 500 lines of the total on their own. Target: `main.go` under 200 lines, holding only `func main`. For comparison, lilmail's `main.go` is 611 lines and holds wiring only (`main.go:241-611`).

**`internal/jmap/mail/handler.go`, 1023 lines.** Split by method group, the way `handlers/api` is split (`handlers/api/folders.go`, `draft.go`, `idle.go`, `threading.go`): routing stays, `Thread/get` plus changes moves to `thread.go`, `InboxTab/get` to `inbox_tab.go`, `Identity/get` to `identity.go`. The package already splits this way for HTTP (`draft_http.go`, `folders_http.go`, `compose_http.go`), so the naming rule exists.

**Test DSN.** 12 copies of `testDSN` and 2 of `testPool`. Add `internal/pgtest` with `DSN(t)` and `Pool(t)`, which skip when `DATABASE_URL` is empty, and delete the copies.

Acceptance: `go build ./...` and `go test ./...` green; no non-generated file in `server/` over 700 lines except `internal/store/keyring.go` (933, out of scope here); `git diff --stat` on the split commits shows moves, not rewrites; `grep -rn "func testDSN" server/` returns one definition.

## 9. Where a first week would go

If only three changes land, they are sections 1, 2 and 3. Section 1 is the only one where a wrong answer reaches a user today. Section 2 turns a panic into a readable 500 and gives the next incident a trail. Section 3 is the smallest of the three and stops a worker from outliving its context.

## Things that bite

- The reference clone is at `/tmp/lilmail`. It is `--depth 1`, so `git log` there shows one commit and no history. A line number in this page is only valid for `b26b2ae6f5f7`.
- lilmail is not a JMAP server. Anything here about method errors, `serverFail` or RFC 8621 has no counterpart there and is judged against our own written rules, not theirs.
- Their worst file is 1,029 lines (`handlers/web/email.go`). Do not cite this review as "lilmail keeps files small". It does not. It splits per feature inside a surface, and that is all it does.
- `docs/port/` is not listed in `docs/README.md`, and none of its pages carry the `## Things that bite` section the rest of the handbook requires. `bin/agent-test --no-stan tests/Documentation/DocumentationCoverageTest.php` fails 3 of its 8 tests on `origin/main` for 21 pages in `docs/port/` and `docs/adr/`, before this page existed. This page adds the section; it does not index the tree, because that means a German page too (`docs/de/README.md` carries a `translated-from` hash).
- `internal/sanitize/allowlist_gen.go` is 647 lines and generated by `server/scripts/gen-sanitize-allowlist.py`. It is not a size problem and no ticket should touch it.
- The counts in this page come from these commands, run in the clone and in `server/`:

  ```bash
  # in either tree
  find . -name '*.go' -not -name '*_test.go' | xargs wc -l | tail -1
  grep -rn "slog\.\|log.Printf" --include=*.go . | grep -v _test

  # from server/
  grep -rn "SELECT \|INSERT INTO\|UPDATE .* SET" --include=*.go internal/ cmd/ | grep -v _test | grep -v "internal/store/"
  grep -rn "jackc/pgx" --include=*.go . | grep -v _test | grep -v "internal/store/"
  ```
