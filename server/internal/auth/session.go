package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"time"

	"golang.org/x/crypto/nacl/secretbox"

	"github.com/muava12/pl_mail/server/internal/enc"
)

// CookieName is the session cookie. It carries no readable value: the payload is
// a sealed box, so a browser cannot learn a user id from it and a forged one is
// an authentication failure, not a claim.
const CookieName = "plmail_session"

// SessionTTL is how long a sealed cookie stays valid. Thirty days matches what a
// webmail session is expected to survive on a phone.
const SessionTTL = 30 * 24 * time.Hour

// ErrNoSession means the request carried no usable cookie: absent, malformed,
// opened with another key, or past its expiry.
var ErrNoSession = errors.New("no valid session")

// Session is the payload a request is answered as.
type Session struct {
	UserID int32     `json:"uid"`
	Email  string    `json:"email"`
	Expiry time.Time `json:"exp"`

	// Password is the fingerprint of the password hash this cookie was minted
	// for, not the hash itself. The frozen schema has no session table, so the
	// cookie is the whole session and there is no row a reset could delete; this
	// print is what makes a reset end the sessions the old password minted. A
	// cookie with no print is one minted before the port wrote one, and is no
	// session either.
	Password string `json:"pw,omitempty"`
}

// Sessions seals and opens session cookies with one process key.
//
// The cookie is self-contained on purpose. The frozen schema has no session
// table, and the alternative to a sealed cookie is a map in memory, which would
// sign everybody out on every restart. Payload plus key means a session outlives
// a restart as long as the key does.
type Sessions struct {
	key [32]byte
	now func() time.Time
}

// NewSessions builds the store from a 32-byte key.
func NewSessions(key [32]byte) *Sessions {
	return &Sessions{key: key, now: time.Now}
}

// KeyFromEnv derives the session key from APP_ENCRYPTION_KEY, the key the
// reference already deploys, so the cookie survives a restart without a second
// secret to hand out. stable is false when the variable is missing: the key is
// then random to this process and every session ends with it.
func KeyFromEnv() (key [32]byte, stable bool, err error) {
	base, err := enc.KeyFromEnv()
	if err != nil {
		if _, randErr := rand.Read(key[:]); randErr != nil {
			return key, false, fmt.Errorf("random session key: %w", randErr)
		}
		log.Printf("auth: APP_ENCRYPTION_KEY is not usable (%v); sessions are stored in this process only "+
			"and end with it", err)
		return key, false, nil
	}
	sum := sha256.Sum256(append(base[:], []byte("plmail-session-v1")...))
	return sum, true, nil
}

// New mints a session that expires after SessionTTL, bound to the password hash
// the login just verified.
func (s *Sessions) New(userID int32, email, passwordHash string) Session {
	return Session{
		UserID:   userID,
		Email:    email,
		Expiry:   s.now().Add(SessionTTL),
		Password: PasswordPrint(passwordHash),
	}
}

// PasswordPrint is what a session carries instead of the stored hash: eight bytes
// of SHA-256 over the PHC string. The comparison is all a request needs, and the
// cookie stays a sealed box rather than a second copy of a credential.
func PasswordPrint(passwordHash string) string {
	if passwordHash == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(passwordHash))
	return hex.EncodeToString(sum[:8])
}

// Match reports whether the session was minted for this stored password hash.
//
// False is the answer for an empty print and for an empty hash as well: a cookie
// from before the port wrote one, and a row the caller could not read, are both
// refusals. That is the whole revocation mechanism of a session, so it fails
// closed.
func (s *Sessions) Match(sess Session, passwordHash string) bool {
	print := PasswordPrint(passwordHash)
	if print == "" || sess.Password == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(sess.Password), []byte(print)) == 1
}

// Seal encodes the session as a cookie value: base64url of nonce||box, where the
// box holds the JSON payload.
func (s *Sessions) Seal(sess Session) (string, error) {
	payload, err := json.Marshal(sess)
	if err != nil {
		return "", fmt.Errorf("encode session: %w", err)
	}
	var nonce [24]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", fmt.Errorf("session nonce: %w", err)
	}
	box := secretbox.Seal(nil, payload, &nonce, &s.key)
	return base64.RawURLEncoding.EncodeToString(append(nonce[:], box...)), nil
}

// Open reverses Seal and refuses a cookie that is past its expiry.
func (s *Sessions) Open(value string) (Session, error) {
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil || len(raw) < 24+secretbox.Overhead {
		return Session{}, ErrNoSession
	}
	var nonce [24]byte
	copy(nonce[:], raw[:24])
	payload, ok := secretbox.Open(nil, raw[24:], &nonce, &s.key)
	if !ok {
		return Session{}, ErrNoSession
	}
	var sess Session
	if err := json.Unmarshal(payload, &sess); err != nil {
		return Session{}, ErrNoSession
	}
	if s.now().After(sess.Expiry) {
		return Session{}, ErrNoSession
	}
	return sess, nil
}

// Cookie renders the Set-Cookie the login answers with. Secure follows the
// request: a deployment behind a TLS proxy sets the header and gets one.
func (s *Sessions) Cookie(sess Session, secure bool) (string, error) {
	value, err := s.Seal(sess)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s=%s; Path=/; HttpOnly; SameSite=Lax; Max-Age=%d%s",
		CookieName, value, int(time.Until(sess.Expiry).Seconds()), secureAttr(secure)), nil
}

// ClearedCookie removes the cookie at sign-out. It must name the same path, and
// carry Secure when the original did, or a browser over TLS keeps the session.
func ClearedCookie(secure bool) string {
	return fmt.Sprintf("%s=; Path=/; HttpOnly; SameSite=Lax; Max-Age=0%s", CookieName, secureAttr(secure))
}

func secureAttr(secure bool) string {
	if secure {
		return "; Secure"
	}
	return ""
}

// tlsFromEnv reports whether the deployment terminates TLS itself. A proxy that
// does sets PLMAIL_SECURE_COOKIES=1 so the cookie is not sent in clear.
func tlsFromEnv() bool {
	v := os.Getenv("PLMAIL_SECURE_COOKIES")
	return v == "1" || v == "true"
}
