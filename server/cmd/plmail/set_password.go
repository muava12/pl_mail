package main

import (
	"bufio"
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

// setPassword is the way back into an installation whose password is lost. It
// parses the address, opens the database and prints what the reset did;
// everything it decides lives in runSetPassword.
//
// The password is read from stdin and never from a flag: a flag lands in the
// shell history and in the process list, and a reset that leaks the new password
// hands out the mailbox to whoever reads it. So the shape is a pipe:
//
//	openssl rand -base64 18 | plmail set-password -email owner@example.org
//
// Typing it instead works too, and echoes, because this reads standard input the
// way `cat` does and has no terminal of its own to hide it on.
func setPassword(args []string) {
	email, err := setPasswordFlags("set-password", args)
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		log.Fatalf("set-password: %v", err)
	}
	if email == "" {
		log.Fatal("set-password: pass -email <address>. The new password is read from stdin.")
	}

	ctx := context.Background()
	st, err := store.Open(ctx, "")
	if err != nil {
		log.Fatalf("set-password: %v", err)
	}
	defer st.Close()

	if err := runSetPassword(ctx, auth.NewService(st.DB()), email, os.Stdin, os.Stdout); err != nil {
		log.Fatalf("set-password: %v", err)
	}
}

// setPasswordFlags declares the whole command line of the subcommand: one address,
// and nothing else. The new password is not on it. A flag lands in the shell
// history and in the process list, so an unknown word is refused rather than
// ignored.
func setPasswordFlags(name string, args []string) (string, error) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	email := fs.String("email", "", "address of the user whose password to set")
	if err := fs.Parse(args); err != nil {
		return "", err
	}
	return strings.TrimSpace(*email), nil
}

// runSetPassword is the subcommand with the process taken out of it: one reader
// in, one message out, and an error the caller turns into an exit code. A test
// drives this, so the exit status a wrong address gives is a fact and not a
// reading of the source.
func runSetPassword(ctx context.Context, svc *auth.Service, email string, stdin io.Reader, out io.Writer) error {
	password, err := readPassword(stdin)
	if err != nil {
		return err
	}

	res, err := svc.ResetPassword(ctx, email, password)
	if errors.Is(err, auth.ErrNoUser) {
		return noSuchAddress{address: strings.TrimSpace(email)}
	}
	if err != nil {
		return err
	}

	// The address and the count, and nothing else. The password is not echoed
	// back, and the revoked tokens stay listed in the Settings screen.
	_, err = fmt.Fprintf(out, "%s: %d app passwords revoked\n", res.Email, res.Revoked)
	return err
}

// noSuchAddress is the subcommand's own refusal: the reset's ErrNoUser carrying
// the address that was typed, so the line an operator reads says which one was
// wrong and a caller can still test for the sentinel.
type noSuchAddress struct{ address string }

func (e noSuchAddress) Error() string { return fmt.Sprintf("no user with the address %q", e.address) }

func (e noSuchAddress) Unwrap() error { return auth.ErrNoUser }

// readPassword takes one line from stdin. Only the trailing line break is
// trimmed, so a password may hold spaces. An empty line is refused here rather
// than at the length check, because the common mistake is a pipe that was never
// attached.
func readPassword(r io.Reader) (string, error) {
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read the new password from stdin: %w", err)
	}
	password := strings.TrimRight(line, "\r\n")
	if password == "" {
		return "", errors.New("no password on stdin. Pipe one in: openssl rand -base64 18 | plmail set-password -email <address>")
	}
	return password, nil
}
