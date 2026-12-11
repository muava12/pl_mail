package mail

import (
	"errors"
	"testing"
)

// Email/set keeps three keywords. $draft is the one with no column of its own:
// it lives in flags, and a client that sets it must not be told otherwise.
func TestKeywordOpsAcceptsTheThreeStoredKeywords(t *testing.T) {
	ops, err := keywordOps(map[string]bool{"$seen": true, "$flagged": false, "$draft": true})
	if err != nil {
		t.Fatalf("keywordOps: %v", err)
	}

	want := []keywordOp{
		{name: "$draft", on: true},
		{name: "$flagged", on: false},
		{name: "$seen", on: true},
	}
	if len(ops) != len(want) {
		t.Fatalf("ops = %v, want %v", ops, want)
	}
	for i := range want {
		if ops[i] != want[i] {
			t.Errorf("ops[%d] = %v, want %v", i, ops[i], want[i])
		}
	}
}

// A keyword the port cannot store is refused with invalidProperties, and the
// keywords it shares a patch with are not written either: a half-applied update
// would leave the client believing something it was told had failed.
func TestKeywordOpsRefusesAnUnknownKeyword(t *testing.T) {
	ops, err := keywordOps(map[string]bool{"$seen": true, "$answered": true})

	if ops != nil {
		t.Errorf("ops = %v, want none", ops)
	}
	assertMethodError(t, err, "invalidProperties", "Only $seen, $flagged and $draft can be set, not $answered.")
}

func TestKeywordOpsEmptyPatch(t *testing.T) {
	ops, err := keywordOps(nil)
	if err != nil || ops != nil {
		t.Errorf("keywordOps(nil) = %v, %v, want nil, nil", ops, err)
	}
}

// mailboxIds in an update replaces membership, so one mailbox is the whole
// contract; anything else is a patch the port cannot honour.
func TestMoveTarget(t *testing.T) {
	cases := []struct {
		name       string
		mailboxIDs map[string]bool
		want       int32
		code       string
		message    string
	}{
		{name: "no move at all", mailboxIDs: nil},
		{name: "one target", mailboxIDs: map[string]bool{"2": true}, want: 2},
		{name: "one target among cleared ids", mailboxIDs: map[string]bool{"2": true, "3": false}, want: 2},
		{
			name:       "two targets",
			mailboxIDs: map[string]bool{"2": true, "3": true},
			code:       "invalidProperties",
			message:    "mailboxIds must name exactly one mailbox.",
		},
		{
			name:       "every target cleared",
			mailboxIDs: map[string]bool{"2": false},
			code:       "invalidProperties",
			message:    "mailboxIds must name exactly one mailbox.",
		},
		{
			name:       "an empty object",
			mailboxIDs: map[string]bool{},
			code:       "invalidProperties",
			message:    "mailboxIds must name exactly one mailbox.",
		},
		{
			name:       "an id that is not a number",
			mailboxIDs: map[string]bool{"inbox": true},
			code:       "invalidProperties",
			message:    "mailboxIds is not an id.",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := moveTarget(tc.mailboxIDs)
			if tc.code == "" {
				if err != nil {
					t.Fatalf("moveTarget: %v", err)
				}
				if got != tc.want {
					t.Errorf("target = %d, want %d", got, tc.want)
				}
				return
			}

			if got != 0 {
				t.Errorf("target = %d, want none", got)
			}
			assertMethodError(t, err, tc.code, tc.message)
		})
	}
}

// A notUpdated entry is what the client switches on, so the method error's type
// must survive into it, and an unexpected failure must stay serverFail.
func TestErrorObjectKeepsTheMethodErrorType(t *testing.T) {
	refused := errorObject(&MethodError{Type: "invalidProperties", Description: "no"})
	if refused["type"] != "invalidProperties" || refused["description"] != "no" {
		t.Errorf("errorObject = %v", refused)
	}

	broken := errorObject(unexpected("Email/set", errors.New("pq: relation does not exist")))
	if broken["type"] != CodeServerFail {
		t.Errorf("type = %v, want %s", broken["type"], CodeServerFail)
	}
	if broken["description"] == "pq: relation does not exist" {
		t.Errorf("driver text reached the client: %v", broken["description"])
	}
}
