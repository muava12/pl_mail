//go:build integration

package store

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/muava12/pl_mail/server/internal/mailparse"
)

// Email/query with the filters a client lists a folder with, against real rows.
// The unit tests pin the SQL; this file proves the SQL matches the rows, which
// is the half a wrong join or a wrong column fails.

// filterFixture is three messages on one account: one seen, one filed into
// Archive, one starred, with distinct senders, subjects, bodies, sizes and
// dates. It answers the ids in arrival order.
type filterFixture struct {
	ids       map[string]int32 // "invoice", "lunch", "planning"
	inboxID   int32
	archiveID int32
	accountID int32
	store     *Store
	ctx       context.Context
}

func newFilterFixture(t *testing.T) *filterFixture {
	t.Helper()
	ctx := context.Background()
	s := openTestStore(t)
	inbox, accountID := fixtureMailboxWithAccount(t, s)

	archive, err := s.CreateMailbox(ctx, accountID, "Archive", 0)
	if err != nil {
		t.Fatalf("create archive: %v", err)
	}

	seed := []struct {
		name    string
		uid     uint32
		from    string
		fromNam string
		to      []string
		subject string
		text    string
		size    int
		date    time.Time
	}{
		{
			name: "invoice", uid: 1, from: "alice@example.com", fromNam: "Alice Smith",
			to: []string{"bob@plmail.test"}, subject: "Quarterly numbers",
			text: "the quarterly numbers are attached", size: 5000,
			date: time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC),
		},
		{
			name: "lunch", uid: 2, from: "carol@sample.org", fromNam: "Carol Diaz",
			to: []string{"bob@plmail.test"}, subject: "Lunch on Friday",
			text: "shall we do lunch on friday", size: 2000,
			date: time.Date(2026, 10, 2, 9, 0, 0, 0, time.UTC),
		},
		{
			name: "planning", uid: 3, from: "dave@example.net", fromNam: "Dave Moore",
			to: []string{"erin@sample.org"}, subject: "Quarterly planning",
			text: "planning for the next quarter", size: 3000,
			date: time.Date(2026, 10, 3, 9, 0, 0, 0, time.UTC),
		},
	}

	ids := make(map[string]int32, len(seed))
	for _, m := range seed {
		id, err := s.SaveMessage(ctx, inbox, accountID, m.uid, mailparse.Parsed{
			MessageID:   m.name + "@filter.test",
			Subject:     m.subject,
			FromAddress: m.from,
			FromName:    m.fromNam,
			To:          m.to,
			Text:        m.text,
			Size:        m.size,
			Date:        m.date,
		})
		if err != nil {
			t.Fatalf("seed %s: %v", m.name, err)
		}
		ids[m.name] = id
	}

	// One message filed away, one seen, one starred: the three states the
	// conditions below ask about.
	if _, err := s.MoveMessage(ctx, accountID, ids["lunch"], archive); err != nil {
		t.Fatalf("move lunch to archive: %v", err)
	}
	if _, err := s.SetSeen(ctx, accountID, ids["invoice"], true); err != nil {
		t.Fatalf("mark invoice seen: %v", err)
	}
	if err := s.SetStarred(ctx, accountID, ids["planning"], true); err != nil {
		t.Fatalf("star planning: %v", err)
	}

	return &filterFixture{ids: ids, inboxID: inbox, archiveID: archive, accountID: accountID, store: s, ctx: ctx}
}

// query runs one filter and answers the ids it matched, newest received first.
func (f *filterFixture) query(t *testing.T, filter string) []string {
	t.Helper()

	result, err := f.store.QueryMessages(f.ctx, f.accountID, MessageQueryArgs{
		Filter:     json.RawMessage(filter),
		Limit:      10,
		CountTotal: true,
	})
	if err != nil {
		t.Fatalf("query %s: %v", filter, err)
	}
	if result.Total == nil || *result.Total != len(result.IDs) {
		t.Fatalf("query %s: total %v does not match %d ids", filter, result.Total, len(result.IDs))
	}
	return result.IDs
}

