package mailparse

import (
	"strings"
	"testing"
)

// A signed message, as it arrives: the first part is what was signed, headers
// and all, and the second is the armor that signs it.
const signedRaw = "From: Ada <ada@nordwerk.test>\r\n" +
	"Subject: Ledger\r\n" +
	"Content-Type: multipart/signed; micalg=pgp-sha256;\r\n" +
	" protocol=\"application/pgp-signature\"; boundary=\"sig-1\"\r\n" +
	"\r\n" +
	"--sig-1\r\n" +
	"Content-Type: text/plain; charset=utf-8\r\n" +
	"\r\n" +
	"The ledger is attached.\r\n" +
	"--sig-1\r\n" +
	"Content-Type: application/pgp-signature; name=\"signature.asc\"\r\n" +
	"\r\n" +
	"-----BEGIN PGP SIGNATURE-----\r\n" +
	"\r\n" +
	"AAAA\r\n" +
	"-----END PGP SIGNATURE-----\r\n" +
	"\r\n" +
	"--sig-1--\r\n"

// The part the signature covers: its own headers, its body, and not the line
// break the boundary takes with it.
const signedPart = "Content-Type: text/plain; charset=utf-8\r\n" +
	"\r\n" +
	"The ledger is attached."

func TestParseReadsAPGPMimeSignature(t *testing.T) {
	parsed, err := Parse([]byte(signedRaw))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	if parsed.Crypto != CryptoPGPSigned {
		t.Fatalf("crypto = %q, want %q", parsed.Crypto, CryptoPGPSigned)
	}
	if parsed.Signature == nil {
		t.Fatal("no signature was kept")
	}
	if got := string(parsed.Signature.Signed); got != signedPart {
		t.Fatalf("signed bytes:\n%q\nwant:\n%q", got, signedPart)
	}
	if !strings.HasPrefix(string(parsed.Signature.Detached), "-----BEGIN PGP SIGNATURE-----") {
		t.Fatalf("detached signature is not the armor: %q", parsed.Signature.Detached)
	}
	if parsed.Text == "" || !strings.Contains(parsed.Text, "The ledger is attached") {
		t.Fatalf("the body was lost: %q", parsed.Text)
	}
	if len(parsed.Parts) != 0 {
		t.Fatalf("the signature was offered as an attachment: %+v", parsed.Parts)
	}
}

func TestParseReadsAClearsignedBody(t *testing.T) {
	raw := "From: Ada <ada@nordwerk.test>\r\n" +
		"Subject: Note\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n" +
		"\r\n" +
		"-----BEGIN PGP SIGNED MESSAGE-----\r\n" +
		"Hash: SHA256\r\n" +
		"\r\n" +
		"Signed off on the pallet.\r\n" +
		"-----BEGIN PGP SIGNATURE-----\r\n" +
		"\r\n" +
		"AAAA\r\n" +
		"-----END PGP SIGNATURE-----\r\n"

	parsed, err := Parse([]byte(raw))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	if parsed.Crypto != CryptoPGPInlineSigned {
		t.Fatalf("crypto = %q, want %q", parsed.Crypto, CryptoPGPInlineSigned)
	}
	if parsed.Signature == nil || !strings.Contains(string(parsed.Signature.Signed), "BEGIN PGP SIGNED MESSAGE") {
		t.Fatalf("the clearsigned block was not kept: %+v", parsed.Signature)
	}
}

func TestParseLeavesAPlainMessageUnsigned(t *testing.T) {
	raw := "From: Ada <ada@nordwerk.test>\r\n" +
		"Subject: Hello\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n" +
		"\r\n" +
		"Nothing signed here.\r\n"

	parsed, err := Parse([]byte(raw))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	if parsed.Crypto != "" || parsed.Signature != nil {
		t.Fatalf("a plain message claimed crypto %q / %+v", parsed.Crypto, parsed.Signature)
	}
	if parsed.SignatureState != "" || parsed.Signer != "" {
		t.Fatalf("a plain message claimed state %q signer %q", parsed.SignatureState, parsed.Signer)
	}
}
