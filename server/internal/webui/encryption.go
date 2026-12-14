// The Encryption settings screen (#137): the keyring a person stands up and
// opens, the keys it holds, and the recipients' keys and policies the send
// path seals against.
//
// The screen is the reference's seven cards, and the routes are its one
// address's: the keyring state and its setup and unlock, the keys the keyring
// holds and the import that brings one in, and the recipients' keys the
// contact-keys card manages. What a card shows and what a route can do is the
// same split the reference keeps: the public halves are what may be shown,
// the private halves are what open only with the passphrase, and a policy is
// one recipient's three words, which the send path settles at the moment of
// sending, not here.
package webui

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/muava12/pl_mail/server/internal/auth"
	"github.com/muava12/pl_mail/server/internal/mailcrypto"
	"github.com/muava12/pl_mail/server/internal/store"
	"github.com/muava12/pl_mail/server/internal/throttle"
)

// Crypto serves the Encryption screen's routes.
type Crypto struct {
	Store    *store.Store
	Sessions *auth.Sessions
	// Keys is the process's opened keyrings, the half an unlock writes and the
	// send path reads: one cache, one process, both halves of the same open.
	Keys *mailcrypto.KeyringCache
	// now is the clock the unlock's lifetime is answered against; a test sets
	// it so a lifetime does not need to wait.
	now func() time.Time
}

// Register puts the Encryption screen's routes on the server's mux, beside the
// other settings routes: the same session cookie, the same rule that the person
// comes from the session and never from a parameter.
func (c *Crypto) Register(mux *http.ServeMux) {
	if c.now == nil {
		c.now = time.Now
	}
	// The gate's window is measured on the screen's clock, so a test can cross it
	// without waiting for it.
	unlockGate.Now = c.now
	mux.HandleFunc("GET /api/crypto/keyring", c.readKeyring)
	mux.HandleFunc("POST /api/crypto/keyring", c.createKeyring)
	mux.HandleFunc("POST /api/crypto/keyring/unlock", c.unlockKeyring)
	mux.HandleFunc("POST /api/crypto/keys/import", c.importKey)
	mux.HandleFunc("GET /api/crypto/contacts/keys", c.listContactKeys)
	mux.HandleFunc("POST /api/crypto/contacts/keys", c.importContactKey)
	mux.HandleFunc("PUT /api/crypto/contacts/keys/{email}", c.setContactPolicy)
	mux.HandleFunc("DELETE /api/crypto/contacts/keys/{email}", c.removeContactKey)
}

// unlockGate is the screen's refusal for a passphrase that keeps being wrong: the
// reference throttles an unlock like a sign-in, because a signed-in screen is the
// whole threat, and guessing the passphrase on it is guessing the keyring's root.
//
// It is one process's table, so a screen that keeps guessing keeps meeting the same
// wall: ten wrong passphrases in fifteen minutes is the refusal, and the window the
// wall stands on. The sign-in route keeps its own table of the same shape
// (internal/auth), keyed on the address rather than the person.
var unlockGate = throttle.New(10, 15*time.Minute)

// unlockBlocked reports whether this person has met the wall.
func (c *Crypto) unlockBlocked(userID int32) bool {
	_, blocked := unlockGate.Blocked(unlockKey(userID))
	return blocked
}

// unlockRecorded records one more wrong passphrase, the gate's other half: a right
// one clears the row, because a person who got it right is not the one the wall was
// built for.
func (c *Crypto) unlockRecorded(userID int32, blocked bool) {
	unlockGate.Record(unlockKey(userID), blocked)
}

// unlockKey is the person as the gate's key. A keyring belongs to one user and is
// guessed at from anywhere, so the person is the whole key here.
func unlockKey(userID int32) string { return strconv.Itoa(int(userID)) }

// keyringView is one key of the keyring, the screen's shape: the public half,
// open to anyone, and the state a person manages.
type keyringView struct {
	ID            int32    `json:"id"`
	Fingerprint   string   `json:"fingerprint"`
	Origin        string   `json:"origin"`
	Status        string   `json:"status"`
	Addresses     []string `json:"addresses"`
	PublicKey     string   `json:"publicKey"`
	HasPrivateKey bool     `json:"hasPrivateKey"`
	ExpiresAt     *string  `json:"expiresAt,omitempty"`
}

// keyringBody is the read's answer: whether a keyring stands, what root it
// hangs off, whether it is open in this process, and the keys under it.
type keyringBody struct {
	HasKeyring bool          `json:"hasKeyring"`
	Root       string        `json:"root"`
	Unlocked   bool          `json:"unlocked"`
	Keys       []keyringView `json:"keys"`
}

// session is the one person a route answers for: the session's user, and the
// refusal when the screen has no one to answer for.
func (c *Crypto) session(r *http.Request) (auth.Session, bool) {
	return sessionOf(c.Store, c.Sessions, r)
}

