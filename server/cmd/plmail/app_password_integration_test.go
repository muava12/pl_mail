//go:build integration

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/muava12/pl_mail/server/internal/auth"
)

// The whole point of the subcommand, against real rows: a token it mints is a
// token the JMAP surface accepts, and the file it writes is the same credential.
// Before this, a box could only get a credential by hand-editing api_token, which
// is how a password file ended up matching no row at all (issue #181).
func TestAppPasswordMintsACredentialTheJMAPSurfaceAccepts(t *testing.T) {
	ctx := context.Background()
	st := openScopeStore(t)
	defer st.Close()

	u := newScopeUser(t, st, "app-password", true)

	// The box's shape: one file, written by the command, read back by whoever
	// configures the client.
	path := filepath.Join(t.TempDir(), "app_password")
	var out bytes.Buffer
	if err := runAppPassword(ctx, auth.NewService(st.DB()),
		appPasswordOptions{email: u.email, name: "box-03 JMAP", writePath: path}, &out); err != nil {
		t.Fatalf("app-password: %v", err)
	}

	// One line, the secret, and it is the same string the file holds.
	secret := strings.TrimSuffix(out.String(), "\n")
	if secret == out.String() || secret == "" {
		t.Fatalf("printed %q, want one line carrying the secret", out.String())
	}
	if !strings.HasPrefix(secret, auth.AppPasswordPrefix) {
		t.Fatalf("minted %q, which is not one of our app passwords", secret)
	}
	if strings.Count(out.String(), secret) != 1 {
		t.Fatalf("the secret appears more than once in %q", out.String())
	}
	fileContents, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if string(fileContents) != secret {
		t.Fatal("the file does not hold the minted secret")
	}
	if info, statErr := os.Stat(path); statErr != nil {
		t.Fatalf("stat %s: %v", path, statErr)
	} else if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("mode %o, want 600", perm)
	}

	// What store.AuthAppPassword answers is what the JMAP surface answers: the
	// user id, or refused. The credential from the file is the one that works.
	userID, ok, err := st.AuthAppPassword(ctx, u.email, strings.TrimSpace(string(fileContents)))
	if err != nil || !ok {
		t.Fatalf("the minted app password does not authenticate: ok=%v err=%v", ok, err)
	}
	if userID != u.userID {
		t.Fatalf("authenticated as user %d, want %d", userID, u.userID)
	}

	// A wrong token still answers 401: the check is the digest, not the prefix.
	wrong := secret[:len(secret)-1] + flip(secret[len(secret)-1])
	if _, ok, err := st.AuthAppPassword(ctx, u.email, wrong); err != nil || ok {
		t.Fatalf("a wrong app password authenticated: ok=%v err=%v", ok, err)
	}
	if _, ok, _ := st.AuthAppPassword(ctx, "someone-else@plmail.test", secret); ok {
		t.Fatal("the app password authenticated for another address")
	}

	// Only the digest is stored: the row cannot give the secret back, and the
	// secret is nowhere in it.
	var storedHash, storedName, hint string
	if err := st.DB().QueryRow(ctx, `
		SELECT token_hash, name, hint FROM api_token WHERE usr_id = $1 AND name = 'box-03 JMAP'
		ORDER BY id DESC LIMIT 1`, u.userID).Scan(&storedHash, &storedName, &hint); err != nil {
		t.Fatalf("read the row back: %v", err)
	}
	if storedHash != auth.HashAppPassword(secret) {
		t.Fatalf("token_hash is %q, want the SHA-256 hex of the secret", storedHash)
	}
	if strings.Contains(storedHash, secret) || strings.Contains(hint, secret) {
		t.Fatal("the row carries the plaintext secret")
	}
	if hint != secret[len(auth.AppPasswordPrefix):len(auth.AppPasswordPrefix)+6] {
		t.Fatalf("hint %q is not the six characters after the prefix", hint)
	}
}

// flip changes one hex character, so the wrong-secret case cannot pass by luck.
func flip(c byte) string {
	if c == 'a' {
		return "b"
	}
	return "a"
}

// A second run mints a second credential and ends neither: a box that mints twice
// keeps the client it already configured working.
func TestAppPasswordLeavesEarlierCredentialsAlone(t *testing.T) {
	ctx := context.Background()
	st := openScopeStore(t)
	defer st.Close()

	u := newScopeUser(t, st, "app-password-two", true)
	svc := auth.NewService(st.DB())

	for range 2 {
		var out bytes.Buffer
		if err := runAppPassword(ctx, svc, appPasswordOptions{email: u.email}, &out); err != nil {
			t.Fatalf("app-password: %v", err)
		}
	}

	var active int
	if err := st.DB().QueryRow(ctx,
		`SELECT count(*) FROM api_token WHERE usr_id = $1 AND revoked_at IS NULL`, u.userID).Scan(&active); err != nil {
		t.Fatalf("count: %v", err)
	}
	// newScopeUser's own credential plus one per run.
	if active != 3 {
		t.Fatalf("%d active app passwords, want the three rows that were minted", active)
	}
	// The first run's credential, made by newScopeUser, still authenticates.
	if _, ok, err := st.AuthAppPassword(ctx, u.email, u.secret); err != nil || !ok {
		t.Fatalf("an existing credential stopped working: ok=%v err=%v", ok, err)
	}
}
