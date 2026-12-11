package enc

import (
	"encoding/base64"
	"strings"
	"testing"
)

func testKey(t *testing.T) [32]byte {
	t.Helper()
	raw := make([]byte, 32)
	for i := range raw {
		raw[i] = byte(i + 1)
	}
	var k [32]byte
	copy(k[:], raw)
	return k
}

func TestPlaintextPassesThrough(t *testing.T) {
	got, err := OpenWithKey("hunter2", testKey(t))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if got != "hunter2" {
		t.Fatalf("got %q, want the input unchanged", got)
	}
}

func TestSealThenOpenRoundTrips(t *testing.T) {
	k := testKey(t)
	sealed, err := Seal("smtp-password", k)
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	if !HasPrefix(sealed) || !strings.HasPrefix(sealed, "enc:v1:") {
		t.Fatalf("sealed value lacks the prefix: %q", sealed)
	}
	got, err := OpenWithKey(sealed, k)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if got != "smtp-password" {
		t.Fatalf("got %q", got)
	}
}

// The payload layout is the contract with the PHP server: base64(nonce || box),
// 24-byte nonce, 16-byte MAC in front. A different layout would fail to open a real
// value even though the cipher is the same.
func TestPayloadLayoutIsNonceThenBox(t *testing.T) {
	k := testKey(t)
	sealed, err := Seal("x", k)
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(sealed, Prefix))
	if err != nil {
		t.Fatalf("payload is not base64: %v", err)
	}
	if len(raw) != 24+16+1 {
		t.Fatalf("payload = %d bytes, want nonce 24 + mac 16 + 1 byte plaintext", len(raw))
	}
}

func TestWrongKeyFailsLoudly(t *testing.T) {
	k := testKey(t)
	sealed, err := Seal("secret", k)
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	other := k
	other[0] ^= 0xff
	if _, err := OpenWithKey(sealed, other); err == nil {
		t.Fatal("want an authentication error with the wrong key")
	}
}

func TestTamperedPayloadFails(t *testing.T) {
	k := testKey(t)
	sealed, err := Seal("secret", k)
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	raw, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(sealed, Prefix))
	raw[len(raw)-1] ^= 0x01
	tampered := Prefix + base64.StdEncoding.EncodeToString(raw)
	if _, err := OpenWithKey(tampered, k); err == nil {
		t.Fatal("want an authentication error for an altered value")
	}
}

func TestShortPayloadFails(t *testing.T) {
	if _, err := OpenWithKey(Prefix+"AAAA", testKey(t)); err == nil {
		t.Fatal("want an error for a payload shorter than nonce+mac")
	}
}
