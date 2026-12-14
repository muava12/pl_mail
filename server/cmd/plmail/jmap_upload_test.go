package main

import (
	"testing"

	"github.com/muava12/pl_mail/server/internal/auth"
)

// An upload URL names its account, and only an account the credential owns is an
// answer: a stranger's id reads exactly like one that never existed (#174).
func TestUploadAccountOf(t *testing.T) {
	accounts := []auth.Account{{ID: 7, Email: "one@plmail.test"}, {ID: 9, Email: "two@plmail.test"}}

	cases := []struct {
		name string
		path string
		want int32
		ok   bool
	}{
		{"the route's own shape", "/jmap/upload/9/", 9, true},
		{"no trailing slash", "/jmap/upload/9", 9, true},
		{"a trailing segment", "/jmap/upload/7/whatever", 7, true},
		{"an account the caller does not own", "/jmap/upload/11/", 0, false},
		{"no account at all", "/jmap/upload/", 0, false},
		{"not a number", "/jmap/upload/second/", 0, false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := uploadAccountOf(c.path, accounts)
			if ok != c.ok || got != c.want {
				t.Fatalf("uploadAccountOf(%q) = %d, %v; want %d, %v", c.path, got, ok, c.want, c.ok)
			}
		})
	}
}