func (c *Crypto) readKeyring(w http.ResponseWriter, r *http.Request) {
	sess, ok := c.session(r)
	if !ok {
		writeJSONBody(w, http.StatusUnauthorized, map[string]string{"error": "sign in first"})
		return
	}
	state, err := c.Store.KeyringState(r.Context(), sess.UserID)
	if err != nil {
		writeJSONBody(w, http.StatusInternalServerError, map[string]string{"error": "the keyring could not be read"})
		return
	}
	unlocked := false
	if c.Keys != nil {
		_, unlocked = c.Keys.Get(sess.UserID)
	}

	body := keyringBody{
		HasKeyring: state.HasKeyring,
		Root:       state.Root,
		Unlocked:   unlocked,
		Keys:       make([]keyringView, 0, len(state.Keys)),
	}
	for _, key := range state.Keys {
		view := keyringView{
			ID:            key.ID,
			Fingerprint:   key.Fingerprint,
			Origin:        key.Origin,
			Status:        key.Status,
			Addresses:     key.Addresses,
			PublicKey:     key.PublicKey,
			HasPrivateKey: key.HasPrivateKey,
		}
		if key.ExpiresAt.Valid {
			formatted := key.ExpiresAt.Time.UTC().Format(time.RFC3339)
			view.ExpiresAt = &formatted
		}
		body.Keys = append(body.Keys, view)
	}
	writeJSONBody(w, http.StatusOK, body)
}

// createBody is the setup's request: the passphrase the new keyring will hang
// off, the root it opens with, and the one the screen asks twice, which is the
// screen's check, not the server's.
type createBody struct {
	Passphrase string `json:"passphrase"`
}

