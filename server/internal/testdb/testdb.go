// Package testdb is the one door between a Go test and Postgres (#178).
//
// Every SQL suite used to carry its own copy of the same twelve lines: read
// DATABASE_URL, and when it was empty fall back to the shared playground stack
// on 127.0.0.1:54329. The fallback was the bug. A machine with no database did
// not skip, it failed with "connection refused" from a port nobody had told it
// about, and a machine with the playground up ran the suite against a database
// shared with every other agent on the box. Fifteen copies meant fifteen
// slightly different answers to "which database is this test about".
//
// The rules now live here and nowhere else:
//
//   - PLMAIL_TEST_DSN, else DATABASE_URL, else skip. There is no default port.
//   - The database the run was given gets the frozen schema from
//     server/db/schema.sql, loaded once per process, whatever it started with.
//   - Main is TestMain for a package with SQL tests: one line per package when
//     this run has no database, so the absence is stated instead of guessed.
//
// The package deliberately does not import internal/store. The store package's
// own tests use this harness, and a harness that imported store would close an
// import cycle in the test build ("import cycle not allowed in test"), which is
// where thirteen of the copies lived. Callers open the store themselves:
//
//	s, err := store.Open(ctx, testdb.DSN(t))
//
// The build tag does not live here. The SQL suites stay behind
// `//go:build integration`, because a package's TestMain can say why a package
// skipped but cannot say anything at all on a passing `go test ./...` run: with
// no -v, go test prints one "ok" line per package and nothing the test binary
// printed. Honesty therefore has to come from the command that runs them:
// server/scripts/check.sh and the CI integration job both set the DSN, run with
// -v, and fail when any test skipped.
package testdb

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The variables that point a test at a database, in the order they are read.
// PLMAIL_TEST_DSN wins so that a shell can hold a working DATABASE_URL for the
// server and still send the tests somewhere else.
const (
	envTestDSN = "PLMAIL_TEST_DSN"
	envDSN     = "DATABASE_URL"
	// envSchema names the frozen DDL to load, for a checkout whose layout moved.
	envSchema = "PLMAIL_TEST_SCHEMA"
)

// schemaLock is the advisory lock two packages take turns on while one of them
// loads the frozen DDL into a database that has none. The value is "plmail" in
// ASCII, and nothing else on the server takes a lock with it.
const schemaLock int64 = 0x706c6d61696c

// connectTimeout bounds the one connection this package makes for itself. A
// database that is up answers in milliseconds; one that is down must not turn a
// test run into a hang.
const connectTimeout = 15 * time.Second

// boot is what the run learned the first time a test asked.
type boot struct {
	dsn    string // empty when this run has no database
	reason string // why it has none, phrased for one line of output
}

var (
	bootOnce sync.Once
	booted   boot
)

// state connects, checks the schema, and remembers the answer for the process.
func state() boot {
	bootOnce.Do(func() { booted = connect() })
	return booted
}

// connect reads the DSN, proves the database answers, and makes sure it carries
// the frozen schema. It never returns an error: the reason travels in the
// struct so that DSN can skip and Main can print.
func connect() boot {
	name, dsn := lookupDSN()
	if dsn == "" {
		return boot{reason: "no database: " + envDSN + " and " + envTestDSN + " are unset"}
	}

	ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
	defer cancel()

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return boot{reason: fmt.Sprintf("%s=%s does not answer: %v", name, redact(dsn), err)}
	}
	defer func() {
		// Closing is cheap and the context is gone; a failed close is not a test
		// failure, the connection is.
		closeCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = conn.Close(closeCtx)
	}()

	if err := ensureSchema(ctx, conn); err != nil {
		return boot{reason: fmt.Sprintf("%s=%s cannot take the frozen schema: %v", name, redact(dsn), err)}
	}
	return boot{dsn: dsn}
}

// lookupDSN answers the variable that named a database and its value.
func lookupDSN() (name, dsn string) {
	for _, key := range []string{envTestDSN, envDSN} {
		if value := strings.TrimSpace(os.Getenv(key)); value != "" {
			return key, value
		}
	}
	return "", ""
}

