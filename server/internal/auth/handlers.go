package auth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"

	"github.com/muava12/pl_mail/server/internal/throttle"
)

type Console interface {
	SetupNeeded(ctx context.Context) (bool, error)
	Setup(ctx context.Context, in SetupInput) (User, error)
	Login(ctx context.Context, in LoginInput) (User, error)
	BeginTwoFactor(ctx context.Context, userID int32) (TwoFactorEnrolment, error)
	ConfirmTwoFactor(ctx context.Context, userID int32, code string) ([]string, error)
	TwoFactorStatus(ctx context.Context, userID int32) (TwoFactorStatus, error)
	DisableTwoFactor(ctx context.Context, userID int32, code string) error
	ChangePassword(ctx context.Context, userID int32, currentPassword, nextPassword string) (User, error)
	UserByID(ctx context.Context, id int32) (User, error)
	AppPasswords(ctx context.Context, userID int32) ([]AppPassword, error)
	MintAppPassword(ctx context.Context, userID int32, name string) (AppPassword, string, error)
	RevokeAppPassword(ctx context.Context, userID, id int32) error
	Accounts(ctx context.Context, userID int32) ([]AccountSettings, error)
	CreateAccount(ctx context.Context, userID int32, in AccountInput) (AccountSettings, error)
	UpdateAccount(ctx context.Context, userID, id int32, in AccountInput) (AccountSettings, error)
	DeleteAccount(ctx context.Context, userID, id int32) error
	CheckAccount(ctx context.Context, userID, accountID int32, in AccountInput) (CheckResult, error)
	// The list's own controls (#206): its order, the account new mail is sent
	// from, the row menus, and the addresses the Aliases subpage lists.
	ReorderAccounts(ctx context.Context, userID int32, ids []int32) error
	SetPrimaryAccount(ctx context.Context, userID, id int32) (AccountSettings, error)
	SavePreferences(ctx context.Context, userID, id int32, in AccountPreferences) (AccountSettings, error)
	Aliases(ctx context.Context, userID int32) ([]Alias, error)
}

// Handler serves the browser's auth and app-password routes. The JMAP surface
// keeps its own Basic/Bearer auth: a browser has no app password, and a mail
// client has no cookie.

type Handler struct {
	svc      Console
	sessions *Sessions
	maxBody  int64

	// Import starts (or resumes) the import of the signed-in person's account. It
	// is a field and not a Console method because the import is not part of this
	// package: the caller passes imap.Runner.StartForUser, and a test that has no
	// mail server leaves it nil. Setup calls it once it has made the account, and
	// the mail-server save calls it once the settings can actually be used (#83).
	Import func(ctx context.Context, userID int32) error

	// logins is the throttle the sign-in route keeps, and the only route that
	// consults it. An app password never reaches here: the JMAP surface proves one
	// against store.AuthAppPassword, so a throttled browser cannot lock a mail
	// client out of the same mailbox.
	logins *throttle.Gate
}

// NewHandler wires the service and the cookie sealer.

func NewHandler(svc Console, sessions *Sessions) *Handler {
	return &Handler{
		svc:      svc,
		sessions: sessions,
		maxBody:  64 << 10,
		logins:   throttle.New(loginFailures, loginWindow),
	}
}

// Register puts the routes on the server's mux. The paths sit under /api/ so the
// shell's catch-all never answers them with HTML.

func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/auth/session", h.sessionState)
	mux.HandleFunc("POST /api/auth/setup", h.setup)
	mux.HandleFunc("POST /api/auth/login", h.login)
	mux.HandleFunc("POST /api/auth/logout", h.logout)
	// Enrolment for a person who is already signed in: the QR, then the code that
	// proves it, then the recovery codes. Sign-in itself takes the code on
	// /api/auth/login, because a second factor is part of the login answer and not
	// a session of its own.
	mux.HandleFunc("POST /api/two-factor/begin", h.beginTwoFactor)
	mux.HandleFunc("POST /api/two-factor/confirm", h.confirmTwoFactor)
	// Settings → Security (#133): the state the screen reads on load, the disable
	// that needs a current code, and the password change. The state is its own
	// route because Begin stages a secret and clears a confirmation, so asking it
	// whether the factor is on would switch it off.
	mux.HandleFunc("GET /api/auth/twofactor", h.twoFactorStatus)
	mux.HandleFunc("DELETE /api/auth/twofactor", h.disableTwoFactor)
	mux.HandleFunc("POST /api/auth/password", h.changePassword)
	mux.HandleFunc("GET /api/app-passwords", h.listAppPasswords)
	mux.HandleFunc("POST /api/app-passwords", h.mintAppPassword)
	mux.HandleFunc("DELETE /api/app-passwords/{id}", h.revokeAppPassword)
	// Settings → Accounts (#93). One family of routes for the accounts a person
	// owns: the list, the add, the edit, the removal, and the connection test that
	// runs before a save. It replaces the single IMAP settings pair, so a screen
	// that edits one account and a screen that edits any of them cannot disagree.
	mux.HandleFunc("GET /api/accounts", h.listAccounts)
	mux.HandleFunc("POST /api/accounts", h.createAccount)
	mux.HandleFunc("PUT /api/accounts/{id}", h.updateAccount)
	mux.HandleFunc("DELETE /api/accounts/{id}", h.deleteAccount)
	mux.HandleFunc("POST /api/accounts/check", h.checkAccount)
	// The list's own controls (#206): the order it was dragged into, the account
	// new mail is sent from, the row menus (colour, interval, services), and the
	// addresses the Aliases subpage lists.
	mux.HandleFunc("POST /api/accounts/reorder", h.reorderAccounts)
	mux.HandleFunc("POST /api/accounts/{id}/primary", h.setPrimaryAccount)
	mux.HandleFunc("PUT /api/accounts/{id}/preferences", h.saveAccountPreferences)
	mux.HandleFunc("GET /api/accounts/aliases", h.listAliases)
}

