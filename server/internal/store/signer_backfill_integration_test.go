//go:build integration

package store

import (
	"context"
	"encoding/hex"
	"strings"
	"testing"
)

// TestTheSignerBackfillSpellsTheStoredBytesAsHex is #214.
//
// The writer now names the signing key in lower case hex, but every row written
// before it kept the fingerprint's own bytes in message.signer, which the UI and
// contact_key.fingerprint cannot compare with anything. The repair has to run on
// the rows that are already there, and it has to be safe to run again: the second
// run rewrites nothing.
//
// The rows are seeded the way the old writer produced them, through the same two
// helpers it used (strings.ToLower over the raw bytes, then sqlText), so the
// fixture holds what an installed database holds. The database is the one
// server/scripts/db-check.sh gives this run, which holds no other message rows.
func TestTheSignerBackfillSpellsTheStoredBytesAsHex(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)

	mailboxID, accountID := fixtureMailboxWithAccount(t, s)

	// A fingerprint's twenty bytes, as the old writer spelled it: Go's lower case
	// over bytes that are not text, then stored through sqlText.
	old := func(raw []byte) string { return sqlText(strings.ToLower(string(raw))) }

	legible := []byte{0x2b, 0x1d, 0x3f, 0x6a, 0x07, 0x3b, 0x0c, 0x1e, 0x3a, 0x1f,
		0x6d, 0x2b, 0x0c, 0x0e, 0x3f, 0x10, 0x7e, 0x2d, 0x33, 0x19}
	// The same with two bytes a text column refuses, which the write replaced
	// with U+FFFD: the fingerprint is gone, and the hex can only spell what is
	// left. Such a row still has to stop showing as garbage.
	broken := []byte{0x9a, 0x1d, 0x3f, 0x6a, 0x07, 0x3b, 0x0c, 0x1e, 0x3a, 0xc3,
		0x6d, 0x2b, 0x0c, 0x0e, 0x3f, 0x10, 0x7e, 0x2d, 0x33, 0x19}
	// A row the current writer made: already the spelling the column wants.
	spelled := "3f4a1d2b0c5e6f708192a3b4c5d6e7f8091a2b3c"

	seed := func(uid int32, value string) int32 {
		var id int32
		err := s.DB().QueryRow(ctx, `
			INSERT INTO message (mailbox_id, account_id, imap_uid, subject, from_address,
			                     received_at, crypto, signature_state, signer,
			                     has_attachments, flags, cancelled, created_at, updated_at)
			VALUES ($1, $2, $3, 'the ledger', 'ada@nordwerk.test', now(),
			        'pgp-signed', 'valid', $4, false, '[]'::json, false, now(), now())
			RETURNING id`, mailboxID, accountID, uid, value).Scan(&id)
		if err != nil {
			t.Fatalf("seed message uid %d: %v", uid, err)
		}
		return id
	}

	want := map[int32]string{}
	for uid, raw := range map[int32][]byte{1: legible, 2: broken} {
		value := old(raw)
		if isLowerHex(value) {
			t.Fatalf("fixture uid %d is already hex: %q", uid, value)
		}
		want[seed(uid, value)] = hex.EncodeToString([]byte(value))
	}
	spelledID := seed(3, spelled)

	changed, err := s.BackfillSignerHex(ctx)
	if err != nil {
		t.Fatalf("backfill: %v", err)
	}
	if changed != int64(len(want)) {
		t.Fatalf("first run changed %d rows, want the %d seeded ones", changed, len(want))
	}

	for id, wantHex := range want {
		if got := signerOf(t, s, id); got != wantHex {
			t.Fatalf("row %d signer = %q, want %q", id, got, wantHex)
		}
	}
	if got := signerOf(t, s, spelledID); got != spelled {
		t.Fatalf("row %d signer = %q, want the hex it already held", spelledID, got)
	}

	again, err := s.BackfillSignerHex(ctx)
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	if again != 0 {
		t.Fatalf("second run changed %d rows, want none", again)
	}
	for id, wantHex := range want {
		if got := signerOf(t, s, id); got != wantHex {
			t.Fatalf("after the second run, row %d signer = %q, want %q", id, got, wantHex)
		}
	}
}

// signerOf reads one row's signer back, so the assertion is about what the
// column holds and not about what the update answered.
func signerOf(t *testing.T, s *Store, id int32) string {
	t.Helper()

	var signer string
	if err := s.DB().QueryRow(context.Background(), `SELECT signer FROM message WHERE id = $1`, id).Scan(&signer); err != nil {
		t.Fatalf("read signer of row %d: %v", id, err)
	}
	return signer
}

// isLowerHex reports whether value is already the spelling a fingerprint has.
func isLowerHex(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}
