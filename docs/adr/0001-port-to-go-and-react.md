# The port is Go + React, in this fork, on the frozen schema

plMail is ported to a Go backend and a React frontend at full parity with the PHP server at commit
`476bb7f` (v0.5.0). The Go code lives in `server/` beside the untouched PHP app, so the reference
server keeps running and the two can be diffed against one Postgres database. Parity is proven by a
differential harness, not by a new test suite: 193 Playwright specs and record/replay of JMAP
responses, reference on one side, port on the other.

The database schema is adopted verbatim from `migrations/` (248 migrations: `search_vector` triggers,
partial indexes, `pg_trgm`, `pgvector`). Rewriting it would mean rewriting search semantics, which is
not a port. The Go side reaches it with `pgx` and hand-written SQL; `sqlc` only generates types.

The first shippable milestone is mail only: inbox, read, compose, send, search. Calendar, contacts,
files and crypto come after, because they are 110 to 150 dev-days on their own.

## Considered options

- **Separate repo for the Go port**: rejected, the differential harness would have to pin two repos
  and two running servers across them.
- **New clean schema plus a migration layer**: rejected, it forces a risky data migration before one
  line of Go exists, and it silently redefines what search returns.
- **Next.js for the frontend**: rejected, the reference paints theme and locale into `<html>` before
  any JS runs (`templates/_layout/app.html.twig:27-33`), and a Go-served shell does that without a
  Node runtime in production.
- **An ORM (GORM, ent)**: rejected, the search path depends on `websearch_to_tsquery`, trigram arms and
  20+ partial indexes; an ORM hides the query plan that decides whether search works.

## Consequences

- The PHP app stays in the repo and stays runnable for as long as the harness needs it.
- The license stays AGPL-3.0. The fork is public, which satisfies the network clause.
- Two credential kinds exist side by side during the port. App passwords (`plmail_…`) are the only ones
  the milestone needs; OIDC, TOTP and the 8 rate limiters arrive with the auth slice.