// DSN returns the DSN of the database under test, or skips the test when this
// run has none. It is the only place a test learns where Postgres is.
func DSN(t *testing.T) string {
	t.Helper()

	b := state()
	if b.dsn == "" {
		t.Skip("testdb: " + b.reason)
	}
	return b.dsn
}

// Pool opens a pool on the test database, proves it answers, and closes it when
// the test ends.
func Pool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	return Open(t, DSN(t))
}

// Open opens a pool on one DSN: DSN is the usual argument, and Schema passes the
// DSN of the schema its own pool must use.
func Open(t *testing.T, dsn string) *pgxpool.Pool {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
	defer cancel()

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("testdb: open pool: %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		t.Fatalf("testdb: ping: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// Schema gives one test an empty copy of the named tables, in a schema of its
// own, and drops that schema when the test ends. It answers a pool whose
// connection is pointed at the copy, so a call is the same shape as Pool.
//
// This is for tests that cannot share a database: first-run setup has to prove
// itself on a table with no user row, and every other test creates users too.
// The tables are cloned with LIKE ... INCLUDING ALL, which carries columns,
// defaults, identity, indexes and CHECK constraints, and does not carry
// triggers or foreign keys. Name the tables the test reads and writes; a
// trigger on one of them is a reason to write the test against the run database
// instead of a copy of it.
func Schema(t *testing.T, tables ...string) *pgxpool.Pool {
	t.Helper()
	return Open(t, SchemaDSN(t, tables...))
}

// SchemaDSN is Schema without the pool: the DSN of an empty copy of the named
// tables, for a caller that opens its own connection to it instead of a pool.
// It exists for the packages whose own code takes a DSN (internal/store's Open)
// and whose tests therefore cannot be handed a pool.
//
// A count over a whole table is the reason to reach for it. The database under
// test is shared with every other package of the run, so "the queue holds two
// more rows than before" is a statement about rows somebody else may have added
// in between (#235). In a copy, the only rows are the ones the test wrote.
func SchemaDSN(t *testing.T, tables ...string) string {
	t.Helper()

	ctx := context.Background()
	admin := Open(t, DSN(t))

	name := fmt.Sprintf("testdb_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+name); err != nil {
		t.Fatalf("testdb: create schema %s: %v", name, err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(context.Background(), "DROP SCHEMA "+name+" CASCADE"); err != nil {
			t.Logf("testdb: drop schema %s: %v", name, err)
		}
	})

	for _, table := range tables {
		ddl := fmt.Sprintf("CREATE TABLE %s.%s (LIKE public.%s INCLUDING ALL)", name, table, table)
		if _, err := admin.Exec(ctx, ddl); err != nil {
			t.Fatalf("testdb: clone %s into %s: %v", table, name, err)
		}
	}

	return withSearchPath(t, DSN(t), name)
}

// Main is TestMain for a package whose tests need Postgres. It states the
// absence of a database once per package and then runs the tests anyway: a
// package that also holds unit tests must still run them.
//
// Without it a package says nothing at all about the suites it skipped, which is
// the shape of the problem this package exists to end.
func Main(m *testing.M) int {
	if b := state(); b.dsn == "" {
		fmt.Printf("testdb: %s; the Postgres tests in this package did not run\n", b.reason)
	}
	return m.Run()
}

// withSearchPath points one DSN at a schema. pgx passes unknown query
// parameters to the server as run-time parameters, so `options` carries the
// session's search_path and the test's queries reach the copy.
func withSearchPath(t *testing.T, dsn, schema string) string {
	t.Helper()

	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("testdb: parse dsn: %v", err)
	}
	query := u.Query()
	query.Set("options", "-c search_path="+schema)
	// url.Values.Encode writes a space as "+", and libpq reads that as a plus
	// sign: the parameter name then arrives as "+search_path".
	u.RawQuery = strings.ReplaceAll(query.Encode(), "+", "%20")
	return u.String()
}

// redact is what may be printed about a DSN: everything but the password. A
// reason line must never carry a credential into a log.
func redact(dsn string) string {
	u, err := url.Parse(dsn)
	if err != nil || u.Scheme == "" {
		return "(a DSN that could not be parsed)"
	}
	return u.Redacted()
}