func (c *Crypto) createKeyring(w http.ResponseWriter, r *http.Request) {
	sess, ok := c.session(r)
	if !ok {
		writeJSONBody(w, http.StatusUnauthorized, map[string]string{"error": "sign in first"})
		return
	}
	var body createBody
	if err := c.decode(r, &body); err != nil {
		writeJSONBody(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
		return
	}
	if len(body.Passphrase) < 8 {
		writeJSONBody(w, http.StatusUnprocessableEntity,
			map[string]string{"error": "the passphrase is too short; use eight characters or more"})
		return
	}
	// The passphrase is the keyring's root, and it is what opens it: it is not
	// logged, not answered back, and not kept in the database, the database's
	// half being the stretched parameters the root was set up under.
	fingerprint, publicKey, err := c.Store.CreateKeyring(r.Context(), sess.UserID, body.Passphrase)
	if err != nil {
		c.answerKeyringError(w, err)
		return
	}
	writeJSONBody(w, http.StatusCreated, map[string]any{
		"fingerprint": fingerprint,
		"publicKey":   publicKey,
	})
}

// unlockBody is the unlock's request: the passphrase that opens the keyring's
// root, the one the setup chose, and the screen keeps out of the log and out of
// the answer, which is what unlocked it.
type unlockBody struct {
	Passphrase string `json:"passphrase"`
}

func (c *Crypto) unlockKeyring(w http.ResponseWriter, r *http.Request) {
	sess, ok := c.session(r)
	if !ok {
		writeJSONBody(w, http.StatusUnauthorized, map[string]string{"error": "sign in first"})
		return
	}
	blocked := c.unlockBlocked(sess.UserID)
	var body unlockBody
	if err := c.decode(r, &body); err != nil {
		writeJSONBody(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
		return
	}
	if blocked {
		c.unlockRecorded(sess.UserID, true)
		writeJSONBody(w, http.StatusTooManyRequests,
			map[string]string{"error": "too many wrong passphrases; try again later"})
		return
	}

	keys, err := c.Store.UnlockKeyring(r.Context(), sess.UserID, body.Passphrase)
	if err != nil {
		if errors.Is(err, store.ErrWrongPassphrase) {
			c.unlockRecorded(sess.UserID, true)
			writeJSONBody(w, http.StatusForbidden,
				map[string]string{"error": "the passphrase does not open the keyring"})
			return
		}
		if errors.Is(err, store.ErrNoKeyring) {
			writeJSONBody(w, http.StatusConflict,
				map[string]string{"error": "there is no keyring to open; set one up first"})
			return
		}
		writeJSONBody(w, http.StatusInternalServerError, map[string]string{"error": "the keyring could not be opened"})
		return
	}

	keyring, opened, err := mailcrypto.BuildKeyring(sess.UserID, keys)
	if err != nil {
		writeJSONBody(w, http.StatusConflict, map[string]string{"error": "the keyring holds no key to open"})
		return
	}
	c.Keys.Put(keyring)
	// A passphrase that opened the keyring is not one the throttle is for, so
	// the row it kept is the one that now clears: a person who opened the
	// keyring is not one it is throttling.
	c.unlockRecorded(sess.UserID, false)
	writeJSONBody(w, http.StatusOK, map[string]any{"unlocked": true, "keys": opened})
}

// importBody is the import's request: the key, the lock that opens its private
// half when it came locked, and the keyring's passphrase, the root the import
// seals under, which is the keyring's and not the key's.
type importBody struct {
	Key               string `json:"key"`
	KeyPassphrase     string `json:"keyPassphrase"`
	KeyringPassphrase string `json:"keyringPassphrase"`
}

func (c *Crypto) importKey(w http.ResponseWriter, r *http.Request) {
	sess, ok := c.session(r)
	if !ok {
		writeJSONBody(w, http.StatusUnauthorized, map[string]string{"error": "sign in first"})
		return
	}
	var body importBody
	if err := c.decode(r, &body); err != nil {
		writeJSONBody(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
		return
	}
	if strings.TrimSpace(body.Key) == "" {
		writeJSONBody(w, http.StatusUnprocessableEntity, map[string]string{"error": "paste the key to import"})
		return
	}
	// The import is a write to the keyring, and a write to the keyring needs the
	// keyring's root: the passphrase that opens it, which the screen already
	// asked for the keyring to be set up with.
	imported, err := c.Store.ImportKey(r.Context(), sess.UserID, body.Key, body.KeyPassphrase, body.KeyringPassphrase)
	if err != nil {
		if errors.Is(err, store.ErrNoKeyring) {
			writeJSONBody(w, http.StatusConflict,
				map[string]string{"error": "there is no keyring to import into; set one up first"})
			return
		}
		if errors.Is(err, store.ErrWrongPassphrase) {
			writeJSONBody(w, http.StatusForbidden,
				map[string]string{"error": "the keyring's passphrase does not open the keyring"})
			return
		}
		writeJSONBody(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
		return
	}
	// An import that opened a keyring the cache had shut is the moment the cache
	// re-opens it with what it now holds: the key just brought in, open, is the
	// one the send path signs with. The cache is this process's, and the import
	// is this process's, so the re-open is here and not on the next unlock.
	if c.Keys != nil {
		keys, err := c.Store.UnlockKeyring(r.Context(), sess.UserID, body.KeyringPassphrase)
		if err == nil {
			if keyring, _, err := mailcrypto.BuildKeyring(sess.UserID, keys); err == nil {
				c.Keys.Put(keyring)
			}
		}
	}
	writeJSONBody(w, http.StatusCreated, map[string]any{
		"fingerprint": imported.Fingerprint,
		"publicKey":   imported.PublicKey,
		"addresses":   imported.Addresses,
	})
}

// contactView is one recipient's key and policy, the contact-keys card's shape.
type contactView struct {
	ID          int32   `json:"id"`
	Email       string  `json:"email"`
	Fingerprint string  `json:"fingerprint"`
	Origin      string  `json:"origin"`
	Status      string  `json:"status"`
	Encrypt     string  `json:"encrypt"`
	Sign        string  `json:"sign"`
	Scheme      string  `json:"scheme"`
	ExpiresAt   *string `json:"expiresAt,omitempty"`
}

func (c *Crypto) listContactKeys(w http.ResponseWriter, r *http.Request) {
	sess, ok := c.session(r)
	if !ok {
		writeJSONBody(w, http.StatusUnauthorized, map[string]string{"error": "sign in first"})
		return
	}
	contacts, err := c.Store.ContactKeys(r.Context(), sess.UserID)
	if err != nil {
		writeJSONBody(w, http.StatusInternalServerError, map[string]string{"error": "the contact keys could not be read"})
		return
	}
	out := make([]contactView, 0, len(contacts))
	for _, contact := range contacts {
		view := contactView{
			ID: contact.ID, Email: contact.Email, Fingerprint: contact.Fingerprint,
			Origin: contact.Origin, Status: contact.Status,
			Encrypt: contact.Encrypt, Sign: contact.Sign, Scheme: contact.Scheme,
		}
		if contact.ExpiresAt.Valid {
			formatted := contact.ExpiresAt.Time.UTC().Format(time.RFC3339)
			view.ExpiresAt = &formatted
		}
		out = append(out, view)
	}
	writeJSONBody(w, http.StatusOK, map[string]any{"contacts": out})
}

// importContactBody is the contact-key import's request: the recipient's
// address and their public key, the two halves the row holds.
type importContactBody struct {
	Email     string `json:"email"`
	PublicKey string `json:"publicKey"`
}

func (c *Crypto) importContactKey(w http.ResponseWriter, r *http.Request) {
	sess, ok := c.session(r)
	if !ok {
		writeJSONBody(w, http.StatusUnauthorized, map[string]string{"error": "sign in first"})
		return
	}
	var body importContactBody
	if err := c.decode(r, &body); err != nil {
		writeJSONBody(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
		return
	}
	contact, err := c.Store.ImportContactKey(r.Context(), sess.UserID, body.Email, body.PublicKey)
	if err != nil {
		if errors.Is(err, store.ErrNoContactKey) {
			writeJSONBody(w, http.StatusNotFound, map[string]string{"error": "no key for that contact yet"})
			return
		}
		writeJSONBody(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
		return
	}
	writeJSONBody(w, http.StatusOK, contactViewOf(contact))
}

// policyBody is the policy write's request: the three words the recipient's row
// holds, each of which an empty one is the default, and a value outside the
// vocabulary is the screen's error, answered before it reaches a row.
type policyBody struct {
	Encrypt string `json:"encrypt"`
	Sign    string `json:"sign"`
	Scheme  string `json:"scheme"`
}

func (c *Crypto) setContactPolicy(w http.ResponseWriter, r *http.Request) {
	sess, ok := c.session(r)
	if !ok {
		writeJSONBody(w, http.StatusUnauthorized, map[string]string{"error": "sign in first"})
		return
	}
	email := strings.ToLower(r.PathValue("email"))
	var body policyBody
	if err := c.decode(r, &body); err != nil {
		writeJSONBody(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
		return
	}
	contact, err := c.Store.SetContactPolicy(r.Context(), sess.UserID, email, body.Encrypt, body.Sign, body.Scheme)
	if err != nil {
		if errors.Is(err, store.ErrNoContactKey) {
			writeJSONBody(w, http.StatusNotFound,
				map[string]string{"error": "no key for that contact yet; import one first"})
			return
		}
		writeJSONBody(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
		return
	}
	writeJSONBody(w, http.StatusOK, contactViewOf(contact))
}

func (c *Crypto) removeContactKey(w http.ResponseWriter, r *http.Request) {
	sess, ok := c.session(r)
	if !ok {
		writeJSONBody(w, http.StatusUnauthorized, map[string]string{"error": "sign in first"})
		return
	}
	email := strings.ToLower(r.PathValue("email"))
	if err := c.Store.RemoveContactKey(r.Context(), sess.UserID, email); err != nil {
		if errors.Is(err, store.ErrNoContactKey) {
			writeJSONBody(w, http.StatusNotFound, map[string]string{"error": "no key for that contact"})
			return
		}
		writeJSONBody(w, http.StatusInternalServerError, map[string]string{"error": "the key could not be removed"})
		return
	}
	writeJSONBody(w, http.StatusOK, map[string]any{"removed": email})
}

// contactViewOf is one contact row to the card's shape, the read's and the
// write's shared answer, so the two never disagree about a field's name.
func contactViewOf(contact store.ContactKey) contactView {
	view := contactView{
		ID: contact.ID, Email: contact.Email, Fingerprint: contact.Fingerprint,
		Origin: contact.Origin, Status: contact.Status,
		Encrypt: contact.Encrypt, Sign: contact.Sign, Scheme: contact.Scheme,
	}
	if contact.ExpiresAt.Valid {
		formatted := contact.ExpiresAt.Time.UTC().Format(time.RFC3339)
		view.ExpiresAt = &formatted
	}
	return view
}

// answerKeyringError is the keyring write's one place a store error becomes the
// screen's answer: the conflict that says "set it up first", the refusal that
// says "the keyring is already there", and everything else, which is the
// server's and not the screen's.
func (c *Crypto) answerKeyringError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrKeyringExists):
		writeJSONBody(w, http.StatusConflict, map[string]string{"error": "this account already has a keyring"})
	case errors.Is(err, store.ErrNoKeyring):
		writeJSONBody(w, http.StatusConflict, map[string]string{"error": "there is no keyring to open; set one up first"})
	case errors.Is(err, store.ErrWrongPassphrase):
		writeJSONBody(w, http.StatusForbidden, map[string]string{"error": "the passphrase does not open the keyring"})
	default:
		// The log keeps the cause; the screen keeps the refusal, which is the
		// half a person can act on, and the cause is the server's to read.
		log.Printf("crypto: keyring write refused: %v", err)
		writeJSONBody(w, http.StatusUnprocessableEntity, map[string]string{"error": "the keyring could not be written"})
	}
}

// decode is the screen's bounded JSON read: the size one request may carry is
// one number, and the key an import posts is the biggest it is, so the limit
// is the import's, not the policy write's.
func (c *Crypto) decode(r *http.Request, dst any) error {
	if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		return fmt.Errorf("send application/json")
	}
	body, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, 64<<10))
	if err != nil {
		return fmt.Errorf("that request is too large")
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return fmt.Errorf("that request is not JSON this server reads")
	}
	return nil
}
