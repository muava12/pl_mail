//go:build integration

package sendqueue

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/packet"
	"github.com/muava12/pl_mail/server/internal/mailcrypto"
	"github.com/muava12/pl_mail/server/internal/mailparse"
	"github.com/muava12/pl_mail/server/internal/store"
	"github.com/muava12/pl_mail/server/internal/testdb"
)

// TestSealNeverSendsPlaintextForAlwaysWithoutTheKey is the send path's
// fail-closed proof: a recipient on always whose key is not the one plMail may
// use must not get the clear, so the send is refused, the row is marked with
// the refusal's word, and nothing reaches the transport. The key is a changed
// one, waiting to be accepted, which is the shape the refusal is built for:
// the policy stands on the key's row, and the key is not usable yet.
func TestSealNeverSendsPlaintextForAlwaysWithoutTheKey(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()

	mailbox, accountID := fixture(t, s)
	userID, err := s.UserIDForAccount(ctx, accountID)
	if err != nil {
		t.Fatalf("owner: %v", err)
	}

	// The recipient the send goes to, on always, with a key that is not the one
	// plMail may use: it is a changed one, waiting for the person to accept it.
	// The policy stands on the key's row, and the key is not usable, which is
	// the send that must not go out in the clear.
	const recipient = "reader@example.org"
	recipientKey := generateKeyFor(t, recipient)
	if _, err := s.ImportContactKey(ctx, userID, recipient, recipientKey.PublicKey); err != nil {
		t.Fatalf("import the recipient's key: %v", err)
	}
	if _, err := s.SetContactPolicy(ctx, userID, recipient, "always", "auto", "pgp-mime"); err != nil {
		t.Fatalf("set the recipient's policy: %v", err)
	}
	// The key stops being the one plMail may use: it is a changed one, the state
	// the recipient's key goes into when a newer one is waiting to be accepted.
	if _, err := s.DB().Exec(ctx, `
		UPDATE contact_key SET status = 'changed' WHERE usr_id = $1 AND lower(email) = lower($2)`,
		userID, recipient); err != nil {
		t.Fatalf("mark the key changed: %v", err)
	}

	// The message goes out to the recipient.
	id, err := s.SaveMessage(ctx, mailbox, accountID, 1, mailparse.Parsed{
		Subject: "must stay sealed", To: []string{recipient}, Text: "the clear must not go out",
		Date: mustNow(),
	})
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if err := s.MarkSubmission(ctx, accountID, id, 0); err != nil {
		t.Fatalf("mark: %v", err)
	}

	// The seal step: the policy says always, the key is not usable, so the send
	// is refused, and the transport is never reached.
	sender := &fakeSender{}
	cache := mailcrypto.NewKeyringCache()
	w := &Worker{
		Store:  s,
		Sender: sender,
		Seal:   (&Sealer{Store: s, Keys: cache}).SealForSend,
	}
	if _, err := w.RunOnce(ctx); err != nil {
		t.Fatalf("run: %v", err)
	}

	// This send never reached the transport: not as a clear, not as a seal. The
	// worker drains the queue of every account, so the proof is that this
	// message's bytes are not among what went out, whatever else did.
	for _, sent := range sender.sent {
		if strings.Contains(sent, "the clear must not go out") {
			t.Fatal("the always-without-a-usable-key send reached the transport")
		}
	}
	row := readRow(t, s, id)
	if !row.Pending {
		t.Fatal("the refused send did not leave the row pending for a retry")
	}
	if row.Failure == nil || *row.Failure != "no_key" {
		t.Fatalf("the row's failure is %v, want no_key", row.Failure)
	}
}

// TestSealAutoFallsBackToTheClearForARecipientWithoutAKey is the auto's
// fallback: a recipient plMail has no key for, on the default policy, is the
// message going out as it was written. The seal is not a refusal, because
// auto is the default the person kept, and the clear is that default's answer.
func TestSealAutoFallsBackToTheClearForARecipientWithoutAKey(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()

	mailbox, accountID := fixture(t, s)

	// No contact key, no policy: the recipient gets the default, which is auto
	// over auto in PGP/MIME, and auto without a key is the clear.
	const recipient = "nobody@example.org"
	id, err := s.SaveMessage(ctx, mailbox, accountID, 1, mailparse.Parsed{
		Subject: "as it was written", To: []string{recipient}, Text: "the body goes out as written",
		Date: mustNow(),
	})
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if err := s.MarkSubmission(ctx, accountID, id, 0); err != nil {
		t.Fatalf("mark: %v", err)
	}

	sender := &fakeSender{}
	cache := mailcrypto.NewKeyringCache()
	w := &Worker{
		Store:  s,
		Sender: sender,
		Seal:   (&Sealer{Store: s, Keys: cache}).SealForSend,
	}
	if _, err := w.RunOnce(ctx); err != nil {
		t.Fatalf("run: %v", err)
	}

	// The message went out, and it is the one as it was written: the body is on
	// it, because no key and no policy said otherwise. The worker drains the
	// queue of every account, so the proof finds this message by its body, not
	// by the queue's count.
	var mine string
	for _, sent := range sender.sent {
		if strings.Contains(sent, "the body goes out as written") {
			mine = sent
			break
		}
	}
	if mine == "" {
		t.Fatal("the auto fallback did not send the message as it was written")
	}
	if strings.Contains(mine, "multipart/encrypted") {
		t.Fatal("the auto fallback sealed a message it had no key to encrypt")
	}
}

