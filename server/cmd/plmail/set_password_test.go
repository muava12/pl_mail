package main

import (
	"errors"
	"flag"
	"strings"
	"testing"
)

// The password never arrives as a flag. That is not a matter of taste: a flag is
// in the shell history and in the process list, and a reset that leaks the new
// password hands out the mailbox. This pins the command line down to one address.
func TestSetPasswordTakesNoPasswordFlag(t *testing.T) {
	if _, err := setPasswordFlags("set-password", []string{"-email", "owner@plmail.test", "-password", "hunter2"}); err == nil {
		t.Fatal("a -password flag was accepted; the password must come from stdin")
	}

	email, err := setPasswordFlags("set-password", []string{"-email", "  owner@plmail.test  "})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if email != "owner@plmail.test" {
		t.Fatalf("email = %q, want the trimmed address", email)
	}

	// -h is the help request, which the caller answers by returning quietly.
	if _, err := setPasswordFlags("set-password", []string{"-h"}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("-h = %v, want flag.ErrHelp", err)
	}
}

// readPassword takes one line and trims only the line break: a password may hold
// spaces, and a piped one carries the newline `echo` added.
func TestReadPasswordKeepsThePasswordAndDropsTheLineBreak(t *testing.T) {
	for _, tc := range []struct {
		name  string
		in    string
		want  string
		fails bool
	}{
		{name: "piped with a newline", in: "correct horse battery\n", want: "correct horse battery"},
		{name: "carriage return and newline", in: "correct horse battery\r\n", want: "correct horse battery"},
		{name: "no trailing newline", in: "correct horse battery", want: "correct horse battery"},
		{name: "spaces are kept", in: "  two leading, one trailing \n", want: "  two leading, one trailing "},
		{name: "empty", in: "", fails: true},
		{name: "only a newline", in: "\n", fails: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := readPassword(strings.NewReader(tc.in))
			if tc.fails {
				if err == nil || !strings.Contains(err.Error(), "no password on stdin") {
					t.Fatalf("readPassword = %q, %v; want the no-password refusal", got, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("readPassword: %v", err)
			}
			if got != tc.want {
				t.Fatalf("readPassword = %q, want %q", got, tc.want)
			}
		})
	}
}
