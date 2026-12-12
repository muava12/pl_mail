package mail

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/muava12/pl_mail/server/internal/store"
)

// Mailbox/set reads two arguments that are not free text: the name a folder is
// created or renamed to, and the parent it belongs inside. Both are read before
// the store is called, so a broken request never reaches a write.

func TestMailboxCreateOfReadsNameAndParent(t *testing.T) {
	name, parent, err := mailboxCreateOf(json.RawMessage(`{"name":"Invoices","parentId":"7"}`))
	if err != nil {
		t.Fatalf("mailboxCreateOf: %v", err)
	}
	if name != "Invoices" || parent != 7 {
		t.Errorf("name=%q parent=%d, want Invoices and 7", name, parent)
	}
}

func TestMailboxCreateOfAtTheTopOfTheTree(t *testing.T) {
	for _, raw := range []string{`{"name":"Work"}`, `{"name":"Work","parentId":null}`} {
		name, parent, err := mailboxCreateOf(json.RawMessage(raw))
		if err != nil {
			t.Fatalf("mailboxCreateOf(%s): %v", raw, err)
		}
		if name != "Work" || parent != 0 {
			t.Errorf("%s: name=%q parent=%d, want Work and 0", raw, name, parent)
		}
	}
}

func TestMailboxCreateOfRefusesWhatItCannotUse(t *testing.T) {
	cases := []struct{ name, raw, message string }{
		{"no name", `{"name":"  "}`, "A folder needs a name."},
		{"not an object", `"Work"`, "Each create must be an object."},
		{"parent is not an id", `{"name":"Work","parentId":"top"}`, "parentId is not an id."},
	}
	for _, c := range cases {
		_, _, err := mailboxCreateOf(json.RawMessage(c.raw))
		var methodErr *MethodError
		if !errors.As(err, &methodErr) || methodErr.Type != "invalidProperties" {
			t.Errorf("%s: err = %v, want invalidProperties", c.name, err)
			continue
		}
		if methodErr.Description != c.message {
			t.Errorf("%s: description = %q, want %q", c.name, methodErr.Description, c.message)
		}
	}
}

// An update can only write the name. Moving a folder under another parent is a
// path rewrite nobody has asked for, and it is refused rather than applied in
// half.
func TestMailboxRenameOfReadsTheName(t *testing.T) {
	name, err := mailboxRenameOf(json.RawMessage(`{"name":"Job"}`))
	if err != nil || name != "Job" {
		t.Fatalf("mailboxRenameOf = %q, %v, want Job", name, err)
	}

	if _, err := mailboxRenameOf(json.RawMessage(`{"name":"Job","parentId":"3"}`)); err == nil {
		t.Error("an update that moves a folder was accepted")
	}
	if _, err := mailboxRenameOf(json.RawMessage(`{}`)); err == nil {
		t.Error("an update without a name was accepted")
	}
}

// Every store refusal is a state the client can see, so each one keeps its type
// on the wire instead of becoming a serverFail.
func TestMailboxSetErrorKeepsTheRefusalType(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{store.ErrMailboxNotFound, "notFound"},
		{store.ErrMailboxRole, "forbidden"},
		{store.ErrMailboxHasEmail, "mailboxHasEmail"},
		{store.ErrMailboxHasChild, "mailboxHasChild"},
		{store.ErrMailboxName, "invalidProperties"},
		{store.ErrMailboxParent, "invalidProperties"},
		{errors.New("connection reset"), CodeServerFail},
	}
	for _, c := range cases {
		body := mailboxSetError(c.err)
		if body["type"] != c.want {
			t.Errorf("mailboxSetError(%v) type = %v, want %s", c.err, body["type"], c.want)
		}
		// notFound is the one type that needs no sentence: the id says it.
		if c.want != "notFound" {
			if description, _ := body["description"].(string); description == "" {
				t.Errorf("mailboxSetError(%v) carries no description", c.err)
			}
		}
	}
}

// The tree is the paths. parentPathOf cuts one segment off, and mailboxParents
// turns that into the parentId a Mailbox/get row carries.
func TestParentPathOf(t *testing.T) {
	cases := []struct{ path, delimiter, want string }{
		{"Work/Invoices", "/", "Work"},
		{"Work/Invoices/2026", "/", "Work/Invoices"},
		{"Work", "/", ""},
		{"Work.Invoices", ".", "Work"},
		{"", "/", ""},
		{"/leading", "/", ""},
	}
	for _, c := range cases {
		if got := parentPathOf(c.path, c.delimiter); got != c.want {
			t.Errorf("parentPathOf(%q, %q) = %q, want %q", c.path, c.delimiter, got, c.want)
		}
	}
}

func TestMailboxParentsReadsTheTreeFromPaths(t *testing.T) {
	boxes := []store.MailboxRow{
		{ID: 1, Name: "INBOX", Path: "INBOX"},
		{ID: 2, Name: "Work", Path: "Work"},
		{ID: 3, Name: "Invoices", Path: "Work/Invoices"},
		{ID: 4, Name: "2026", Path: "Work/Invoices/2026"},
		{ID: 5, Name: "Dot", Path: "Dot.Child", Delimiter: "."},
	}
	parents := mailboxParents(boxes)

	want := map[int32]int32{3: 2, 4: 3}
	for id, parent := range want {
		if parents[id] != parent {
			t.Errorf("parents[%d] = %d, want %d", id, parents[id], parent)
		}
	}
	for _, id := range []int32{1, 2, 5} {
		if parent, ok := parents[id]; ok {
			t.Errorf("parents[%d] = %d, want no parent", id, parent)
		}
	}
}
