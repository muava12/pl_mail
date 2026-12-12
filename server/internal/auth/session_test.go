package auth

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// keyInjectedMarker marks a process whose APP_ENCRYPTION_KEY the integration
// suite injected, so the keyless path below cannot be observed there.
const keyInjectedMarker = "PLMAIL_TEST_APP_KEY_INJECTED"

// testHash stands in for a stored argon2id string. Nothing in a session needs the
// real one: the cookie carries a print of it, so any two different strings are two
// different passwords.
const (
	testHash  = "$argon2id$v=19$m=65536,t=3,p=1$c2FsdA$a2V5"
	otherHash = "$argon2id$v=19$m=65536,t=3,p=1$c2FsdA$uZWF5"
)

func testSessions() *Sessions {
	var key [32]byte
	key[1] = 3
	return NewSessions(key)
}

func TestSessionRoundTrip(t *testing.T) {
	s := testSessions()
	sealed, err := s.Seal(s.New(42, "owner@plmail.test", testHash))
	if err != nil {
		t.Fatal(err)
	}
	sess, err := s.Open(sealed)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if sess.UserID != 42 || sess.Email != "owner@plmail.test" {
		t.Fatalf("session = %+v", sess)
	}
}

// The cookie value must not carry the payload in the clear: a browser can read
// its own cookies, and so can anything that gets at them.
//
// Only the invariants are asserted: the plaintext address is absent, and the
// server opens the value back into the same session. A short value like the user
// id is not an invariant, because a random nonce can hold "42" (issue #67).
func TestSessionCookieIsOpaque(t *testing.T) {
	s := testSessions()
	const address = "owner@plmail.test"
	sess := s.New(42, address, testHash)
	sealed, err := s.Seal(sess)
	if err != nil {
		t.Fatal(err)
	}
	// The address cannot survive the encoding by chance: "@" and "." are outside
	// the base64url alphabet the cookie is written in.
	if strings.Contains(sealed, address) {
		t.Fatalf("cookie value carries the plaintext address: %q", sealed)
	}
	opened, err := s.Open(sealed)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if opened.UserID != sess.UserID || opened.Email != sess.Email {
		t.Fatalf("open = %+v, want %+v", opened, sess)
	}
}

func TestSessionRejectsTamperingAndGarbage(t *testing.T) {
	s := testSessions()
	sealed, err := s.Seal(s.New(42, "owner@plmail.test", testHash))
	if err != nil {
		t.Fatal(err)
	}
	tampered := sealed[:len(sealed)-2] + "AA"

	for _, value := range []string{"", "not base64!", tampered, sealed + "x"} {
		if _, err := s.Open(value); !errors.Is(err, ErrNoSession) {
			t.Fatalf("open(%q) = %v, want ErrNoSession", value, err)
		}
	}
}

