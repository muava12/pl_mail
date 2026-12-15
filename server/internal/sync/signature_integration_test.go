//go:build integration

package sync

import (
	"bytes"
	"context"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"github.com/ProtonMail/go-crypto/openpgp/packet"

	"github.com/muava12/pl_mail/server/internal/store"
	"github.com/muava12/pl_mail/server/internal/testdb"
)

// rawSource hands the importer messages as they arrived, so the test can prove
// a signature survives the real path: Source → Parse → key lookup → Verify →
// SaveMessage.
type rawSource struct {
	raws [][]byte
}

func (s *rawSource) HighestUID(context.Context) (uint32, error) { return uint32(len(s.raws)), nil }
func (s *rawSource) Count(context.Context) (int, error)         { return len(s.raws), nil }
func (s *rawSource) UIDValidity(context.Context) (uint32, error) {
	return 900, nil
}

func (s *rawSource) UIDs(_ context.Context, low, high uint32, limit int) ([]uint32, error) {
	out := make([]uint32, 0, limit)
	for uid := high; uid >= low && uid > 0; uid-- {
		out = append(out, uid)
		if len(out) == limit {
			break
		}
	}

	return out, nil
}

func (s *rawSource) Fetch(_ context.Context, uid uint32) (Fetched, error) {
	if int(uid) > len(s.raws) {
		return Fetched{}, ErrPageFailed
	}

	return Fetched{UID: uid, Raw: s.raws[uid-1]}, nil
}

// signedRawMessage builds a PGP/MIME message, signed or tampered.
func signedRawMessage(t *testing.T, signer *openpgp.Entity, from, body string, tamper bool) []byte {
	t.Helper()

	part := "Content-Type: text/plain; charset=utf-8\r\n\r\n" + body

	var signature bytes.Buffer
	if err := openpgp.ArmoredDetachSign(&signature, signer, strings.NewReader(part), nil); err != nil {
		t.Fatalf("sign: %v", err)
	}

	if tamper {
		part = strings.Replace(part, body, body+" and one more thing", 1)
	}

	return []byte("From: <" + from + ">\r\n" +
		"Subject: ledger\r\n" +
		"Content-Type: multipart/signed; micalg=pgp-sha256;\r\n" +
		" protocol=\"application/pgp-signature\"; boundary=\"sig\"\r\n" +
		"\r\n" +
		"--sig\r\n" +
		part + "\r\n" +
		"--sig\r\n" +
		"Content-Type: application/pgp-signature\r\n" +
		"\r\n" +
		signature.String() + "\r\n" +
		"--sig--\r\n")
}

// TestImportRecordsTheSignatureVerdict is the whole read path against the frozen
// schema: a signed message comes back as valid with the signing key on the row, a
// message changed after signing comes back as invalid, and a plain one keeps the
// NULLs the schema documents.
func TestImportRecordsTheSignatureVerdict(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()

	mailbox := fixtureMailbox(t, s)

	signer, err := openpgp.NewEntity("Ada Nordwerk", "", "ada@nordwerk.test", &packet.Config{Algorithm: packet.PubKeyAlgoEdDSA})
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}

	// The key reaches the row the way the reference's keyring writes it: for the
	// person who owns the account, under the sender's address.
	var userID int32
	if err := s.DB().QueryRow(ctx, `
		SELECT a.usr_id FROM account a JOIN mailbox m ON m.account_id = a.id WHERE m.id = $1`,
		mailbox).Scan(&userID); err != nil {
		t.Fatalf("user of mailbox: %v", err)
	}

	var publicKey bytes.Buffer
	armorWriter, err := armor.Encode(&publicKey, openpgp.PublicKeyType, nil)
	if err != nil {
		t.Fatalf("armor: %v", err)
	}
	if err := signer.Serialize(armorWriter); err != nil {
		t.Fatalf("serialise: %v", err)
	}
	if err := armorWriter.Close(); err != nil {
		t.Fatalf("armor close: %v", err)
	}

	// The fingerprint as every row plMail holds one is spelled: lower case hex.
	// The key's own bytes are not text, and a 0x00 among them turned this row's
	// insert into the encoding error of #191.
	fingerprint := hex.EncodeToString(signer.PrimaryKey.Fingerprint)

	if _, err := s.DB().Exec(ctx, `
		INSERT INTO contact_key (usr_id, email, fingerprint, public_key, origin, status,
		                         pinned, first_seen_at, last_seen_at, created_at, updated_at)
		VALUES ($1, 'ada@nordwerk.test', $2, $3, 'manual', 'current', true, now(), now(), now(), now())`,
		userID, fingerprint, publicKey.String()); err != nil {
		t.Fatalf("insert contact key: %v", err)
	}

	src := &rawSource{raws: [][]byte{
		signedRawMessage(t, signer, "ada@nordwerk.test", "The ledger is attached.", false),
		signedRawMessage(t, signer, "ada@nordwerk.test", "Pay 100 to the ledger.", true),
		[]byte("From: <bo@hafenkran.test>\r\nSubject: plain\r\nContent-Type: text/plain\r\n\r\nNo signature here.\r\n"),
	}}

	im := &Importer{Store: s, Source: src, PageSize: 10}
	if err := im.Run(ctx, mailbox); err != nil {
		t.Fatalf("import: %v", err)
	}

	type verdict struct {
		crypto, state, signer *string
	}
	read := func(uid int) verdict {
		var v verdict
		if err := s.DB().QueryRow(ctx, `
			SELECT crypto, signature_state, signer FROM message
			 WHERE mailbox_id = $1 AND imap_uid = $2`, mailbox, uid).
			Scan(&v.crypto, &v.state, &v.signer); err != nil {
			t.Fatalf("read verdict for uid %d: %v", uid, err)
		}

		return v
	}

	good := read(1)
	if good.crypto == nil || *good.crypto != "pgp_signed" {
		t.Fatalf("uid 1 crypto = %v, want pgp_signed", good.crypto)
	}
	if good.state == nil || *good.state != "valid" {
		t.Fatalf("uid 1 signature_state = %v, want valid", good.state)
	}
	if good.signer == nil || *good.signer != fingerprint {
		t.Fatalf("uid 1 signer = %v, want the key's primary fingerprint", good.signer)
	}

	tampered := read(2)
	if tampered.state == nil || *tampered.state != "invalid" {
		t.Fatalf("uid 2 signature_state = %v, want invalid", tampered.state)
	}

	plain := read(3)
	if plain.crypto != nil || plain.state != nil || plain.signer != nil {
		t.Fatalf("uid 3 = %+v, want every signature column NULL", plain)
	}
}
