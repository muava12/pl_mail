# server/db

`schema.sql` is the **frozen schema**: the DDL that the 248 Doctrine migrations in `migrations/`
produce, dumped as plain SQL. The Go server applies it directly; PHP is not needed to run the port.

Measured on 2026-12-10 against the repository's own pgvector image:

- 94 tables, 260 indexes, 370 public functions, 7003 lines
- extensions: `btree_gist`, `pg_trgm`, `vector`
- `plmail_message_search_vector()` and the other triggers are in the dump verbatim, so full-text
  search behaves the same on both servers.

## Regenerate

```bash
./server/scripts/make-schema.sh
```

The script starts a disposable Postgres from `compose.go-port.yaml` (built from `docker/postgres`, so
`vector` is available), runs the published `ghcr.io/karatektus/pl_mail:latest` image once to apply every
migration, dumps the schema, then applies it to an empty database and compares table counts and
extensions. It prints `SCHEMA OK` or fails.

pg_dump 18 brackets the dump with `\restrict <token>` and `\unrestrict <token>`, and the token is
random in every dump. `make-schema.sh` rewrites both to the fixed `plmail-schema-dump`, so two
dumps of the same database are byte for byte the same and a regeneration does not leave two lines of
noise in the diff (#167). A dump written before that change carries the older random token: the first
regeneration rewrites those two lines once, and nothing after it moves.

## Why generate instead of hand-write

The schema is not a translation target. `plmail_message_search_vector()` weights four columns, caps the
body at 200k characters, and feeds a trigram arm and a tsquery arm; the 20+ partial indexes and the
thread/binned triggers decide both plan shape and row counts. Hand-writing that would be a second
implementation of search, not a port.
