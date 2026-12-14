package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"strings"

	"github.com/muava12/pl_mail/server/internal/auth"
	"github.com/muava12/pl_mail/server/internal/store"
)

// appPassword mints one app password for one existing user and prints it once.
//
// This exists because a deployment needs a credential the JMAP surface accepts,
// and the only other ways to get one were a browser (Settings → App passwords)
// or hand-written SQL against api_token. A hand-written row is how a box ends up
// with a password file that matches no token at all, which answers 401 with no
// clue why (issue #181). The row and the file are minted together here, so they
// cannot drift apart.
//
// It never prints an existing secret: only a SHA-256 digest is stored, so no
// command could. Each run mints a new credential and leaves every other one
// alone.
func appPassword(args []string) {
	opts, err := appPasswordFlags("app-password", args)
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		log.Fatalf("app-password: %v", err)
	}
	if opts.email == "" {
		log.Fatal("app-password: pass -email <address>. -name <label> and -write <path> are optional.")
	}

	ctx := context.Background()
	st, err := store.Open(ctx, "")
	if err != nil {
		log.Fatalf("app-password: %v", err)
	}
	defer st.Close()

	if err := runAppPassword(ctx, auth.NewService(st.DB()), opts, os.Stdout); err != nil {
		log.Fatalf("app-password: %v", err)
	}

	// The report goes to the log, never to stdout: stdout carries the secret and
	// nothing else, so a script can read one line out of it.
	if opts.writePath != "" {
		log.Printf("app-password: minted %q for %s, written to %s with mode 600", opts.name, opts.email, opts.writePath)
		return
	}
	log.Printf("app-password: minted %q for %s", opts.name, opts.email)
}

// appPasswordOptions is the whole command line. No flag carries a secret: this
// command mints one, and the only one it ever needs to know is the address of
// the person it belongs to.
type appPasswordOptions struct {
	email     string
	name      string
	writePath string
}

// appPasswordFlags declares the command line of the subcommand. An unknown word
// is refused rather than ignored, so a typo cannot mint a credential nobody
// meant to create.
func appPasswordFlags(name string, args []string) (appPasswordOptions, error) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)

	var opts appPasswordOptions
	fs.StringVar(&opts.email, "email", "", "address of the user the app password belongs to")
	fs.StringVar(&opts.name, "name", "", "label shown in Settings, e.g. \"box-03 JMAP\"")
	fs.StringVar(&opts.writePath, "write", "", "write the secret to this file with mode 600, as well as printing it")

	if err := fs.Parse(args); err != nil {
		return appPasswordOptions{}, err
	}
	opts.email = strings.TrimSpace(opts.email)
	opts.name = strings.TrimSpace(opts.name)
	opts.writePath = strings.TrimSpace(opts.writePath)
	return opts, nil
}

// appPasswordMinter is the two questions the subcommand asks: which user did the
// operator mean, and mint the credential for that row. A test answers both
// without a database.
type appPasswordMinter interface {
	UserByEmail(ctx context.Context, email string) (auth.User, error)
	MintAppPassword(ctx context.Context, userID int32, name string) (auth.AppPassword, string, error)
}

// runAppPassword is the subcommand with the process taken out of it: one secret
// out, one error the caller turns into an exit code. The secret is written to out
// exactly once and appears nowhere else; the file, when asked for, is a second
// copy of the same one string and is created 0600 so a second user on the box
// cannot read it.
func runAppPassword(ctx context.Context, mint appPasswordMinter, opts appPasswordOptions, out io.Writer) error {
	user, err := mint.UserByEmail(ctx, opts.email)
	if errors.Is(err, auth.ErrNoUser) {
		return noSuchAddress{address: opts.email}
	}
	if err != nil {
		return err
	}

	token, secret, err := mint.MintAppPassword(ctx, user.ID, opts.name)
	if err != nil {
		return err
	}

	if opts.writePath != "" {
		if err := writeSecretFile(opts.writePath, secret); err != nil {
			return err
		}
	}

	// One line, the secret, and no label around it: a client config wants the
	// value, and a human copying a line wants nothing else on it.
	if _, err := fmt.Fprintln(out, secret); err != nil {
		return fmt.Errorf("print the app password %q: %w", token.Name, err)
	}
	return nil
}

// writeSecretFile puts the secret in a file only its owner can read. The mode is
// set on creation, and then again after the write: a file that existed before
// with a wider mode keeps it otherwise, and a 644 password file is the whole
// point of the mode argument.
func writeSecretFile(path, secret string) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	if _, err := io.WriteString(file, secret); err != nil {
		_ = file.Close()
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close %s: %w", path, err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return fmt.Errorf("chmod %s: %w", path, err)
	}
	return nil
}