func TestQueryMessagesFiltersAgainstPostgres(t *testing.T) {
	f := newFilterFixture(t)

	cases := []struct {
		name   string
		filter string
		want   []string
	}{
		{
			name:   "the folder a message was filed into",
			filter: `{"inMailbox":"` + itoa(f.archiveID) + `"}`,
			want:   []string{itoa(f.ids["lunch"])},
		},
		{
			name:   "the folder a message left is no longer a match",
			filter: `{"inMailbox":"` + itoa(f.inboxID) + `"}`,
			want:   []string{itoa(f.ids["planning"]), itoa(f.ids["invoice"])},
		},
		{
			name:   "a keyword with a column of its own",
			filter: `{"hasKeyword":"$seen"}`,
			want:   []string{itoa(f.ids["invoice"])},
		},
		{
			name:   "a keyword in the IMAP mirror",
			filter: `{"hasKeyword":"$flagged"}`,
			want:   []string{itoa(f.ids["planning"])},
		},
		{
			name:   "a keyword no message carries",
			filter: `{"hasKeyword":"$draft"}`,
			want:   []string{},
		},
		{
			name:   "before a date",
			filter: `{"before":"2026-10-02T00:00:00Z"}`,
			want:   []string{itoa(f.ids["invoice"])},
		},
		{
			name:   "after a date, inclusive",
			filter: `{"after":"2026-10-02T00:00:00Z"}`,
			want:   []string{itoa(f.ids["planning"]), itoa(f.ids["lunch"])},
		},
		{
			name:   "part of the sender's address",
			filter: `{"from":"alice@example"}`,
			want:   []string{itoa(f.ids["invoice"])},
		},
		{
			name:   "part of the sender's name, in any case",
			filter: `{"from":"diaz"}`,
			want:   []string{itoa(f.ids["lunch"])},
		},
		{
			name:   "part of a recipient",
			filter: `{"to":"sample.org"}`,
			want:   []string{itoa(f.ids["planning"])},
		},
		{
			name:   "part of a subject",
			filter: `{"subject":"quarterly"}`,
			want:   []string{itoa(f.ids["planning"]), itoa(f.ids["invoice"])},
		},
		{
			name:   "part of a body",
			filter: `{"body":"friday"}`,
			want:   []string{itoa(f.ids["lunch"])},
		},
		{
			name:   "a minimum size",
			filter: `{"minSize":4000}`,
			want:   []string{itoa(f.ids["invoice"])},
		},
		{
			name:   "a filter with two conditions is ANDed",
			filter: `{"inMailbox":"` + itoa(f.inboxID) + `","hasKeyword":"$seen"}`,
			want:   []string{itoa(f.ids["invoice"])},
		},
		{
			name: "an OR group over two folders",
			filter: `{"operator":"OR","conditions":[{"inMailbox":"` + itoa(f.inboxID) +
				`"},{"inMailbox":"` + itoa(f.archiveID) + `"}]}`,
			want: []string{itoa(f.ids["planning"]), itoa(f.ids["lunch"]), itoa(f.ids["invoice"])},
		},
		{
			name:   "a NOT group excludes the trash a message was moved to",
			filter: `{"operator":"NOT","conditions":[{"inMailbox":"` + itoa(f.archiveID) + `"}]}`,
			want:   []string{itoa(f.ids["planning"]), itoa(f.ids["invoice"])},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := f.query(t, tc.filter)
			if len(got) != len(tc.want) {
				t.Fatalf("ids = %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("ids = %v, want %v", got, tc.want)
				}
			}
		})
	}
}

// A condition this port cannot honour is refused before any SQL runs, so the
// client is told which condition failed instead of receiving too many rows.
func TestQueryMessagesRefusesAnUnsupportedConditionAgainstPostgres(t *testing.T) {
	f := newFilterFixture(t)

	_, err := f.store.QueryMessages(f.ctx, f.accountID, MessageQueryArgs{
		Filter: json.RawMessage(`{"filename":"invoice.pdf"}`),
		Limit:  10,
	})
	if err == nil {
		t.Fatal("the query accepted an unsupported condition")
	}

	var queryErr *QueryError
	if !errors.As(err, &queryErr) {
		t.Fatalf("error %v is not a *QueryError", err)
	}
	if queryErr.Code != CodeUnsupportedFilter {
		t.Errorf("code = %q, want %q", queryErr.Code, CodeUnsupportedFilter)
	}
}
