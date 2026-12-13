# Port progress log

One row per landed unit. Every row names the check that proved it. Times are WITA.

## 2026-12-13

| Unit | What landed | Check that proved it | Commit |
| --- | --- | --- | --- |
| T17b PGP write path (#137) | `mailcrypto` gains the write half: a keypair generated for the account's address (Ed25519 signing key, X25519 encryption subkey), locked and stored sealed under the person's encryption passphrase (`user_key.wrapped`, `address_key.token` sealed under the `KDF` of `user.passphrase_salt`); import of a key the person brings; the recipients' half on the frozen `contact_key` columns (`encrypt`, `sign`, `scheme`); and the seal step of the send queue, which settles the per-recipient policy at the moment of sending and wraps the message PGP/MIME (RFC 3156) or inline, signing inside the encryption when the plan says so. A send that must be encrypted or signed and cannot be is refused with the row's word (`no_key`, `locked`, `scheme`), never sent in the clear | `go test ./internal/mailcrypto/` (round trip: a generated key encrypts and decrypts; the signature checks as the sender's; the import comes back whole; the KDF root opens only its own key) + `go test ./internal/store/ ./internal/sendqueue/ -tags integration` (create/unlock/import against the frozen schema; the always-without-a-usable-key send is refused `no_key` and never reaches the transport; the auto fallback sends as written; the always-with-key send goes out PGP/MIME and opens under the recipient's key) + the Encryption screen's seven cards on the React settings tree | pending |

## 2026-12-10, unattended run

| Unit | What landed | Check that proved it | Commit |
| --- | --- | --- | --- |
| P00 scaffold | Go module `github.com/muava12/pl_mail/server`, `/healthz`, JMAP session discovery, app-password shaped auth | `server/scripts/check.sh` → CHECK PASSED (gofmt, vet, tests, build, 5 live assertions) | `00e0b977`, `0c59c0b8` |
| P00 JMAP bakeoff | `go-jmapserver` v0.1.4 chosen; `naust-jmap` ships zero Go files; `yarilo/v2` needs Go 1.27 + Redis | `server/spike/yno9/check.sh` → BAKEOFF CHECK PASSED; evidence in `docs/port/bakeoff.md` | `636fab7f`, `5e30f374` |
| P00 frozen schema | `server/db/schema.sql` from the 248 migrations: 94 tables, 260 indexes, 3 extensions, 370 functions | `server/scripts/make-schema.sh` regenerates and verifies → SCHEMA OK | `a1eefb50` |
| P00 React shell | Vite + React + TS, Go-rendered shell with `data-theme`/`lang` painted server-side | live Chromium: `/threads` renders, dark theme applies, mobile stacks | `24aaeb3f` |
| P00 UI parity harness | Playwright diff across both origins, `ignoreHTTPSErrors`, screenshots + `pixelmatch` | `web/e2e/parity.mjs` writes `docs/port/shots/report.json` | `388d76a7` |
| P06 first pass | Seeded the reference stack, rebuilt the React inbox chrome against it (top bar, sidebar, list card, calendar pane, mobile chips) | `web/e2e/parity.mjs`: desktop **1.1 %** mismatch, mobile **2.2 %** | `70b2bf93` |
| P01 store | `internal/store`: pgx pool, mailbox ledger over the frozen columns, advisory-lock claim, UIDVALIDITY reset | `server/scripts/db-check.sh` → DB CHECK PASSED (integration tests + `dbping`) | `649dcf66` |
| P01 importer | `internal/sync`: page-at-a-time resumable import, floor only moves after a whole page is stored | `server/scripts/resume-check.sh` → kill -9 at floor 15/20, resume reaches floor 0, last seen 20 | `649dcf66` |
| P02 message store | `internal/mailparse` (headers, text and HTML bodies, attachments flag, broken-MIME fallback) + `store.SaveMessage` upsert on `(mailbox_id, imap_uid)`; `search_vector` left to the reference trigger | integration test: 7 messages imported from `imapmemserver` produce 7 rows and 7 filled `search_vector`s, and `websearch_to_tsquery('english','message 3')` returns exactly 1 | pending |
| P02 parts and locations | `mailparse.Part` (type, filename, content id, disposition, size) and `message_location` rows; parts and location are written in the same transaction as the message | integration test: 8 messages (7 plain + 1 multipart) give 8 message rows, **1 `message_part` row** (`booking.pdf`, disposition attachment), 8 `message_location` rows, and `"booking confirmed"` returns exactly 1 | pending |
| P02 threading | `store.ThreadMessage`: thread by References/In-Reply-To first, then normalised subject; a thread joined by message id is marked `references`; aggregates recomputed, never incremented | integration test: parent + reply give one thread of 2, unread 2, method `references`; an unrelated subject gives its own thread; replaying threading leaves counters unchanged | pending |
| A1 sanitiser | `internal/sanitize`: allowlist generated from Symfony 8.1 `W3CReference.php` (169 safe attributes, verified against the inventory), unknown elements unwrapped, `img`/`a` override lists, forced `target`/`rel`, relative-URL and escaping-style filters; wired into import as `body_html_safe` | `go test ./internal/sanitize/` (16 cases) + integration: the multipart message's HTML loses `<script>`, `class=` and `alert(1)` while keeping its text, and `db-check` passes | pending |
| A2 CSS inliner | `internal/sanitize/inline.go`: comments dropped, `<form>`→`<div>` before matching, `@media(foo)` respelled, rules matched with `cascadia` specificity, `!important` stylesheet beats non-important inline, deterministic output order; import now calls `BodyWithInline` | `go test ./internal/sanitize/` (26 cases) + `db-check` passes | pending |
| P01 IMAP transport | `internal/imap`: real `emersion/go-imap/v2` client behind `sync.Source`, SELECT-then-SEARCH, UIDVALIDITY read and change detection | `go test -tags integration ./internal/imap/`: 7 messages from an in-process `imapmemserver` imported into the frozen schema; second run fetches **0**; a changed UIDVALIDITY refetches the folder | pending |

| A3a cid | `sanitize.ResolveCID`: resolves the message's own `cid:` references to `/mail/attachment/<id>`, leaves unknown ones untouched, byte-identical when the lookup is empty (worker slice, merged) | `go test ./internal/sanitize/` (10 cid cases) + integration: inline image with `Content-ID` becomes the attachment route inside `body_html_safe` | `5d04d455` |
| C1 query envelope | `internal/jmap/query`: `ParseQueryArgs` + `Normalize`, rejecting `anchor` and negative `position`, default sort, limit cap, error precedence in reference order (worker slice, merged) | `go test ./internal/jmap/query/` (5 tables, 39 subtests) | `33e1308` |
| B1b preview cut | previews of HTML-led bodies now use `render.WithoutQuote`, so the list row and the mail agree on where the quote starts; the stored body keeps the quote for the reader to unfold | integration: an HTML-only reply previews "My answer" without "old quoted text", while its `body_html_safe` still contains it | pending |
| B1 quote collapser | `render.Collapse` / `WithoutQuote`: conservative detection after sanitising (attribution + a real blockquote, "Original Message", forwarded dividers, Outlook header blocks), outermost-earliest seam, never collapses without new text above it, idempotent | `go test ./internal/render/` (10 collapse cases) | pending |
| B2 preview | `mailparse.Preview` + `preview_key`, written at ingest into `message.preview` (worker slice, merged) | `go test ./internal/mailparse/` + integration: uid 1 stores `preview = "body of message 1"` and `preview_key = 2`, read back from Postgres | `adfd0633` |
| Render blocking | `internal/render`: https upgrade, placeholder + parked URL for untrusted images, srcset parked whole, `url()` to `none`, fail-closed parse | `go test ./internal/render/` (8 cases) | `f3270c25` |
| T17 PGP signature | `mailparse` reads the signature off the raw bytes (RFC 3156 `multipart/signed`, or a clearsigned body) and keeps the bytes it covers; `internal/mailcrypto` checks it with `ProtonMail/go-crypto` against the keys the store holds for the sender (`address_key` active, `contact_key` current); the verdict lands in `message.crypto`, `message.signature_state` and `message.signer`, and `Email/get` publishes `cryptoType`, `signatureState`, `signer` | `go test ./internal/mailparse/ ./internal/mailcrypto/` (3 + 7 cases: good signature, one byte changed, unknown key, key filed under another address, inline clearsigned, unsigned) + integration `TestImportRecordsTheSignatureVerdict` (valid / invalid / NULL through the real importer) + `server/scripts/signature-proof.sh` (browser: valid badge names the sender, tampered badge says it does not match, unsigned draws none) | pending |
| Agent-skill config | `docs/agents/{issue-tracker,domain}.md` and the Agent skills block in `CLAUDE.md`; triage section omitted (skill absent) | files exist, `gh repo view` resolves the tracker | `d0b2b6bd` |

## Known deviation in the quote collapser

- The toggle's accessible name is hardcoded in English. The reference asks a translator, so a German
  reader sees "Zitierten Text anzeigen" there and English here until the i18n slice lands.

## Known deviations in the merged worker slice (B2 preview)

Recorded because they are behaviour differences, not style:

- The reference computes previews lazily on the first listing (`ThreadRows.php:369-389`); we write them
  at ingest. Same value for new mail, different cost profile for a mailbox imported wholesale.
- `preview_key` is the constant 2. The reference uses 3 for bulk categories, and its "chrome skip" is
  not ported.
- Truncation stops at a word boundary; the reference cuts mid-word with `mb_substr`.
- The HTML fallback previews raw HTML, because at parse time the sanitised body does not exist yet.

## Constraints found while porting

- `golang.org/x/net` v0.65 requires **Go 1.26**, so `server/go.mod` now says `go 1.26.0` and a build
  host must be able to download that toolchain.
- The sanitiser's compose marker list (11 `data-*` attributes) is `[inferred]` from the inventory,
  not re-read from `MailBodySanitizer.php:62-103`. Treat the draft variant as unproven until it is.

## What the inliner does not do yet

- At-rules (`@media`, `@font-face`, `@keyframes`) are not inlined. The reference removes the
  `<style>` block afterwards too, so responsive rules are lost on both sides, but nobody has compared
  the two outputs on a real responsive mail yet.
- `!important` inside the cascade is handled by precedence, not by re-emitting the flag into every
  surviving declaration.

## What the checks actually say

- `check.sh` covers the HTTP surface and the web build, not mail behaviour.
- `db-check.sh` needs Docker; it starts a disposable Postgres and drops it.
- `resume-check.sh` kills a real process with SIGKILL mid-page. It proves the
  ledger with an in-memory Source.
- Message bodies now land in `message` and the trigger fills `search_vector`;
  text search over that vector returns the right row. What is missing is the
  rest of the body pipeline: sanitised `body_html_safe`, snippet columns, thread
  assignment, `raw_path` blobs on disk (part bytes are counted, not stored), and
  `message_id` dedup across folders.
- The IMAP transport is now covered too, against `imapmemserver` in-process: a
  real client, a real server, the real importer, the frozen schema. What is not
  yet covered is a mailbox on a real remote provider, TLS, IDLE, and storing the
  message bodies (P02). `Fetch` proves the bytes arrive; it drops them.
- The parity numbers come from two screenshots of two different builds. A 1.1 %
  mismatch on the inbox chrome is not UI parity: the mail rows, thread view,
  compose, settings and 8 other areas of the PHP UI do not exist yet in React.

## Next units, in order

1. `message_part` + `message_location` rows, then thread assignment, so a
   message is complete rather than only stored.
2. `Email/query` + `Email/get` over the frozen tables, diffed against the
   reference server on one database (the differential harness the plan promises).
3. React mail rows and thread view, diffed against PHP with a seeded demo mailbox
   (`app:test:seed-demo` needs the dev image; the prod image refuses).
