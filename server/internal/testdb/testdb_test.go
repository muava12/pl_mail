package testdb

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The loader turns a pg_dump into statements a server can take. psql's own lines
// are the one thing it cannot, and they are the first line of the file.
func TestTheLoaderDropsOnlyTheLinesPsqlReads(t *testing.T) {
	dump := "\n\\restrict abc123\nCREATE TABLE public.x (id int);\n-- a comment\nSET statement_timeout = 0;\n\\unrestrict abc123\n"

	got := stripMetaCommands(dump)
	if strings.Contains(got, `\restrict`) || strings.Contains(got, `\unrestrict`) {
		t.Fatalf("a meta-command survived:\n%s", got)
	}
	for _, want := range []string{"CREATE TABLE public.x", "-- a comment", "SET statement_timeout"} {
		if !strings.Contains(got, want) {
			t.Fatalf("the loader dropped %q:\n%s", want, got)
		}
	}
}

// A reason line reaches a log, so it carries everything but the password.
func TestARedactedDSNKeepsItsPasswordOutOfTheLine(t *testing.T) {
	got := redact("postgres://app:s3cret@127.0.0.1:54329/app?sslmode=disable")
	if strings.Contains(got, "s3cret") {
		t.Fatalf("redact kept the password: %s", got)
	}
	if !strings.Contains(got, "127.0.0.1:54329/app") {
		t.Fatalf("redact dropped where the database is: %s", got)
	}
	if got := redact("not a dsn at all"); strings.Contains(got, "not a dsn") {
		t.Fatalf("redact echoed a string it could not parse: %s", got)
	}
}

// The frozen DDL is in the module, next to the package that loads it.
func TestTheFrozenSchemaIsWhereTheLoaderLooksForIt(t *testing.T) {
	path, err := schemaFile()
	if err != nil {
		t.Fatalf("schemaFile: %v", err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if !strings.Contains(string(body), "CREATE TABLE public.account") {
		t.Fatalf("%s is not the frozen schema", path)
	}
	if filepath.Base(filepath.Dir(path)) != "db" {
		t.Fatalf("%s is not in a db directory", path)
	}
}
