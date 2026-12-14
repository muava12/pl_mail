package testdb

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/jackc/pgx/v5"
)

// schemaPath is where the frozen DDL sits, relative to the module root. The Go
// server never creates a table, so a test database that has none is not a
// database this server can work with.
const schemaPath = "db/schema.sql"

// ensureSchema loads the frozen schema into a database that has none, once per
// process, under an advisory lock so that two packages starting together do not
// both try. A database that already carries it costs one catalog lookup.
func ensureSchema(ctx context.Context, conn *pgx.Conn) error {
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, schemaLock); err != nil {
		return fmt.Errorf("take the schema lock: %w", err)
	}
	defer func() {
		// The lock dies with the connection, so a failed unlock is harmless.
		_, _ = conn.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, schemaLock)
	}()

	var present bool
	if err := conn.QueryRow(ctx, `SELECT to_regclass('public."user"') IS NOT NULL`).Scan(&present); err != nil {
		return fmt.Errorf("look for the schema: %w", err)
	}
	if present {
		return nil
	}

	path, err := schemaFile()
	if err != nil {
		return err
	}
	ddl, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}

	// One simple-protocol Exec: schema.sql is a pg_dump, so it is thousands of
	// statements and the extended protocol takes one per call.
	if _, err := conn.Exec(ctx, stripMetaCommands(string(ddl)), pgx.QueryExecModeSimpleProtocol); err != nil {
		return fmt.Errorf("load %s: %w", path, err)
	}
	return nil
}

// stripMetaCommands drops psql's own lines. A pg_dump 18 output opens with
// `\restrict <token>` and closes with `\unrestrict <token>`; psql reads those,
// the wire protocol does not, and they are the only lines a server cannot take.
func stripMetaCommands(ddl string) string {
	lines := strings.Split(ddl, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), `\`) {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

// schemaFile answers the path of the frozen DDL: the one a shell named, else the
// one beside this package's source, else the one above the working directory.
func schemaFile() (string, error) {
	if named := strings.TrimSpace(os.Getenv(envSchema)); named != "" {
		return named, nil
	}
	if _, this, _, ok := runtime.Caller(0); ok {
		// internal/testdb/testdb -> module root
		if path := filepath.Join(filepath.Dir(this), "..", "..", schemaPath); exists(path) {
			return path, nil
		}
	}
	if dir, err := os.Getwd(); err == nil {
		for range 6 {
			for _, candidate := range []string{filepath.Join(dir, "server", schemaPath), filepath.Join(dir, schemaPath)} {
				if exists(candidate) {
					return candidate, nil
				}
			}
			dir = filepath.Dir(dir)
		}
	}
	return "", fmt.Errorf("cannot find %s: set %s", schemaPath, envSchema)
}

// exists reports whether a path is a readable file.
func exists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}
