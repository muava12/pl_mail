package auth

import (
	"errors"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// The sign-in route's throttle. Ten wrong passwords inside fifteen minutes from
// one place, for one address, is a guess loop rather than a person: the same cap
// and the same window the encryption screen's unlock keeps, because it is the same
// kind of screen (internal/webui, unlockGate).
const (
	loginFailures = 10
	loginWindow   = 15 * time.Minute
)

// Console is what the browser routes need from the service. It is an interface
// so the HTTP layer can be tested without a database.

func (h *Handler) setup(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email        string `json:"email"`
		Password     string `json:"password"`
		NameFirst    string `json:"nameFirst"`
		NameLast     string `json:"nameLast"`
		IMAPHost     string `json:"imapHost"`
		IMAPPort     int    `json:"imapPort"`
		IMAPUser     string `json:"imapUser"`
		IMAPPassword string `json:"imapPassword"`
	}
	if !h.decode(w, r, &body) {
		return
	}

	user, err := h.svc.Setup(r.Context(), SetupInput{
		Email: body.Email, Password: body.Password,
		NameFirst: body.NameFirst, NameLast: body.NameLast,
		IMAPHost: body.IMAPHost, IMAPPort: body.IMAPPort,
		IMAPUser: body.IMAPUser, IMAPPassword: body.IMAPPassword,
	})
	switch {
	case errors.Is(err, ErrAlreadySetUp):
		writeError(w, http.StatusConflict, "This server already has an owner. Sign in instead.")
		return
	case err != nil:
		var bad *BadInput
		if errors.As(err, &bad) {
			writeError(w, http.StatusBadRequest, bad.Message)
			return
		}
		h.serverError(w, "setup", err)
		return
	}

	if !h.signIn(w, r, user) {
		return
	}

	// The inbox is empty until something fetches it, and a new owner never runs
	// `plmail imap-import` by hand. Setup is the one moment the stored host, user
	// and password are the ones this person just typed, so the first import starts
	// here (#75). It must not fail the setup: the account is made either way, and a
	// mail server that is down when the form is sent is a retry, not a broken
	// installation.
	if h.Import != nil {
		if err := h.Import(r.Context(), user.ID); err != nil {
			log.Printf("auth: start the first import for user %d: %v", user.ID, err)
		}
	}
	writeJSON(w, http.StatusOK, sessionPayload{User: toUserPayload(user)})
}

// login answers the session cookie or a 401 with a sentence. A wrong password is
// never a 500 and never an empty body.
//
// A password that keeps being wrong is refused with 429 before it is checked, so a
// guess loop slows down and stops instead of costing a password hash per attempt
// for as long as somebody cares to send them.

func (h *Handler) login(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email    string `json:"email"`
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if !h.decode(w, r, &body) {
		return
	}

	// Keyed on the address being guessed at plus the caller, so one locked screen
	// does not lock out the same person signing in from somewhere else, and one
	// caller cannot spread its guesses over many addresses uncounted.
	key := loginKey(body.Email, r)
	if retry, blocked := h.logins.Blocked(key); blocked {
		// The refusal is itself an attempt: a caller that keeps sending while it is
		// refused keeps the wall where it is.
		h.logins.Record(key, true)
		h.tooManyLogins(w, retry)
		return
	}

	user, err := h.svc.Login(r.Context(), LoginInput{Email: body.Email, Password: body.Password, Code: body.Code})
	switch {
	case errors.Is(err, ErrWrongCredentials):
		h.logins.Record(key, true)
		writeError(w, http.StatusUnauthorized, "Wrong email address or password.")
		return
	case errors.Is(err, ErrTwoFactorRequired):
		// The password was right, so this is not a refusal: the screen has to ask
		// for one more field. The flag in the body is what tells it apart.
		h.logins.Record(key, false)
		writeTwoFactorRequired(w, "Enter the code from your authenticator app.")
		return
	case errors.Is(err, ErrWrongCode):
		// The code is a guess like the password, and counted like one.
		h.logins.Record(key, true)
		writeTwoFactorRequired(w, "That code is not valid. Use the next one, or a recovery code.")
		return
	case err != nil:
		h.serverError(w, "login", err)
		return
	}

	// A password that answered is the one the wall was not built for.
	h.logins.Record(key, false)
	if !h.signIn(w, r, user) {
		return
	}
	writeJSON(w, http.StatusOK, sessionPayload{User: toUserPayload(user)})
}

// tooManyLogins is the refusal a guess loop meets. It is 429 and not 401, so a
// client can tell a rate limit from a wrong password, and it carries the wait in
// both the header and the sentence, so a screen can say when to try again.

func (h *Handler) tooManyLogins(w http.ResponseWriter, retry time.Duration) {
	// Rounded up, so a client that waits exactly as long as it was told does not
	// come back a second before the window ends.
	wait := (retry + time.Minute - 1) / time.Minute
	if wait < 1 {
		wait = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())))
	writeError(w, http.StatusTooManyRequests,
		"Too many failed sign-ins. Try again in "+strconv.Itoa(int(wait.Minutes()))+" minutes.")
}

// loginKey is the address being guessed at plus the caller behind the attempt. The
// address is lower-cased and trimmed the way Login compares it, so a differently
// typed one does not buy a fresh set of attempts.

func loginKey(email string, r *http.Request) string {
	return strings.ToLower(strings.TrimSpace(email)) + "|" + clientHost(r)
}

// clientHost is the address the request came from, without its port. A request
// with no address answers a fixed word rather than an empty key, so a test client
// still shares one row.

func clientHost(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// beginTwoFactor answers the enrolment panel: the otpauth URI, the same URI as a
// QR image, and the secret for anyone who types it in by hand.

func (h *Handler) logout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Set-Cookie", ClearedCookie(h.secure(r)))
	w.WriteHeader(http.StatusNoContent)
}

// listAppPasswords is the Settings table. It never carries a secret: only the
// hint, so the owner can tell two credentials apart.
