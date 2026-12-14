package store

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
)

// fakeRow is one "user" row as the credential read asks for it: the role list as
// text and the password hash, or the error the query answers with.
type fakeRow struct {
	roles string
	hash  string
	err   error
}

func (r fakeRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	roles, ok := dest[0].(*[]byte)
	if !ok {
		return errors.New("expected *[]byte")
	}
	*roles = []byte(r.roles)
	if len(dest) < 2 {
		return nil
	}
	hash, ok := dest[1].(*string)
	if !ok {
		return errors.New("expected *string")
	}
	*hash = r.hash
	return nil
}

// errBoom is a database that failed, for the case that wraps it.
var errBoom = errors.New("boom")

// fakeSource answers one credential row and nothing else.
type fakeSource struct{ row pgx.Row }

func (f fakeSource) QueryRow(context.Context, string, ...any) pgx.Row { return f.row }

// The role list is JSON data an operator edits by hand, so the read parses it
// rather than trusting the column: an unreadable list is not an admin, and it is
// not this request's failure either.
func TestUserCredentialReadsTheRoleList(t *testing.T) {
	cases := []struct {
		name     string
		row      fakeRow
		operator bool
		hash     string
		err      error
	}{
		{name: "an operator", row: fakeRow{roles: `["ROLE_USER","ROLE_ADMIN"]`, hash: "h"}, operator: true, hash: "h"},
		{name: "a person", row: fakeRow{roles: `["ROLE_USER"]`, hash: "h"}, hash: "h"},
		{name: "the role in another case", row: fakeRow{roles: `["role_admin"]`, hash: "h"}, operator: true, hash: "h"},
		{name: "an empty list", row: fakeRow{roles: `[]`, hash: "h"}, hash: "h"},
		// An unreadable list is not an admin, and the hash still travels: the
		// session is judged on it whether or not the roles make sense.
		{name: "a list nobody can read", row: fakeRow{roles: `not json`, hash: "h"}, hash: "h"},
		{name: "no such row", row: fakeRow{err: pgx.ErrNoRows}, err: ErrNoUser},
		{name: "a database that failed", row: fakeRow{err: errBoom}, err: errBoom},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			operator, hash, err := UserCredential(context.Background(), fakeSource{row: tc.row}, 7)
			switch {
			case tc.err == nil && err != nil:
				t.Fatalf("err = %v, want none", err)
			case tc.err != nil && !errors.Is(err, tc.err):
				t.Fatalf("err = %v, want %v", err, tc.err)
			}
			if operator != tc.operator {
				t.Errorf("operator = %v, want %v", operator, tc.operator)
			}
			if hash != tc.hash {
				t.Errorf("hash = %q, want %q", hash, tc.hash)
			}
		})
	}
}
