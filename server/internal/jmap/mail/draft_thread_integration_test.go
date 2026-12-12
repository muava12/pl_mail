//go:build integration

package mail

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/muava12/pl_mail/server/internal/blob"
	"github.com/muava12/pl_mail/server/internal/mailparse"
	"github.com/muava12/pl_mail/server/internal/store"
)

// A reply written in the browser has to leave the way one written in a mail
// client does: In-Reply-To and References on the message another client threads
// by (#91, #97).
//
// The two tests below are the whole way through: the window is seeded over the
// route the Reply button calls, the draft is saved over the route the composer
// posts to, the queue assembles it, and what the transport was handed is parsed
// back with mailparse. A unit test can prove neither half alone, because the
// chain lives in two columns of a row nobody reads until the queue takes it.

// answered inserts the message a reply continues: a stored Message-ID and the
// chain above it, which is what a reply to it has to carry.
func answered(t *testing.T, s *store.Store, accountID, mailboxID int32) int32 {
	t.Helper()
	ctx := context.Background()

	inReply, err := json.Marshal([]string{"root@plmail.test"})
	if err != nil {
		t.Fatalf("marshal in-reply-to: %v", err)
	}
	references, err := json.Marshal([]string{"root@plmail.test"})
	if err != nil {
		t.Fatalf("marshal references: %v", err)
	}

	var id int32
	err = s.DB().QueryRow(ctx, `
		INSERT INTO message (mailbox_id, account_id, imap_uid, message_id, subject, from_address,
		                     from_name, to_addresses, cc_addresses, in_reply_to, thread_references,
		                     body_text, received_at, flags, cancelled, has_attachments,
		                     created_at, updated_at)
		VALUES ($1, $2, 2, 'quarterly-1@plmail.test', 'Quarterly numbers', 'priya@plmail.test',
		        'Priya Raman', '[]'::json, '[]'::json, $3, $4,
		        'Here are the numbers.', '2026-03-04 15:07:00', '[]'::json, false, false,
		        now(), now())
		RETURNING id`, mailboxID, accountID, inReply, references).Scan(&id)
	if err != nil {
		t.Fatalf("insert answered message: %v", err)
	}
	return id
}

// storedThreading reads the two columns as a row holds them, without decoding a
// NULL into an empty chain: "null" and "written as empty" are different answers.
func storedThreading(t *testing.T, s *store.Store, draftID int32) ([]string, []string) {
	t.Helper()

	var inReply, references *string
	if err := s.DB().QueryRow(context.Background(), `
		SELECT in_reply_to::text, thread_references::text FROM message WHERE id = $1`,
		draftID).Scan(&inReply, &references); err != nil {
		t.Fatalf("read threading of draft %d: %v", draftID, err)
	}
	return storedIDs(t, inReply), storedIDs(t, references)
}

// storedIDs decodes one stored column. A NULL is no ids.
func storedIDs(t *testing.T, raw *string) []string {
	t.Helper()
	if raw == nil {
		return nil
	}
	var ids []string
	if err := json.Unmarshal([]byte(*raw), &ids); err != nil {
		t.Fatalf("decode %q: %v", *raw, err)
	}
	return ids
}

// sameIDs compares two chains in order, and says which one it read.
func sameIDs(t *testing.T, what string, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s = %v, want %v", what, got, want)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("%s = %v, want %v", what, got, want)
		}
	}
}

// A reply seeded from a message stores the chain on the draft row, and the queue
// writes both headers from it.
func TestReplyDraftCarriesTheThreadChainToTheTransport(t *testing.T) {
	s, accountID, mailboxID, _ := composeFixture(t)
	parent := answered(t, s, accountID, mailboxID)
	blobs := &blob.Store{Dir: t.TempDir()}
	mux := composeMux(s, accountID, blobs)

	// The window opens the way the Reply button opens it.
	status, seed := request(t, mux, http.MethodPost, "/api/compose/reply",
		map[string]any{"messageId": strconv.Itoa(int(parent)), "mode": "reply"})
	if status != http.StatusOK {
		t.Fatalf("seed the window: status %d: %v", status, seed)
	}
	if seed["messageId"] != strconv.Itoa(int(parent)) {
		t.Fatalf("the seed names %v, want the row it answers (%d)", seed["messageId"], parent)
	}

	marker := fmt.Sprintf("threading-%d", time.Now().UnixNano())
	rawID := createDraft(t, mux, map[string]any{
		"messageId": seed["messageId"],
		"to":        []map[string]string{{"name": "Priya Raman", "email": "priya@plmail.test"}},
		"cc":        []map[string]string{},
		"subject":   seed["subject"],
		"body":      marker,
	})

	draftID, err := strconv.Atoi(rawID)
	if err != nil {
		t.Fatalf("draft id %q: %v", rawID, err)
	}

	inReply, references := storedThreading(t, s, int32(draftID))
	sameIDs(t, "in_reply_to", inReply, []string{"quarterly-1@plmail.test"})
	sameIDs(t, "thread_references", references,
		[]string{"root@plmail.test", "quarterly-1@plmail.test"})

	raw := send(t, s, accountID, rawID, blobs, marker)
	parsed, err := mailparse.Parse([]byte(raw))
	if err != nil {
		t.Fatalf("parse the sent message: %v", err)
	}
	sameIDs(t, "In-Reply-To", parsed.InReplyTo, []string{"quarterly-1@plmail.test"})
	sameIDs(t, "References", parsed.References,
		[]string{"root@plmail.test", "quarterly-1@plmail.test"})
}

// A message written from scratch answers nothing, so neither column is written
// and neither header is sent.
func TestNewDraftCarriesNoThreadChain(t *testing.T) {
	s, accountID, _, _ := composeFixture(t)
	blobs := &blob.Store{Dir: t.TempDir()}
	mux := composeMux(s, accountID, blobs)

	marker := fmt.Sprintf("fresh-%d", time.Now().UnixNano())
	// No messageId at all, which is what the composer posts for a new message.
	rawID := createDraft(t, mux, map[string]any{
		"to":      []map[string]string{{"name": "Priya Raman", "email": "priya@plmail.test"}},
		"cc":      []map[string]string{},
		"subject": "Quarterly numbers",
		"body":    marker,
	})

	draftID, err := strconv.Atoi(rawID)
	if err != nil {
		t.Fatalf("draft id %q: %v", rawID, err)
	}
	inReply, references := storedThreading(t, s, int32(draftID))
	if inReply != nil || references != nil {
		t.Fatalf("in_reply_to = %v and thread_references = %v, want both null",
			inReply, references)
	}

	raw := send(t, s, accountID, rawID, blobs, marker)
	parsed, err := mailparse.Parse([]byte(raw))
	if err != nil {
		t.Fatalf("parse the sent message: %v", err)
	}
	if len(parsed.InReplyTo) != 0 || len(parsed.References) != 0 {
		t.Fatalf("In-Reply-To = %v and References = %v, want neither header",
			parsed.InReplyTo, parsed.References)
	}
}