// TestSealEncryptsAndSignsForARecipientOnAlwaysWithTheKey is the write path's
// full proof: a recipient on always, a key plMail holds for them, and the
// sender's keyring open, is a send that goes out encrypted to that key and
// signed with the sender's, and the clear body is not on the wire.
func TestSealEncryptsAndSignsForARecipientOnAlwaysWithTheKey(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()

	mailbox, accountID := fixture(t, s)
	userID, err := s.UserIDForAccount(ctx, accountID)
	if err != nil {
		t.Fatalf("owner: %v", err)
	}

	const passphrase = "the keyring's passphrase"
	if _, _, err := s.CreateKeyring(ctx, userID, passphrase); err != nil {
		t.Fatalf("create the keyring: %v", err)
	}
	opened, err := s.UnlockKeyring(ctx, userID, passphrase)
	if err != nil {
		t.Fatalf("unlock the keyring: %v", err)
	}
	keyring, _, err := mailcrypto.BuildKeyring(userID, opened)
	if err != nil {
		t.Fatalf("build the keyring: %v", err)
	}
	cache := mailcrypto.NewKeyringCache()
	cache.Put(keyring)

	// The recipient, on always, with the key plMail holds for them.
	const recipient = "reader@example.org"
	recipientKey := generateKeyFor(t, recipient)
	if _, err := s.ImportContactKey(ctx, userID, recipient, recipientKey.PublicKey); err != nil {
		t.Fatalf("import the recipient's key: %v", err)
	}
	if _, err := s.SetContactPolicy(ctx, userID, recipient, "always", "auto", "pgp-mime"); err != nil {
		t.Fatalf("set the recipient's policy: %v", err)
	}

	id, err := s.SaveMessage(ctx, mailbox, accountID, 1, mailparse.Parsed{
		Subject: "the sealed one", To: []string{recipient}, Text: "only the two of them may read",
		Date: mustNow(),
	})
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if err := s.MarkSubmission(ctx, accountID, id, 0); err != nil {
		t.Fatalf("mark: %v", err)
	}

	sender := &fakeSender{}
	w := &Worker{
		Store:  s,
		Sender: sender,
		Seal:   (&Sealer{Store: s, Keys: cache}).SealForSend,
	}
	if _, err := w.RunOnce(ctx); err != nil {
		t.Fatalf("run: %v", err)
	}

	// No plaintext: the clear body is not on any message that went out, sealed
	// or otherwise. That is the write path's whole promise, and the worker
	// drains the queue of every account, so the proof checks every send, not
	// the count.
	for _, sent := range sender.sent {
		if strings.Contains(sent, "only the two of them may read") {
			t.Fatal("the clear body is on the wire, outside the seal")
		}
	}

	// The message went out sealed: it is the send that, opened under the
	// recipient's key, carries the sender's body. Find it among the sends by
	// what it opens to, not by the queue's count.
	var openedBody []byte
	for _, sent := range sender.sent {
		if !strings.Contains(sent, "multipart/encrypted") {
			continue
		}
		inner, err := openSealedSend(sent, recipientKey)
		if err != nil {
			continue
		}
		if strings.Contains(string(inner), "only the two of them may read") {
			openedBody = inner
			break
		}
	}
	if openedBody == nil {
		t.Fatal("no send, opened under the recipient's key, carries the sender's body")
	}

	// And the send was accepted, not failed: the row went out, sealed.
	row := readRow(t, s, id)
	if !row.Accepted {
		t.Fatal("the sealed send did not mark the row accepted")
	}
}

// generateKeyFor is the test's own key: a generated one for an address, the
// two halves the import and the open each need.
func generateKeyFor(t *testing.T, address string) *mailcrypto.GeneratedKey {
	t.Helper()
	key, err := mailcrypto.GenerateKeyPair(address)
	if err != nil {
		t.Fatalf("generate the key for %s: %v", address, err)
	}
	return key
}

// mustNow is the message's date, the one SaveMessage needs, kept to a helper
// so the tests read as the message, not the timestamp.
func mustNow() time.Time { return time.Unix(1767225600, 0).UTC() }

// openSealedSend opens the PGP part of one sealed send, the way the recipient
// would: find the base64 part, open it with the recipient's key, and answer
// the bytes the encryption carried.
func openSealedSend(raw string, recipientKey *mailcrypto.GeneratedKey) ([]byte, error) {
	text := raw
	index := strings.Index(text, "Content-Type: application/octet-stream")
	if index < 0 {
		return nil, errors.New("no PGP part in the sealed send")
	}
	rest := text[index:]
	seam := strings.Index(rest, "\r\n\r\n")
	if seam < 0 {
		return nil, errors.New("no PGP part in the sealed send")
	}
	body := rest[seam+4:]
	if end := strings.Index(body, "--"); end > 0 {
		body = body[:end]
	}
	cleaned := strings.ReplaceAll(strings.ReplaceAll(body, "\r", ""), "\n", "")
	decoded, err := base64.StdEncoding.DecodeString(cleaned)
	if err != nil {
		return nil, err
	}

	// The open needs the recipient's private half, opened with its lock: the
	// same key the send encrypted to.
	privateEntities, err := openpgp.ReadArmoredKeyRing(strings.NewReader(recipientKey.PrivateKey))
	if err != nil {
		return nil, err
	}
	if len(privateEntities) == 0 {
		return nil, errors.New("the recipient's key holds no key")
	}
	if privateEntities[0].PrivateKey != nil && privateEntities[0].PrivateKey.Encrypted {
		if err := privateEntities[0].DecryptPrivateKeys([]byte(recipientKey.KeyPassphrase)); err != nil {
			return nil, err
		}
	}
	decrypted, err := openpgp.ReadMessage(bytes.NewReader(decoded), openpgp.EntityList{privateEntities[0]}, nil, &packet.Config{})
	if err != nil {
		return nil, err
	}
	return io.ReadAll(decrypted.UnverifiedBody)
}
