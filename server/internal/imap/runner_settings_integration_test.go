//go:build integration

package imap_test

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/muava12/pl_mail/server/internal/auth"
	"github.com/muava12/pl_mail/server/internal/imap"
	"github.com/muava12/pl_mail/server/internal/store"
	"github.com/muava12/pl_mail/server/internal/sync"
)

// hostlessFixture is the account an installation set up before #77 holds: no
// IMAP host, no username, no sealed password, and therefore no import that could
// ever start (#83).
func hostlessFixture(t *testing.T, s *store.Store) fixture {
	t.Helper()
	ctx := context.Background()
	email := fmt.Sprintf("imap-nohost-%d@plmail.test", time.Now().UnixNano())
	f := fixture{email: email}

	if err := s.DB().QueryRow(ctx, `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, 'x', 'No', 'Host', now(), now()) RETURNING id`,
		email).Scan(&f.userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = s.DB().Exec(context.Background(), `DELETE FROM "user" WHERE id = $1`, f.userID)
	})

	if err := s.DB().QueryRow(ctx, `
		INSERT INTO account (username, email, auth_type, imap_host, imap_port, created_at,
		                     updated_at, usr_id, is_primary, graph_delta_links, incoming_protocol)
		VALUES ($1, $1, 'password', NULL, 993, now(), now(), $2, true, '{}'::json, 'imap')
		RETURNING id`, email, f.userID).Scan(&f.account); err != nil {
		t.Fatalf("insert account: %v", err)
	}
	return f
}

// TestSaveStartsOnTheExistingClaim is #83's fourth requirement. An account with no
// host cannot import. Saving the settings through the same call the route makes
// gives it the four values, and the start that follows goes through the ledger and
// the claim the runner already has: it dials once, and a second trigger that
// arrives while the first is running joins that run instead of importing the
// mailbox twice.
func TestSaveStartsOnTheExistingClaim(t *testing.T) {
	s := openStore(t)
	f := hostlessFixture(t, s)
	ctx := context.Background()

	src := sync.NewFakeSource(10)
	src.Delay = 20 * time.Millisecond

	var dials atomic.Int32
	release := make(chan struct{})
	runner := &imap.Runner{
		Store:    s,
		PageSize: 3,
		Dial: func(addr, user, password, mailbox string) (sync.Source, io.Closer, error) {
			dials.Add(1)
			if password != "mail-password" {
				return nil, nil, fmt.Errorf("password not opened from the saved row: %q", password)
			}
			if !strings.HasSuffix(addr, ":993") || !strings.HasPrefix(addr, "mail.example.test:") {
				return nil, nil, fmt.Errorf("dialled %q, want the saved host and port", addr)
			}
			<-release
			return src, io.NopCloser(strings.NewReader("")), nil
		},
	}

	// Before the save the run cannot even dial: that is the state the owner's
	// account was stuck in.
	if err := runner.StartForUser(ctx, f.userID); err != nil {
		t.Fatalf("start without a host: %v", err)
	}
	stuck := waitFor(t, runner, f.userID, f.account, imap.StateFailed)
	if !strings.Contains(stuck.Error, "has no IMAP host") {
		t.Fatalf("error = %q, want the missing-host sentence", stuck.Error)
	}
	if dials.Load() != 0 {
		t.Fatalf("dialled %d times without a host", dials.Load())
	}

	// The screen's save, as PUT /api/accounts/{id} runs it (#93).
	svc := auth.NewService(s)
	if _, err := svc.UpdateAccount(ctx, f.userID, f.account, auth.AccountInput{
		Label: "Test", Email: f.email,
		IMAPHost: "mail.example.test", IMAPPort: 993, IMAPUser: f.email, IMAPPass: "mail-password",
		SMTPHost: "smtp.example.test", SMTPPort: 587,
	}); err != nil {
		t.Fatalf("save the account settings: %v", err)
	}

	// The start the save makes, and a second one that arrives while it runs.
	if err := runner.StartForUser(ctx, f.userID); err != nil {
		t.Fatalf("start after the save: %v", err)
	}
	if err := runner.StartForUser(ctx, f.userID); err != nil {
		t.Fatalf("second start: %v", err)
	}
	if got := dials.Load(); got != 1 {
		t.Fatalf("dial count = %d, want 1: the second start began a second import", got)
	}

	close(release)
	done := waitFor(t, runner, f.userID, f.account, imap.StateDone)
	if done.Stored != 10 {
		t.Fatalf("stored = %d, want 10: two runners imported the same mailbox", done.Stored)
	}
	if done.Account != f.email {
		t.Fatalf("account = %q, want %q", done.Account, f.email)
	}

	ledger, err := s.Ledger(ctx, mailboxOf(t, s, f.account))
	if err != nil {
		t.Fatalf("ledger: %v", err)
	}
	// A closed ledger keeps where the mailbox ended and clears the counters it no
	// longer needs: no floor to resume from, and no total left to draw.
	if ledger.ImportFloorUID != 0 || ledger.LastSeenUID != 10 || ledger.ImportTotal != 0 {
		t.Fatalf("ledger = %+v, want floor 0 (closed), last seen 10, total cleared", ledger)
	}
}