// A cookie sealed with another key is no session, which is what makes the key
// the whole installation's session store.
func TestSessionRejectsAnotherKey(t *testing.T) {
	sealed, err := testSessions().Seal(Session{UserID: 1, Email: "a@b", Expiry: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	var other [32]byte
	other[1] = 4
	if _, err := NewSessions(other).Open(sealed); !errors.Is(err, ErrNoSession) {
		t.Fatalf("open with another key = %v, want ErrNoSession", err)
	}
}

func TestSessionExpires(t *testing.T) {
	s := testSessions()
	moment := time.Now()
	s.now = func() time.Time { return moment }

	sealed, err := s.Seal(s.New(7, "owner@plmail.test", testHash))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Open(sealed); err != nil {
		t.Fatalf("open before expiry: %v", err)
	}

	s.now = func() time.Time { return moment.Add(SessionTTL + time.Minute) }
	if _, err := s.Open(sealed); !errors.Is(err, ErrNoSession) {
		t.Fatalf("open after expiry = %v, want ErrNoSession", err)
	}
}

func TestCookieAttributes(t *testing.T) {
	s := testSessions()
	cookie, err := s.Cookie(s.New(1, "owner@plmail.test", testHash), false)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		CookieName + "=", "Path=/", "HttpOnly", "SameSite=Lax", "Max-Age=",
	} {
		if !strings.Contains(cookie, want) {
			t.Errorf("cookie %q is missing %q", cookie, want)
		}
	}
	if strings.Contains(cookie, "Secure") {
		t.Errorf("cookie over plain HTTP carries Secure: %q", cookie)
	}

	if secure, err := s.Cookie(s.New(1, "owner@plmail.test", testHash), true); err != nil {
		t.Fatal(err)
	} else if !strings.Contains(secure, "Secure") {
		t.Errorf("cookie over TLS lacks Secure: %q", secure)
	}
}

// The cleared cookie must name the same path, or the browser keeps the original.
func TestClearedCookie(t *testing.T) {
	cleared := ClearedCookie(false)
	for _, want := range []string{CookieName + "=", "Path=/", "HttpOnly", "SameSite=Lax", "Max-Age=0"} {
		if !strings.Contains(cleared, want) {
			t.Errorf("cleared cookie %q is missing %q", cleared, want)
		}
	}
}

// Without APP_ENCRYPTION_KEY there is no stable key, and the caller is told: the
// server then keeps sessions in this process only, and says so in its log.
func TestKeyFromEnvWithoutKeyIsNotStable(t *testing.T) {
	if os.Getenv(keyInjectedMarker) != "" {
		// enc caches the key on its first call, so the integration suite (whose
		// TestMain injects one) cannot observe the keyless path. The unit run,
		// where that file is compiled out, is the one that proves it.
		t.Skip("this process runs with an injected APP_ENCRYPTION_KEY")
	}
	t.Setenv("APP_ENCRYPTION_KEY", "")
	key, stable, err := KeyFromEnv()
	if err != nil {
		t.Fatalf("key: %v", err)
	}
	if stable {
		t.Fatal("key reports stable with no APP_ENCRYPTION_KEY")
	}
	var zero [32]byte
	if key == zero {
		t.Fatal("key is all zeroes")
	}
}

// The print is what ends a browser session when the password changes: a cookie
// minted for one hash answers only that hash, so a reset that writes a new one
// refuses every cookie the old password minted (issue #103).
func TestSessionMatchesOnlyThePasswordItWasMintedFor(t *testing.T) {
	s := testSessions()
	sess := s.New(42, "owner@plmail.test", testHash)

	if !s.Match(sess, testHash) {
		t.Fatal("the session does not match the hash it was minted for")
	}
	if s.Match(sess, otherHash) {
		t.Fatal("the session matches a hash that was never stored for it")
	}
	if s.Match(sess, "") {
		t.Fatal("the session matches an empty hash")
	}
}

// A cookie with no print is one minted before the port wrote one, and it must not
// be honoured: accepting it would make every reset before this one a no-op.
func TestSessionWithoutAPrintIsNoSession(t *testing.T) {
	s := testSessions()
	bare := Session{UserID: 42, Email: "owner@plmail.test", Expiry: time.Now().Add(time.Hour)}
	if s.Match(bare, testHash) {
		t.Fatal("a session with no password print matches a hash")
	}
}

// The print is a fingerprint, not the hash: a cookie must not carry the stored
// credential, even sealed, because a stolen one would then be a second copy of it.
func TestPasswordPrintIsNotTheHash(t *testing.T) {
	print := PasswordPrint(testHash)
	if print == "" || print == testHash {
		t.Fatalf("print = %q", print)
	}
	if strings.Contains(testHash, print) {
		t.Fatalf("the print is a substring of the hash: %q", print)
	}
	if PasswordPrint(testHash) != print {
		t.Fatal("the print is not stable")
	}
	if PasswordPrint(otherHash) == print {
		t.Fatal("two hashes share a print")
	}
}
