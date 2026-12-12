package auth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Console is what the browser routes need from the service. It is an interface
// so the HTTP layer can be tested without a database.
type Console interface {
	SetupNeeded(ctx context.Context) (bool, error)
	Setup(ctx context.Context, in SetupInput) (User, error)
	Login(ctx context.Context, email, password string) (User, error)
	UserByID(ctx context.Context, id int32) (User, error)
	AppPasswords(ctx context.Context, userID int32) ([]AppPassword, error)
	MintAppPassword(ctx context.Context, userID int32, name string) (AppPassword, string, error)
	RevokeAppPassword(ctx context.Context, userID, id int32) error
	MailServer(ctx context.Context, userID int32) (MailServer, error)
	SaveMailServer(ctx context.Context, userID int32, in MailServerInput) (MailServer, error)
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
}

// NewHandler wires the service and the cookie sealer.
func NewHandler(svc Console, sessions *Sessions) *Handler {
	return &Handler{svc: svc, sessions: sessions, maxBody: 64 << 10}
}

// Register puts the routes on the server's mux. The paths sit under /api/ so the
// shell's catch-all never answers them with HTML.
func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/auth/session", h.sessionState)
	mux.HandleFunc("POST /api/auth/setup", h.setup)
	mux.HandleFunc("POST /api/auth/login", h.login)
	mux.HandleFunc("POST /api/auth/logout", h.logout)
	mux.HandleFunc("GET /api/app-passwords", h.listAppPasswords)
	mux.HandleFunc("POST /api/app-passwords", h.mintAppPassword)
	mux.HandleFunc("DELETE /api/app-passwords/{id}", h.revokeAppPassword)
	mux.HandleFunc("GET /api/account/imap", h.getMailServer)
	mux.HandleFunc("POST /api/account/imap", h.saveMailServer)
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

type appPasswordPayload struct {
	ID         int32      `json:"id"`
	Name       string     `json:"name"`
	Hint       string     `json:"hint"`
	CreatedAt  time.Time  `json:"createdAt"`
	LastUsedAt *time.Time `json:"lastUsedAt"`
	RevokedAt  *time.Time `json:"revokedAt"`
}

// mailServerPayload is the settings screen's answer. It never carries the
// password: hasPassword is what the field masks.
type mailServerPayload struct {
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Username    string `json:"username"`
	HasPassword bool   `json:"hasPassword"`
}

func toMailServerPayload(m MailServer) mailServerPayload {
	return mailServerPayload{Host: m.Host, Port: m.Port, Username: m.Username, HasPassword: m.HasPassword}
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
func (h *Handler) login(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if !h.decode(w, r, &body) {
		return
	}

	user, err := h.svc.Login(r.Context(), body.Email, body.Password)
	if errors.Is(err, ErrWrongCredentials) {
		writeError(w, http.StatusUnauthorized, "Wrong email address or password.")
		return
	}
	if err != nil {
		h.serverError(w, "login", err)
		return
	}

	if !h.signIn(w, r, user) {
		return
	}
	writeJSON(w, http.StatusOK, sessionPayload{User: toUserPayload(user)})
}

// logout clears the cookie. The cookie is the session, so there is no server
// side row to delete; a client that kept a copy still holds it until it expires,
// which is why the TTL is bounded.
func (h *Handler) logout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Set-Cookie", ClearedCookie(h.secure(r)))
	w.WriteHeader(http.StatusNoContent)
}

// listAppPasswords is the Settings table. It never carries a secret: only the
// hint, so the owner can tell two credentials apart.
func (h *Handler) listAppPasswords(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	tokens, err := h.svc.AppPasswords(r.Context(), user.ID)
	if err != nil {
		h.serverError(w, "list app passwords", err)
		return
	}
	out := make([]appPasswordPayload, 0, len(tokens))
	for _, t := range tokens {
		out = append(out, appPasswordPayload(t))
	}
	writeJSON(w, http.StatusOK, map[string]any{"appPasswords": out})
}

// mintAppPassword answers with the secret exactly once. Nothing stores it, so the
// response is the only copy a person ever gets.
func (h *Handler) mintAppPassword(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if !h.decode(w, r, &body) {
		return
	}

	token, secret, err := h.svc.MintAppPassword(r.Context(), user.ID, body.Name)
	if err != nil {
		h.serverError(w, "mint app password", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"appPassword": appPasswordPayload(token),
		"secret":      secret,
	})
}

// revokeAppPassword ends one credential. A second revoke is a 404: the screen
// shows revoked rows, and revoking one again is not a state change.
func (h *Handler) revokeAppPassword(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 32)
	if err != nil {
		writeError(w, http.StatusBadRequest, "That is not an app password id.")
		return
	}

	switch err := h.svc.RevokeAppPassword(r.Context(), user.ID, int32(id)); {
	case errors.Is(err, ErrNoSuchToken):
		writeError(w, http.StatusNotFound, "No such app password, or already revoked.")
	case err != nil:
		h.serverError(w, "revoke app password", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// getMailServer is what the settings screen and the inbox prompt read. An account
// that never stored a host answers host "", and that is the state the screen and
// the prompt exist for.
func (h *Handler) getMailServer(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	server, err := h.svc.MailServer(r.Context(), user.ID)
	switch {
	case errors.Is(err, ErrNoMailAccount):
		writeError(w, http.StatusNotFound, "This server has no mail account for you.")
	case err != nil:
		h.serverError(w, "read the mail server", err)
	default:
		writeJSON(w, http.StatusOK, toMailServerPayload(server))
	}
}

// saveMailServer stores the form and then starts the import, the way setup does.
// The import goes through the same call POST /api/mail/import makes, so it resumes
// from the ledger instead of starting over, and a mail server that is down is a
// retry button and not a lost save.
func (h *Handler) saveMailServer(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		Host     string `json:"host"`
		Port     int    `json:"port"`
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !h.decode(w, r, &body) {
		return
	}

	server, err := h.svc.SaveMailServer(r.Context(), user.ID, MailServerInput{
		Host: body.Host, Port: body.Port, Username: body.Username, Password: body.Password,
	})
	switch {
	case errors.Is(err, ErrNoMailAccount):
		writeError(w, http.StatusNotFound, "This server has no mail account for you.")
		return
	case err != nil:
		var bad *BadInput
		if errors.As(err, &bad) {
			writeError(w, http.StatusBadRequest, bad.Message)
			return
		}
		h.serverError(w, "save the mail server", err)
		return
	}

	if h.Import != nil {
		if err := h.Import(r.Context(), user.ID); err != nil {
			log.Printf("auth: start the import after saving the mail server for user %d: %v", user.ID, err)
		}
	}
	writeJSON(w, http.StatusOK, toMailServerPayload(server))
}

// --- helpers ---

// session reads the cookie and loads the user it names. A cookie for a user that
// no longer exists is no session: the address may have been removed since.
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
	cookie, err := h.sessions.Cookie(h.sessions.New(user.ID, user.Email), h.secure(r))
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
