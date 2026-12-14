//go:build integration

package store

import (
	"context"
	"testing"
	"time"

	"github.com/muava12/pl_mail/server/internal/mailparse"
)

// The operator reads live here now (#173), so they are proved here: the role and
// hash a session is judged against, and the depth and head of the send queue.
// internal/admin's own integration test proves the route above them.

// fixtureUser is one "user" row carrying the given role list.
func fixtureUser(t *testing.T, s *Store, roles string) int32 {
	t.Helper()
	var userID int32
	if err := s.pool.QueryRow(context.Background(), `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, $2::json, 'hashed', 'Operator', 'Test', now(), now())
		RETURNING id`, fixtureEmail("admin-store"), roles).Scan(&userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	cleanupUser(t, s, userID)
	return userID
}

func TestUserCredentialAnswersTheOperatorQuestion(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()

	operator := fixtureUser(t, s, `["ROLE_USER","ROLE_ADMIN"]`)
	plain := fixtureUser(t, s, `["ROLE_USER"]`)

	isOperator, hash, err := s.UserCredential(ctx, operator)
	if err != nil {
		t.Fatalf("UserCredential: %v", err)
	}
	if !isOperator || hash != "hashed" {
		t.Errorf("operator = %v, hash = %q; want true and the stored hash", isOperator, hash)
	}

	isOperator, hash, err = s.UserCredential(ctx, plain)
	if err != nil {
		t.Fatalf("UserCredential for a person: %v", err)
	}
	if isOperator {
		t.Error("a user without ROLE_ADMIN was read as an operator")
	}
	if hash != "hashed" {
		t.Errorf("hash = %q, want the stored hash: the session is judged on it either way", hash)
	}

	// A row that is gone is no session, and so is one that was deleted.
	if _, _, err := s.UserCredential(ctx, 0); err != ErrNoUser {
		t.Errorf("unknown user = %v, want ErrNoUser", err)
	}
	if _, err := s.pool.Exec(ctx, `UPDATE "user" SET deleted_at = now() WHERE id = $1`, operator); err != nil {
		t.Fatalf("delete the operator: %v", err)
	}
	if _, _, err := s.UserCredential(ctx, operator); err != ErrNoUser {
		t.Errorf("a deleted user = %v, want ErrNoUser", err)
	}
}

func TestLoadQueueCountsTheRowsTheWorkerWouldTake(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	mailboxID, accountID := fixtureMailboxWithAccount(t, s)

	before, err := s.LoadQueue(ctx, 10)
	if err != nil {
		t.Fatalf("LoadQueue: %v", err)
	}

	// queueRow writes one send request that is due now, tagged with this test's
	// namespace so a shared database's other rows do not confuse the count.
	queueRow := func(uid uint32, subject, failure string) int32 {
		t.Helper()
		id, err := s.SaveMessage(ctx, mailboxID, accountID, uid, mailparse.Parsed{
			Subject: subject, To: []string{"you@example.test"}, Text: "body", Date: time.Now(),
		})
		if err != nil {
			t.Fatalf("save %q: %v", subject, err)
		}
		if err := s.MarkSubmission(ctx, accountID, id, 0); err != nil {
			t.Fatalf("mark submission %q: %v", subject, err)
		}
		if failure != "" {
			if err := s.MarkSubmissionFailed(ctx, id, failure); err != nil {
				t.Fatalf("mark failed %q: %v", subject, err)
			}
		}
		return id
	}

	failed := queueRow(1, "Store queue -- failed", "no_server")
	waiting := queueRow(2, "Store queue -- waiting", "")
	// A cancelled request is not in the queue: the worker must never take it.
	cancelled := queueRow(3, "Store queue -- cancelled", "")
	if err := s.CancelSubmission(ctx, accountID, cancelled); err != nil {
		t.Fatalf("cancel: %v", err)
	}

	after, err := s.LoadQueue(ctx, 500)
	if err != nil {
		t.Fatalf("LoadQueue after: %v", err)
	}
	if got, want := after.Pending, before.Pending+2; got != want {
		t.Fatalf("pending %d, want %d (the cancelled row must not count)", got, want)
	}
	if got, want := after.Failed, before.Failed+1; got != want {
		t.Fatalf("failed %d, want %d", got, want)
	}
	if after.OldestPendingSeconds < before.OldestPendingSeconds {
		t.Fatalf("oldest age fell from %d to %d", before.OldestPendingSeconds, after.OldestPendingSeconds)
	}

	// Both rows are listed, and the failure code travels with its row.
	listed := map[int32]QueueRow{}
	for _, row := range after.Rows {
		listed[row.MessageID] = row
	}
	for _, id := range []int32{failed, waiting} {
		if _, ok := listed[id]; !ok {
			t.Fatalf("row %d is not in the head of the queue: %+v", id, after.Rows)
		}
	}
	if listed[failed].SendFailure != "no_server" {
		t.Errorf("row %+v, want the stored code", listed[failed])
	}
	if listed[failed].DueAt == "" || listed[failed].Account == "" {
		t.Errorf("row %+v, want the account and the due time as text", listed[failed])
	}
	// The limit is the caller's: the head of the queue, never the whole table.
	head, err := s.LoadQueue(ctx, 1)
	if err != nil {
		t.Fatalf("LoadQueue with a limit of one: %v", err)
	}
	if len(head.Rows) != 1 {
		t.Fatalf("%d rows, want 1", len(head.Rows))
	}
	if head.Pending != after.Pending {
		t.Errorf("the counts changed with the page: %d then %d", after.Pending, head.Pending)
	}
}
