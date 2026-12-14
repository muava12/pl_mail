package mail

import (
	"encoding/json"
	"testing"

	jmap "git.sr.ht/~rockorager/go-jmap"
	jmapserver "github.com/yno9/go-jmapserver"
)

// The seven standard methods this port used to leave unregistered. An
// unregistered method answered an empty serverFail, which tells a client nothing
// and tells its user less: it cannot skip the method, retry it, or fall back.
//
// Registering one means Handle routes it. These tests prove the routing without
// a database by naming an account the handler does not serve: every one of the
// seven resolves the account before it does anything else, so a routed method
// answers accountNotFound and an unrouted one answers unknownMethod.

func routedHandler() *Handler {
	return &Handler{AccountList: []jmapserver.Account{{ID: jmap.ID("1"), Name: "routed@plmail.test"}}}
}

func TestTheSevenStandardMethodsAreRouted(t *testing.T) {
	methods := []string{
		"Mailbox/query", "Mailbox/changes", "Email/queryChanges", "Email/copy",
		"Thread/changes", "EmailSubmission/query", "Identity/changes",
	}

	for _, method := range methods {
		t.Run(method, func(t *testing.T) {
			_, err := routedHandler().Handle(method, json.RawMessage(`{"accountId":"9"}`))
			assertMethodError(t, err, CodeAccountNotFound, "")
		})
	}
}

// Email/copy is registered and refused with a type a client can act on, and a
// sentence naming the method that does the job.
func TestEmailCopyIsRefusedByType(t *testing.T) {
	_, err := routedHandler().Handle("Email/copy", json.RawMessage(`{"accountId":"1"}`))
	assertMethodError(t, err, "unsupportedMethod",
		"Email/copy is not supported by this server; upload the message and call Email/import.")
}

// Email/queryChanges answers the RFC 8620 error for a delta the server cannot
// compute, because Email/query already says canCalculateChanges is false.
func TestEmailQueryChangesCannotCalculateChanges(t *testing.T) {
	_, err := routedHandler().Handle("Email/queryChanges", json.RawMessage(`{"accountId":"1"}`))
	assertMethodError(t, err, "cannotCalculateChanges",
		"This server cannot calculate changes for a query; re-run Email/query.")
}

// The window and filter arguments of the methods this port answers itself are
// read before anything is fetched, so a refusal costs no query. That is also
// what lets these cases run without a database: the handler holds no store and
// the call stops at the argument it cannot use.
func TestQueryMethodsRefuseBadArguments(t *testing.T) {
	cases := []struct {
		name    string
		method  string
		args    string
		code    string
		message string
	}{
		{
			name:    "a negative position",
			method:  "Mailbox/query",
			args:    `{"accountId":"1","position":-1}`,
			code:    CodeInvalidArguments,
			message: `"position" must be a non-negative integer.`,
		},
		{
			name:    "a fractional limit",
			method:  "Mailbox/query",
			args:    `{"accountId":"1","limit":1.5}`,
			code:    CodeInvalidArguments,
			message: `"limit" must be a non-negative integer or null.`,
		},
		{
			name:    "a calculateTotal that is not a boolean",
			method:  "Mailbox/query",
			args:    `{"accountId":"1","calculateTotal":"yes"}`,
			code:    CodeInvalidArguments,
			message: `"calculateTotal" must be a boolean.`,
		},
		{
			name:    "an anchor, which this server never pages by",
			method:  "Mailbox/query",
			args:    `{"accountId":"1","anchor":"12"}`,
			code:    CodeUnsupportedFilter,
			message: `Anchor-based paging is not supported; use "position".`,
		},
		{
			name:    "a mailbox condition this port cannot answer",
			method:  "Mailbox/query",
			args:    `{"accountId":"1","filter":{"parentId":"1"}}`,
			code:    CodeUnsupportedFilter,
			message: `Filter condition "parentId" is not supported.`,
		},
		{
			name:    "a mailbox filter that is not an object",
			method:  "Mailbox/query",
			args:    `{"accountId":"1","filter":["trash"]}`,
			code:    CodeInvalidArguments,
			message: `"filter" must be an object or null.`,
		},
		{
			name:    "an empty role",
			method:  "Mailbox/query",
			args:    `{"accountId":"1","filter":{"role":""}}`,
			code:    CodeInvalidArguments,
			message: `"role" must be a non-empty string.`,
		},
		{
			name:    "a mailbox sort property this port cannot order by",
			method:  "Mailbox/query",
			args:    `{"accountId":"1","sort":[{"property":"role"}]}`,
			code:    CodeUnsupportedSort,
			message: `Cannot sort on "role".`,
		},
		{
			name:    "a comparator without a property",
			method:  "Mailbox/query",
			args:    `{"accountId":"1","sort":[{"isAscending":true}]}`,
			code:    CodeInvalidArguments,
			message: `A Comparator requires a string "property".`,
		},
		{
			name:    "a sort that is not an array",
			method:  "Mailbox/query",
			args:    `{"accountId":"1","sort":{"property":"name"}}`,
			code:    CodeInvalidArguments,
			message: `"sort" must be an array or null.`,
		},
		{
			name:    "an isAscending that is not a boolean",
			method:  "Mailbox/query",
			args:    `{"accountId":"1","sort":[{"property":"name","isAscending":"yes"}]}`,
			code:    CodeInvalidArguments,
			message: `"isAscending" must be a boolean.`,
		},
		{
			name:    "a submission condition this port cannot answer",
			method:  "EmailSubmission/query",
			args:    `{"accountId":"1","filter":{"undoStatus":"pending"}}`,
			code:    CodeUnsupportedFilter,
			message: `Filter condition "undoStatus" is not supported.`,
		},
		{
			name:    "a submission sort this port cannot honour",
			method:  "EmailSubmission/query",
			args:    `{"accountId":"1","sort":[{"property":"sendAt"}]}`,
			code:    CodeUnsupportedSort,
			message: "EmailSubmission/query answers newest first and cannot sort otherwise.",
		},
		{
			name:    "a submission filter that is not an object",
			method:  "EmailSubmission/query",
			args:    `{"accountId":"1","filter":"pending"}`,
			code:    CodeInvalidArguments,
			message: `"filter" must be an object or null.`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := routedHandler().Handle(tc.method, json.RawMessage(tc.args))
			assertMethodError(t, err, tc.code, tc.message)
		})
	}
}
