# Spec: the plMail Go rewrite, from the wayfinder map to work

This document replaces the wayfinder map (#108) as the place where the port's requirements live.
Every requirement below names the ticket or decision that produced it. Do not add a requirement
that no ticket names.

## Problem Statement

The owner runs plMail on a PHP stack he must maintain himself. He wants a Go server and a React UI
that do the same job, so he can stop running PHP. The port has one half finished: mail reads,
sends and syncs, and the screens exist. What is missing is an agreed list of what must work
before the PHP stack is turned off, in what order the rest follows, and how each line is proven.

## Solution

One ordered set of requirements, in three tiers. Tier L1 is the MVP: it ships, and it must pass
the hardening bar before cutover. Tier L2 returns after the MVP is proven, in a fixed order. Tier
L3 returns later still. Nothing in L1, L2 or L3 is cut. Multi-identity is the one exception, and
it is out of scope by #110.

The bar is production readiness, not bare feature parity (#109). The full destination stays
parity with the reference app (#108, #111).

## Goal

The owner stops needing the PHP stack. Every feature he uses is ported and proven, and he can name
the day of the cutover because the rollback step was rehearsed (#109, #116).

## Vocabulary

Use the project glossary: `docs/port/glossary/mail.md` (Account, Mailbox, Label, Message, Parity,
Reference server, Frozen schema, Differential harness) and `docs/port/glossary/ui.md` (Surface,
Primitive, Measured route). This spec says "Reference server" for the PHP app, never "the old app".

## User Stories

Each story names the ticket that produced it.

1. As the owner, I want the mail features I use every week to work in the Go app, so that I can
   stop opening the PHP app (#110).
2. As the owner, I want a message I move, trash, label or mark read in the Go app to move at the
   provider too, so that my phone and the web agree (#141).
3. As the owner, I want a filter to move, label, mark read and trash a new arrival, so that my
   sorting rules keep working after cutover (#89, #136).
4. As the owner, I want discard to send a message to the trash, not destroy it, so that a wrong
   rule is recoverable (#136).
5. As the owner, I want my calendar and contacts in the Go app, so that I do not need two apps
   open (#33, #36).
6. As the owner, I want to sign in with a password and a TOTP code, so that one stolen password is
   not enough (#121, #130).
7. As the owner, I want a signed message to show who signed it, so that I can trust or refuse it
   (#37).
8. As the owner, I want a backup whose restore I have run, so that a bad day is recoverable
   (#109, #118).
9. As the owner, I want a rehearsed rollback, so that I can name the cutover day and mean it
   (#109, #116).
10. As an implementer, I want one ordered list of requirements, so that I do not have to re-read
    six decision tickets before I start work (#108, #111).
11. As an implementer, I want every requirement to name its check, so that I cannot claim a
    behaviour that only renders (#109, #108).
12. As the owner, I want the Android client to get mail without the app being open, so that I stop
    polling (#114, #120).

## Tier L1: the MVP

L1 ships, then the hardening bar (#118) opens the cutover (#116). Each row is testable: the last
column names the check that proves it. Do not accept "it renders" as proof for a behaviour row.

| # | Requirement | Source | Proof |
| --- | --- | --- | --- |
| L1.1 | Read, flag, move, delete a Message in a Mailbox, and see it in a Thread. | #108 | `server/scripts/check.sh` live assertions plus `go test ./internal/jmap/...` |
| L1.2 | Compose, reply, reply-all and forward, with a signature, an attachment and the threading headers (`In-Reply-To`, `References`). | #108, #91, #110 | `go test ./internal/sendqueue/`, `./internal/mailparse/`; send through SMTP |
| L1.3 | Filters act on new arrivals only, with all three actions: move to a Mailbox, add a Label, mark read. | #89, #110 | `go test ./internal/rule/...` plus an integration run over a fresh sync |
| L1.4 | Filters offer discard, and discard moves the Message to the provider's trash. It never deletes for good. Permanent deletion stays behind the Disposal settings switch. | #136 | integration: the trash row holds the Message and the Inbox Label is gone |
| L1.5 | A local move, trash, Label change or read flag for a Message arrives at the provider, with idempotent retry, and a visible state when the provider refuses. Covers manual action and filter action. | #141 | integration per provider kind: replay the same job, the provider state converges once |
| L1.6 | Calendar reads in the web app: month view, an event drawn as its occurrences, a clash drawn as a clash. | #33, #110 | browser: month route renders; `web/e2e/parity.mjs` on the calendar route |
| L1.7 | Contacts import over CardDAV, and autocomplete in compose. | #36, #110 | integration import plus browser autocomplete assertion |
| L1.8 | Exactly one identity and one signature per Account. | #110, #123 | settings screen read-back, no second identity in the store |
| L1.9 | Sign-in is email, password and TOTP. OAuth is not a sign-in method. | #110, #121, #130, #94 | `go test ./internal/auth/...` plus a browser sign-in with a fresh TOTP code |
| L1.10 | PGP read path: a signed Message shows a verdict that names the signer, a tampered one says it does not match, an unsigned one draws no badge. | #37, #110 | `server/scripts/signature-proof.sh`; `go test ./internal/mailcrypto/` |
| L1.11 | Mail is sanitised the way the Reference server does it: unknown elements are unwrapped, not dropped, and the two attribute filters apply. | ADR-0002, A1 | `go test ./internal/sanitize/` against the reference goldens |
| L1.12 | A foreign Account id answers `accountNotFound`, never data. | #108 | `go test ./internal/jmap/...` scoping cases |
| L1.13 | The hardening checklist (#118) is closed: a backup that was restored, monitoring that reaches the owner, rotated key and tunnel token, a rehearsed rollback. Exact lines and thresholds: OPEN QUESTION 1. | #109, #118 | one evidence line per checklist item, recorded in the release document |
| L1.14 | The proof itself is trustworthy: no flaky check stands in for a passing one. | #167, #196 | the named tests run 20 times green in CI |

Rows L1.1 to L1.12 are shipped or in progress today. L1.5, L1.13 and L1.14 are open work.

## Tier L2: after the MVP is proven, in this order

The order is settled by #111 and does not change without a new decision. A row's condition must
be met before the row starts.

| # | Requirement | Source | Condition |
| --- | --- | --- | --- |
| L2.1 | Calendar write: `CalendarEvent/set` over JMAP, the editor, create/update/destroy, a repeating event written as occurrences, the change log honoured. | #119 | landed in PR #202 |
| L2.2 | Calendar write behaviour the editor still lacks: click-to-create, drag to move, drag to resize, recurrence editing beyond the six alarms, a failed save that says why. | #112, #119 | #112 closed |
| L2.3 | CalDAV server surface, enough for iOS Calendar, macOS Calendar and Thunderbird. | #113, #35 | #113 closed |
| L2.4 | Google Calendar two-way sync. | #34, #110 | L2.1 to L2.3 done |
| L2.5 | Add an Account with OAuth: Google and Microsoft, client id/secret/redirect in Settings -> Integrations, consent, address read from the provider, IMAP and SMTP over XOAUTH2 with a refreshed token, clear failure states, and no half-configured Account. | #94, #122 | a real Google Account added and synced |
| L2.6 | Multi-account runtime: a second IMAP Account, its own sync worker, one composer identity per Account. | #122, #110 | #122 closed |
| L2.7 | UnifiedPush delivery for the Android client: JMAP PushSubscription state changes reach an arbitrary HTTPS endpoint the app registers. No FCM, no Google credentials. Contract shape: OPEN QUESTION 5. | #114, #120 | #120 closed, then #27 |
| L2.8 | PGP write path and key management: generate a keypair, unlock, import, per-recipient encrypt/sign policy {auto, always, never}, PGP/MIME default, the Encryption settings page with the Reference server's seven cards. | #137 | landed in main (T17b) |
| L2.9 | AI through an OpenAI-compatible endpoint: base URL, encrypted token and a model name in the settings screen; `/chat/completions` streamed and not streamed, `/embeddings`, `/models` for the test button. | #138, #129 | settings screen wired, one real summarise round trip |

## Tier L3: later

Order owned by this spec. It follows the Reference server's settings tree, read as #123 read it
(`SettingsNavigation::TABLE`). Build area by area in tree order, pages in table order inside each
area.

| # | Requirement | Source |
| --- | --- | --- |
| L3.1 | Calendar sharing settings page. | #111, #123 |
| L3.2 | The remaining settings pages, in this build order: `profile`, `region`, `layout`, `whats-new`, `health`, `message-list`, `categories`, `labels`, `disposal`, `mail-search`, `reading`, `compose`, `templates`, `insights`. Each keeps its Coming-soon screen, linked to its ticket, until it is built. | #111, #123 |
| L3.3 | Appearance: the nine groups that need their API, not only their UI. | #190 |
| L3.4 | The Assistant page split into its three cards, on the `ai` page. | #162 |
| L3.5 | The encryption unlock prompt on a fresh keyring. | #161 |

## Non-goals

These are decisions, not omissions. Do not port them by accident.

1. **Multi-identity and aliases.** Out of scope by #110: exactly one identity, one signature per
   Account. Revisit only if the owner reverses #110.
2. **Data migration for non-mail data.** Cutover rebuilds it: mail comes back from IMAP, and
   filters, labels and settings are recreated in the Go app. No one-off migration scripts (#109).
3. **OAuth as a sign-in method.** OAuth adds Accounts; sign-in stays email, password and TOTP
   (#94, #110).
4. **FCM or any Google push credential.** The Android client uses UnifiedPush (#114).
5. **The Ollama provider dialect.** PHP keeps both dialects; the owner picked OpenAI-compatible
   (#138). No Ollama endpoint is provisioned (#115).
6. **A new schema, an ORM, Tailwind or shadcn.** ADR-0001 and ADR-0003.
7. **Byte equality with the Reference server's stored HTML.** The target is a DOM-equal result
   (`docs/port/next-slices.md`, rule 5).

## Non-functional bars

- **Hardening.** The cutover gate is #118's checklist, not a date (#109). Lines and thresholds:
  OPEN QUESTION 1.
- **Backup and rollback.** A backing-up system whose restore was never run does not count. The
  restore drill runs before cutover (#109, #118). Rollback window: OPEN QUESTION 2.
- **Proof for every requirement.** A behaviour row names a check, and the check runs in CI. The
  proof kinds are: unit tests per package, integration tests behind `-tags integration` against
  the frozen schema, `server/scripts/check.sh`, `app-check.sh`, `db-check.sh`, the browser suite,
  and `web/e2e/parity.mjs` for a measured route.
- **Measurement discipline.** A number comes with its host, its method and its run count. The
  earlier 6.9x RAM figure is not a requirement: it compared 43 minutes of uptime against 2 days
  (#180). Do not quote it. Capacity bar: OPEN QUESTION 8.
- **Scoping.** A foreign Account id answers `accountNotFound` for every method (#108, L1.12).

## Seams for test

Four seams exist, and the spec uses them rather than adding new ones:

1. **JMAP wire.** `Email/get`, `Email/query`, `CalendarEvent/set` responses, compared against the
   Reference server where a differential case exists (`docs/port/glossary/mail.md`).
2. **Frozen schema rows.** Integration tests assert stored rows (`message`, `message_part`,
   `message_location`, `contact_key`, the change log), because behaviour that only exists in Go
   memory has not shipped.
3. **Browser routes.** `GET/POST/PUT/DELETE /api/...` call the JMAP methods, so a browser test
   proves the wire path and the screen together.
4. **Measured routes.** `web/e2e/parity.mjs` screenshots the inbox and the thread view against
   the Reference server (`docs/port/glossary/ui.md`).

The highest seam that answers a question wins. A new unit-level seam needs a reason the four
above cannot answer.

## Implementation Decisions

- **ADR-0001**, port to Go + React on the frozen schema, in this fork. `server/` and `web/`.
- **ADR-0002**, the sanitiser is hand-written on `x/net/html`, not `bluemonday`, because unwrap
  mode and the per-attribute filters do not exist there.
- **ADR-0003**, Radix primitives plus our own CSS. No Tailwind, no shadcn.
- **ADR-0004**, required fields carry no marker, optional fields say `optional`, one shared label
  component, and a test enforces it. This overrides the Reference server's asterisk on purpose.
- **JMAP framework**: `go-jmapserver` v0.1.4, settled by the bakeoff (`docs/port/bakeoff.md`).
- **Rules run on new arrivals only.** The Reference server bypasses rules on its re-pointing
  paths, and the port matches that (#136).
- **Discard is not delete.** Discard is the Reference server's `trash` action: remove the Inbox
  label, attach Trash, one provider call (#136).
- **Filter action naming.** The action lives on the Filters page as "Move to trash". The Disposal
  page only controls the delete-for-good button (#136).
- **One label component** renders every form label, and a test fails on a hand-written one
  (ADR-0004).

## OPEN QUESTIONS

Each one blocks a requirement above. The named ticket must answer it. Do not guess.

1. **Hardening checklist and thresholds.** Which backup schedule, which monitoring channel reaches
   the owner and at what threshold, how the encryption key and the tunnel token rotate, and what
   the rollback window is. Blocks L1.13. Answer: #118.
2. **Cutover and rollback.** Which day, how long both stacks run side by side, what proves the Go
   side is the source of truth, and how long rollback stays open. Blocks the cutover. Answer:
   #116.
3. **CalDAV surface.** Which PROPFIND properties, which REPORTs, discovery paths and auth are
   enough for iOS Calendar, macOS Calendar and Thunderbird. Blocks L2.3. Answer: #113 and #35.
4. **Calendar write behaviour.** Click-to-create, drag to move, drag to resize, the recurrence
   editor, time zones, and what a failed save says. Blocks L2.2. Answer: #112.
5. **UnifiedPush contract.** Which endpoint types are accepted (HTTPS only, private addresses or
   not, to prevent SSRF), the payload, the auth, the retry and backoff, how a dead endpoint is
   disabled, and what the app registers. Blocks L2.7. Answer: #120, then #27.
6. **Multi-account runtime shape.** How a second Account is added and synced, and how the composer
   picks an identity per Account. Blocks L2.6. Answer: #122.
7. **Credentials not yet provisioned.** The Google OAuth client (id, secret, redirect URI) and the
   PGP test key pair do not exist yet. Blocks L2.4 and L2.5. Answer: #115.
8. **Capacity bar.** No RSS requirement exists until the comparison is repeated at equal uptime,
   twice, with run count and spread. Blocks any performance claim. Answer: #180.
9. **How much of L1 must land before the cutover day is named.** #109 lists calendar write and
   Android push as part of "done", and #111 moved both to L2. If the owner wants the cutover to
   wait for them, L2.1 to L2.7 move into L1. Answer: #116, with #109.

## Further Notes

- Open work that is already ticketed and belongs to this spec, by tier: L1 = #141 (provider
  sync-back), #167 and #196 (flakes that undermine the proof), #214 (`message.signer` backfill),
  #207 (a stored browser session so an e2e run starts signed in). L2 = #94, #122, #120, #27, #138,
  #129, #162. L3 = #190, #161, #203.
- The map #108 hands off here and is closed. Reopen it only when a new decision needs the map and
  no ticket covers it.
- The PHP tree stays in the repo and stays runnable until #78. The differential harness needs it.
- This spec does not plan the deploy. That is `docs/port/release.md` and #116.

## Things that bite

- **Two tickets disagree about the cutover bar.** #109 puts calendar write and Android push inside
  "done"; #111 moved both to L2. Read OPEN QUESTION 9 before you promise a date, and settle it on
  #116.
- **A deferral is not a cut.** Every row of L2 and L3 stays on the tracker and keeps its issue. Do
  not delete a ticket because it is "later".
- **The 6.9x RAM figure measured uptime, not architecture** (#180). Do not quote it, in a design
  review or in a release note.
- **A green check that flakes is not proof.** #167 and #196 are L1 work, not polish.
- **A new docs page needs a `## Things that bite` section.** The suite fails without it.
