//go:build integration

package selftest

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/muava12/pl_mail/server/internal/auth"
)

// The app-password row is a statement about the frozen schema, so this test writes
// real api_token rows and reads them back through a run: the two counts and the
// digest match are one query each, and a column name that disagrees with the
// schema is the failure a fake source cannot show.
//
// It is the reported bug, driven the way an operator meets it: a file on the box
// that matches no row, then one that does.
func TestTheAppPasswordRowFollowsTheFileAndTheSchema(t *testing.T) {
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, testDSN())
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	defer pool.Close()

	suffix := time.Now().UnixNano()
	email := fmt.Sprintf("app-password-%d@plmail.test", suffix)
	var userID int32
	if err := pool.QueryRow(ctx, `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, 'x', 'App', 'Password', now(), now()) RETURNING id`,
		email).Scan(&userID); err != nil {
		t.Fatalf("user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM "user" WHERE id = $1`, userID)
	})

	const secret = "plmail_0123456789abcdef"
	if _, err := pool.Exec(ctx, `
		INSERT INTO api_token (name, token_hash, hint, created_at, updated_at, usr_id)
		VALUES ('box-03 JMAP', $1, $2, now(), now(), $3)`,
		auth.HashAppPassword(secret), secret[len(auth.AppPasswordPrefix):len(auth.AppPasswordPrefix)+6], userID); err != nil {
		t.Fatalf("api_token: %v", err)
	}

	path := filepath.Join(t.TempDir(), "app_password")
	write := func(contents string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}

	opts := Options{
		Source:          pool,
		AppPasswordFile: path,
		Queue:           func(context.Context) (Queue, error) { return Queue{}, nil },
		Push:            func() int { return 0 },
	}

	// The file the deployment actually holds authenticates, so the row passes.
	write(secret + "\n")
	row := appPasswordRow(t, Run(ctx, opts))
	if row.Status != Pass {
		t.Fatalf("row %+v, want a pass for a file that matches a row", row)
	}

	// The reported state: the row is there, the file is not the one it was minted
	// for, and the row says which file and what happened.
	write("plmail_stale_secret")
	row = appPasswordRow(t, Run(ctx, opts))
	if row.Status != Fail {
		t.Fatalf("row %+v, want a failure for a file that matches no row", row)
	}
	if !strings.Contains(row.Detail, "does not match any token") {
		t.Fatalf("detail %q does not name the mismatch", row.Detail)
	}
	if !strings.Contains(row.Detail, path) {
		t.Fatalf("detail %q does not name the file", row.Detail)
	}
	if strings.Contains(row.Detail, "plmail_stale_secret") || strings.Contains(row.Detail, secret) {
		t.Fatalf("detail carries a secret: %q", row.Detail)
	}

	// A revoked row is not a row that authenticates, so the file that matched a
	// moment ago is a mismatch now. This is the second way a box gets a 401.
	if _, err := pool.Exec(ctx,
		`UPDATE api_token SET revoked_at = now() WHERE usr_id = $1`, userID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	write(secret)
	row = appPasswordRow(t, Run(ctx, opts))
	if row.Status != Fail || !strings.Contains(row.Detail, "does not match any token") {
		t.Fatalf("row %+v, want a failure for a revoked credential", row)
	}

	// No configured file at all: the row says that instead of failing a check it
	// has no path for. This database holds other users' tokens, which is what the
	// row then counts.
	opts.AppPasswordFile = ""
	row = appPasswordRow(t, Run(ctx, opts))
	if row.Status != Skip || !strings.Contains(row.Detail, "PLMAIL_APP_PASSWORD_FILE") {
		t.Fatalf("row %+v, want the no-file skip", row)
	}
}
