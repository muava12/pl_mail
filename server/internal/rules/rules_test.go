package rules

import (
	"errors"
	"testing"
)

// The three conditions #89 asks for, on the messages they are written for.
func TestConditionMatchesFromSubjectAndAttachment(t *testing.T) {
	msg := Message{
		From:           "Billing <billing@acme.example>",
		FromName:       "Acme Billing",
		Subject:        "Your invoice 4711",
		HasAttachments: true,
	}

	cases := []struct {
		name      string
		condition string
		want      bool
	}{
		{"sender is a substring of the address", `{"from":"billing@acme"}`, true},
		{"sender matches the display name", `{"from":"acme billing"}`, true},
		{"sender is case folded", `{"from":"BILLING@"}`, true},
		{"another sender", `{"from":"someone@else.example"}`, false},
		{"subject is a substring", `{"subject":"invoice"}`, true},
		{"subject is case folded", `{"subject":"YOUR INVOICE"}`, true},
		{"another subject", `{"subject":"receipt"}`, false},
		{"has an attachment", `{"hasAttachment":true}`, true},
		{"has no attachment", `{"hasAttachment":false}`, false},
		{"two conditions both hold", `{"from":"acme","subject":"invoice"}`, true},
		{"one of two conditions fails", `{"from":"acme","subject":"receipt"}`, false},
		{"AND group", `{"operator":"AND","conditions":[{"from":"acme"},{"subject":"invoice"}]}`, true},
		{"AND group with a failing child", `{"operator":"AND","conditions":[{"from":"acme"},{"subject":"receipt"}]}`, false},
		{"OR group", `{"operator":"OR","conditions":[{"from":"nobody"},{"subject":"invoice"}]}`, true},
		{"OR group with nothing matching", `{"operator":"OR","conditions":[{"from":"nobody"},{"subject":"nothing"}]}`, false},
		{"NOT group", `{"operator":"NOT","conditions":[{"from":"nobody"}]}`, true},
	}
	for _, tc := range cases {
		condition, err := ParseConditions([]byte(tc.condition))
		if err != nil {
			t.Fatalf("%s: parse %s: %v", tc.name, tc.condition, err)
		}
		if got := condition.Match(msg); got != tc.want {
			t.Fatalf("%s: match = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A condition says what it compares by its key alone, so a key this port cannot
// evaluate is refused instead of ignored: ignoring it makes the rule broader than
// the person who wrote it.
func TestConditionRefusesWhatItCannotMatch(t *testing.T) {
	for _, raw := range []string{
		`{"to":"me@example.test"}`,
		`{"from":"acme","to":"me@example.test"}`,
		`{"operator":"XOR","conditions":[{"from":"a"}]}`,
		`{"operator":"NOT","conditions":[{"from":"a"},{"subject":"b"}]}`,
		`{"operator":"AND","conditions":[]}`,
		`{}`,
		`not json`,
	} {
		if _, err := ParseConditions([]byte(raw)); !errors.Is(err, ErrBadRule) {
			t.Fatalf("parse %s: err = %v, want ErrBadRule", raw, err)
		}
	}
}

// An empty condition tree matches nothing, so a rule saved with no condition files
// no mail rather than all of it.
func TestEmptyConditionMatchesNothing(t *testing.T) {
	condition, err := ParseConditions(nil)
	if err != nil {
		t.Fatalf("parse empty: %v", err)
	}
	if condition.Match(Message{From: "a@b.example", Subject: "anything"}) {
		t.Fatal("an empty condition matched a message")
	}
}

func TestActionsParsed(t *testing.T) {
	actions, err := ParseActions([]byte(`[
		{"type":"moveToFolder","mailboxId":7},
		{"type":"applyLabel","labelId":3},
		{"type":"markRead"},
		{"type":"trash"}
	]`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(actions) != 4 {
		t.Fatalf("%d actions, want 4", len(actions))
	}
	if actions[0].Type != ActionMoveToFolder || actions[0].MailboxID != 7 {
		t.Fatalf("first action = %+v", actions[0])
	}
	if actions[1].LabelID != 3 || actions[1].Type != ActionApplyLabel {
		t.Fatalf("second action = %+v", actions[1])
	}
	if actions[3].Type != ActionTrash {
		t.Fatalf("fourth action = %+v, want trash", actions[3])
	}

	// A rule the reference wrote files by label. Its id is kept, so the engine can
	// resolve it through the binding instead of losing the action.
	fromReference, err := ParseActions([]byte(`[{"type":"moveToFolder","labelId":9}]`))
	if err != nil {
		t.Fatalf("parse reference action: %v", err)
	}
	if fromReference[0].LabelID != 9 {
		t.Fatalf("label id = %d, want 9", fromReference[0].LabelID)
	}
}

// An action this port cannot carry out, or a rule that carries out nothing, is
// refused: a filter that matches and then does nothing is a silent no-op.
func TestActionsRefused(t *testing.T) {
	for _, raw := range []string{
		`[]`,
		`[{"type":"archive"}]`,
		`[{"type":"moveToFolder"}]`,
		`[{"type":"applyLabel"}]`,
		`not json`,
	} {
		if _, err := ParseActions([]byte(raw)); !errors.Is(err, ErrBadRule) {
			t.Fatalf("parse %s: err = %v, want ErrBadRule", raw, err)
		}
	}
}
