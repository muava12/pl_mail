package auth

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"testing"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/bcrypt"
)

// The hash this server writes must be one it reads back, and one PHP's
// password_verify accepts: the argon2id PHC string, version 19.
func TestPasswordRoundTrip(t *testing.T) {
	hash, err := HashPassword("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$m=65536,t=3,p=1$") {
		t.Fatalf("hash = %q, want an argon2id PHC string", hash)
	}
	if len(hash) > 255 {
		t.Fatalf("hash is %d characters, the frozen user.password column holds 255", len(hash))
	}
	if err := VerifyPassword(hash, "correct horse battery"); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if err := VerifyPassword(hash, "correct horse batteru"); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("verify with a wrong password = %v, want ErrWrongPassword", err)
	}
}

// Salting: two hashes of one password differ, and each verifies only its own.
func TestPasswordIsSalted(t *testing.T) {
	first, err := HashPassword("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	second, err := HashPassword("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatal("two hashes of one password are identical: the salt is not random")
	}
	for _, h := range []string{first, second} {
		if err := VerifyPassword(h, "correct horse battery"); err != nil {
			t.Fatalf("verify %q: %v", h, err)
		}
	}
}

// The reference has written bcrypt, and PHP marks its output $2y$. Go's bcrypt
// refuses that prefix, so VerifyPassword has to normalise it or an installation
// ported from the PHP server loses every password.
func TestVerifyPHPStyleBcrypt(t *testing.T) {
	const password = "correct horse battery"
	goHash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}

	asGo := string(goHash)                         // $2a$
	asPHP := "$2y$" + string(goHash)[len("$2a$"):] // what password_hash() writes
	for _, hash := range []string{asGo, asPHP} {
		if err := VerifyPassword(hash, password); err != nil {
			t.Fatalf("verify %q: %v", hash, err)
		}
		if err := VerifyPassword(hash, "wrong"); !errors.Is(err, ErrWrongPassword) {
			t.Fatalf("verify %q with a wrong password = %v", hash, err)
		}
	}
}

// An unreadable hash is a server problem, not a wrong password: the two must not
// be confused, or a broken row reads as a forgotten password forever.
func TestVerifyUnknownHashIsNotAWrongPassword(t *testing.T) {
	for _, hash := range []string{"", "x", "$unsupported$hash", "$argon2id$v=19$m=1"} {
		err := VerifyPassword(hash, "whatever")
		if err == nil {
			t.Fatalf("hash %q verified", hash)
		}
		if errors.Is(err, ErrWrongPassword) {
			t.Fatalf("hash %q reported a wrong password", hash)
		}
	}
}

// An argon2i hash (Symfony's older sodium output) must still verify.
func TestVerifyArgon2i(t *testing.T) {
	hash := hashArgon2iForTest("correct horse battery")
	if err := VerifyPassword(hash, "correct horse battery"); err != nil {
		t.Fatalf("verify argon2i: %v", err)
	}
}

// A tampered key must not verify.
//
// Flip a bit in a byte in the middle of the base64 key body, never in the last
// character: the 43-character body of a 32-byte key carries only 2 data bits in
// its last character, so replacing that character can leave the decoded key
// equal and the assertion would ask for a rejection that cannot come (issue #70).
func TestVerifyRejectsTamperedHash(t *testing.T) {
	hash, err := HashPassword("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(hash, "$")
	body := len(parts) - 1 // the key, the field after the salt
	key, err := base64.RawStdEncoding.DecodeString(parts[body])
	if err != nil {
		t.Fatal(err)
	}
	key[len(key)/2] ^= 0x01
	parts[body] = base64.RawStdEncoding.EncodeToString(key)
	tampered := strings.Join(parts, "$")
	if tampered == hash {
		t.Fatal("tampered hash equals the original: the tamper changed no byte")
	}
	if err := VerifyPassword(tampered, "correct horse battery"); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("tampered hash = %v, want ErrWrongPassword", err)
	}
}

// The app-password digest must be the one store.AuthAppPassword looks up, or a
// minted credential never authenticates: SHA-256 of the whole secret, lowercase
// hex, in the 64-character column.
func TestAppPasswordDigestMatchesStoreLookup(t *testing.T) {
	const secret = "plmail_abc123"
	sum := sha256.Sum256([]byte(secret))
	want := hex.EncodeToString(sum[:])

	if got := HashAppPassword(secret); got != want {
		t.Fatalf("digest = %q, want %q", got, want)
	}
	if HashAppPassword(secret+"x") == want {
		t.Fatal("digest ignores part of the secret")
	}
}

// hashArgon2iForTest writes what Symfony's sodium hasher wrote before the
// argon2id default: a valid PHC string with the argon2i function.
func hashArgon2iForTest(password string) string {
	salt := []byte("0123456789abcdef")
	key := argon2.Key([]byte(password), salt, 1, 8*1024, 1, 32)
	return fmt.Sprintf("$argon2i$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, 8*1024, 1, 1,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key))
}