// --- payloads ---

type userPayload struct {
	ID        int32  `json:"id"`
	Email     string `json:"email"`
	NameFirst string `json:"nameFirst"`
	NameLast  string `json:"nameLast"`
}

type sessionPayload struct {
	SetupRequired bool         `json:"setupRequired"`
	User          *userPayload `json:"user"`
}

func toUserPayload(u User) *userPayload {
	return &userPayload{ID: u.ID, Email: u.Email, NameFirst: u.NameFirst, NameLast: u.NameLast}
}

// --- routes ---

// sessionState is what the React shell asks before it draws anything: does this
// installation need its first user, and is this browser signed in.

func (h *Handler) sessionState(w http.ResponseWriter, r *http.Request) {
	needed, err := h.svc.SetupNeeded(r.Context())
	if err != nil {
		h.serverError(w, "session state", err)
		return
	}
	out := sessionPayload{SetupRequired: needed}
	if !needed {
		if user, ok := h.session(r); ok {
			out.User = toUserPayload(user)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// setup creates the first user and signs them in. It answers 409 once the
// installation has an owner, whatever the body says.

func (h *Handler) session(r *http.Request) (User, bool) {
	cookie, err := r.Cookie(CookieName)
	if err != nil {
		return User{}, false
	}
	sess, err := h.sessions.Open(cookie.Value)
	if err != nil {
		return User{}, false
	}
	user, err := h.svc.UserByID(r.Context(), sess.UserID)
	if err != nil {
		if !errors.Is(err, ErrNoUser) {
			log.Printf("auth: load session user %d: %v", sess.UserID, err)
		}
		return User{}, false
	}
	if !h.sessions.Match(sess, user.PasswordHash) {
		return User{}, false
	}
	return user, true
}

// requireUser answers 401 itself when there is no session, so a route body can
// return early without repeating the message.

func (h *Handler) requireUser(w http.ResponseWriter, r *http.Request) (User, bool) {
	user, ok := h.session(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "Sign in first.")
	}
	return user, ok
}

func (h *Handler) signIn(w http.ResponseWriter, r *http.Request, user User) bool {
	cookie, err := h.sessions.Cookie(h.sessions.New(user.ID, user.Email, user.PasswordHash), h.secure(r))
	if err != nil {
		h.serverError(w, "sign in", err)
		return false
	}
	w.Header().Set("Set-Cookie", cookie)
	return true
}

// secure marks the cookie Secure whenever the browser reached us over TLS,
// including behind a proxy that terminates it.

func (h *Handler) secure(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") || tlsFromEnv()
}

// decode reads a JSON body. Every state-changing route demands
// Content-Type: application/json, which a cross-site form post cannot send, so
// SameSite=Lax is not the only thing standing between a page and a minted
// credential.

func (h *Handler) decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		writeError(w, http.StatusUnsupportedMediaType, "Send application/json.")
		return false
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, h.maxBody))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, "That request is too large.")
		return false
	}
	if err := json.Unmarshal(body, dst); err != nil {
		writeError(w, http.StatusBadRequest, "That request is not JSON this server reads.")
		return false
	}
	return true
}

// formError answers a route whose failure a person can act on: a message from the
// service is shown as it is, and anything else is a 500 with the log entry.

func (h *Handler) formError(w http.ResponseWriter, what string, err error) {
	var bad *BadInput
	switch {
	case errors.As(err, &bad):
		writeError(w, http.StatusBadRequest, bad.Message)
	case errors.Is(err, ErrWrongCode):
		writeError(w, http.StatusBadRequest, "That code is not valid. Check the clock on your phone and use the next one.")
	default:
		h.serverError(w, what, err)
	}
}

// writeTwoFactorRequired answers a login that still needs its second factor. The
// flag is the difference between "ask for a code" and "you are not welcome"
// behind an otherwise identical 401.

func writeTwoFactorRequired(w http.ResponseWriter, message string) {
	writeJSON(w, http.StatusUnauthorized, map[string]any{"error": message, "twoFactorRequired": true})
}

func (h *Handler) serverError(w http.ResponseWriter, what string, err error) {
	log.Printf("auth: %s: %v", what, err)
	writeError(w, http.StatusInternalServerError, "The server could not finish that. Try again.")
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		log.Printf("auth: write response: %v", err)
	}
}
