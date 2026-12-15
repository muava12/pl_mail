package webui

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"strings"

	"github.com/muava12/pl_mail/server/internal/auth"
	"github.com/muava12/pl_mail/server/internal/enc"
	"github.com/muava12/pl_mail/server/internal/store"
)

// ── Small helpers ─────────────────────────────────────────────────────────────

// providerOf maps the path segment onto a provider the screen offers. A key this
// server does not know is a 404, never a guess.
func providerOf(key string) (providerSpec, bool) {
	for _, spec := range integrationProviders {
		if spec.Key == key {
			return spec, true
		}
	}
	return providerSpec{}, false
}

// signedIn opens the session cookie and proves it was minted for the password the
// row still holds.
func (i *Integrations) signedIn(r *http.Request) (auth.Session, bool) {
	return sessionOf(i.Store, i.Sessions, r)
}

// sessionOf is the one way a webui screen resolves a signed-in person. The cookie
// is only a session while the password it was minted for is still the row's, which
// is what a reset changes.
func sessionOf(st *store.Store, sessions *auth.Sessions, r *http.Request) (auth.Session, bool) {
	if st == nil || sessions == nil {
		return auth.Session{}, false
	}
	c, err := r.Cookie(auth.CookieName)
	if err != nil {
		return auth.Session{}, false
	}
	sess, err := sessions.Open(c.Value)
	if err != nil {
		return auth.Session{}, false
	}
	hash, err := st.PasswordHash(r.Context(), sess.UserID)
	if err != nil {
		return auth.Session{}, false
	}
	if !sessions.Match(sess, hash) {
		return auth.Session{}, false
	}
	return sess, true
}

// stateKey derives the handshake key from the one secret this process already has,
// so the state cookie needs no second key to deploy.
func stateKey() ([32]byte, error) {
	base, err := enc.KeyFromEnv()
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(append(base[:], []byte("plmail-oauth-state-v1")...)), nil
}

// newState is the unguessable half of the handshake: 32 random bytes, which is
// what makes a forged callback with somebody else's code useless.
func newState() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

// sealState signs the handshake value. Signed rather than stored: the schema is
// frozen and has no row for a pending handshake, and a cookie this process cannot
// verify is refused.
func sealState(key [32]byte, value string) string {
	mac := hmac.New(sha256.New, key[:])
	_, _ = mac.Write([]byte(value))
	return value + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// openState verifies a handshake cookie and answers its value. False is the answer
// for every malformed, unsigned or altered cookie: there is no partial trust here.
func openState(key [32]byte, value string) (string, bool) {
	cut := strings.LastIndex(value, ".")
	if cut <= 0 {
		return "", false
	}
	payload, signature := value[:cut], value[cut+1:]
	got, err := base64.RawURLEncoding.DecodeString(signature)
	if err != nil {
		return "", false
	}
	mac := hmac.New(sha256.New, key[:])
	_, _ = mac.Write([]byte(payload))
	if !hmac.Equal(got, mac.Sum(nil)) {
		return "", false
	}
	return payload, true
}
