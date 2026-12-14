package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/muava12/pl_mail/server/internal/auth"
)

// fakeMinter answers the two questions the subcommand asks, so the secret it
// hands back is the one a test can look for in a file and in an answer.
type fakeMinter struct {
	user      auth.User
	findErr   error
	mintErr   error
	secret    string
	mintedFor int32
	mintedAs  string
}

func (m *fakeMinter) UserByEmail(_ context.Context, email string) (auth.User, error) {
	if m.findErr != nil {
		return auth.User{}, m.findErr
	}
	user := m.user
	user.Email = email
	return user, nil
}

func (m *fakeMinter) MintAppPassword(_ context.Context, userID int32, name string) (auth.AppPassword, string, error) {
	if m.mintErr != nil {
		return auth.AppPassword{}, "", m.mintErr
	}
	m.mintedFor, m.mintedAs = userID, name
	return auth.AppPassword{ID: 7, Name: name, Hint: "abcdef"}, m.secret, nil
}

// The secret is printed exactly once, in one line, with nothing around it: a
// script reads that line and a person copies it. A second copy anywhere in the
// answer is the mistake this pins down.
func TestAppPasswordPrintsTheSecretOnceAndNothingElse(t *testing.T) {
	mint := &fakeMinter{user: auth.User{ID: 42}, secret: "plmail_" + strings.Repeat("a", 64)}
	var out bytes.Buffer

	err := runAppPassword(context.Background(), mint,
		appPasswordOptions{email: "owner@plmail.test", name: "box-03 JMAP"}, &out)
	if err != nil {
		t.Fatalf("app-password: %v", err)
	}

	if got, want := out.String(), mint.secret+"\n"; got != want {
		t.Fatalf("printed %q, want the secret and one line break", got)
	}
	if n := strings.Count(out.String(), mint.secret); n != 1 {
		t.Fatalf("the secret appears %d times, want once", n)
	}
	if mint.mintedFor != 42 || mint.mintedAs != "box-03 JMAP" {
		t.Fatalf("minted %d/%q, want the user the address named and the label", mint.mintedFor, mint.mintedAs)
	}
}

// -write is a second copy of the same one string, readable by its owner only. A
// file that already existed with a wider mode is narrowed, not left open.
func TestAppPasswordWritesTheFileWithMode600(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app_password")
	if err := os.WriteFile(path, []byte("an older secret"), 0o644); err != nil {
		t.Fatalf("seed the file: %v", err)
	}

	mint := &fakeMinter{user: auth.User{ID: 42}, secret: "plmail_" + strings.Repeat("b", 64)}
	var out bytes.Buffer

	err := runAppPassword(context.Background(), mint,
		appPasswordOptions{email: "owner@plmail.test", writePath: path}, &out)
	if err != nil {
		t.Fatalf("app-password: %v", err)
	}

	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if string(contents) != mint.secret {
		t.Fatalf("the file holds %q, want the minted secret and no line break", contents)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("mode %o, want 600", perm)
	}
	// The secret is still printed: -write adds a copy, it does not replace one.
	if !strings.Contains(out.String(), mint.secret) {
		t.Fatalf("printed %q, want the secret", out.String())
	}
}

// An address with no row mints nothing and prints nothing: the refusal names the
// address, so a typo is one line away from being fixed.
func TestAppPasswordRefusesAnAddressWithNoUser(t *testing.T) {
	mint := &fakeMinter{findErr: auth.ErrNoUser}
	var out bytes.Buffer

	err := runAppPassword(context.Background(), mint, appPasswordOptions{email: "nobody@plmail.test"}, &out)
	if err == nil {
		t.Fatal("an unknown address minted a credential")
	}
	if !errors.Is(err, auth.ErrNoUser) {
		t.Fatalf("%v does not unwrap to auth.ErrNoUser", err)
	}
	if !strings.Contains(err.Error(), "nobody@plmail.test") {
		t.Fatalf("%q does not name the address", err)
	}
	if out.Len() != 0 {
		t.Fatalf("printed %q without minting anything", out.String())
	}
	if mint.mintedFor != 0 {
		t.Fatal("minted a credential for a user that was never found")
	}
}

// A mint that fails writes no file either: half a credential on disk is worse
// than none, because the next reader believes it.
func TestAppPasswordWritesNoFileWhenTheMintFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app_password")
	mint := &fakeMinter{user: auth.User{ID: 42}, mintErr: errors.New("insert app password: connection refused")}
	var out bytes.Buffer

	err := runAppPassword(context.Background(), mint, appPasswordOptions{email: "owner@plmail.test", writePath: path}, &out)
	if err == nil || !strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("err = %v, want the mint's own error", err)
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Fatalf("a file was written for a mint that failed: %v", statErr)
	}
	if out.Len() != 0 {
		t.Fatalf("printed %q without a credential", out.String())
	}
}

// The command line: one address, an optional label and an optional file. An
// unknown word is refused rather than ignored, so a typo cannot mint a
// credential nobody meant to create.
func TestAppPasswordFlags(t *testing.T) {
	opts, err := appPasswordFlags("app-password", []string{"-email", "  owner@plmail.test  ", "-name", " box ", "-write", " /tmp/app_password "})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if opts.email != "owner@plmail.test" || opts.name != "box" || opts.writePath != "/tmp/app_password" {
		t.Fatalf("parsed %+v, want the three trimmed values", opts)
	}

	if _, err := appPasswordFlags("app-password", []string{"-email", "owner@plmail.test", "-secret", "x"}); err == nil {
		t.Fatal("-secret was accepted; this command mints the secret, it never takes one")
	}

	if _, err := appPasswordFlags("app-password", []string{"-h"}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("-h = %v, want flag.ErrHelp", err)
	}
}
