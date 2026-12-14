package auth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/muava12/pl_mail/server/internal/throttle"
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

type appPasswordPayload struct {
	ID         int32      `json:"id"`
	Name       string     `json:"name"`
	Hint       string     `json:"hint"`
	CreatedAt  time.Time  `json:"createdAt"`
	LastUsedAt *time.Time `json:"lastUsedAt"`
	RevokedAt  *time.Time `json:"revokedAt"`
}

// accountServerPayload is one side of an account as the screen reads it. It never
// carries the password: hasPassword is what the field masks.
type accountServerPayload struct {
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Encryption  string `json:"encryption"`
	Username    string `json:"username"`
	HasPassword bool   `json:"hasPassword"`
}

// accountPayload is one row of the list. `primary` says which account the rest of
// the app reads as the person's own.
type accountPayload struct {
	ID          int32                `json:"id"`
	Label       string               `json:"label"`
	Nickname    string               `json:"nickname,omitempty"`
	Email       string               `json:"email"`
	Primary     bool                 `json:"primary"`
	SortOrder   int                  `json:"sortOrder"`
	AuthType    string               `json:"authType"`
	OAuthName   string               `json:"oauthProvider,omitempty"`
	Protocol    string               `json:"protocol"`
	ColorIndex  int                  `json:"colorIndex"`
	CustomColor string               `json:"customColor,omitempty"`
	Interval    int                  `json:"syncIntervalMinutes"`
	Services    accountFlagsPayload  `json:"services"`
	IMAP        accountServerPayload `json:"imap"`
	SMTP        accountServerPayload `json:"smtp"`
}

// accountFlagsPayload is what the account is switched on for, in the words the
// row's services menu and its status dot read.
type accountFlagsPayload struct {
	Receive  bool `json:"receive"`
	Send     bool `json:"send"`
	Calendar bool `json:"calendar"`
	Contacts bool `json:"contacts"`
	Tasks    bool `json:"tasks"`
}

func toAccountPayload(a AccountSettings) accountPayload {
	return accountPayload{
		ID: a.ID, Label: a.Label, Nickname: a.Nickname, Email: a.Email, Primary: a.IsPrimary,
		SortOrder: a.SortOrder, AuthType: a.AuthType, OAuthName: a.OAuthName, Protocol: a.Protocol,
		ColorIndex: a.ColorIndex, CustomColor: a.CustomColor, Interval: a.Interval,
		Services: accountFlagsPayload{
			Receive: a.Flags.Receive, Send: a.Flags.Send, Calendar: a.Flags.Calendar,
			Contacts: a.Flags.Contacts, Tasks: a.Flags.Tasks,
		},
		IMAP: accountServerPayload(a.IMAP),
		SMTP: accountServerPayload(a.SMTP),
	}
}

// twoFactorStatusPayload is Settings → Security's answer: whether the second step
// is on, and how many recovery codes the account can still use.
type twoFactorStatusPayload struct {
	Enabled                bool `json:"enabled"`
	RecoveryCodesRemaining int  `json:"recoveryCodesRemaining"`
}

// checkPayload is the Test connection answer. A refused login is a 200 with the
// server's own sentence in it, because that answer is the point of the button.
type checkPayload struct {
	IMAP checkOutcomePayload `json:"imap"`
	SMTP checkOutcomePayload `json:"smtp"`
}

type checkOutcomePayload struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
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
func (h *Handler) beginTwoFactor(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}

	enrolment, err := h.svc.BeginTwoFactor(r.Context(), user.ID)
	if err != nil {
		h.formError(w, "begin two-factor enrolment", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"otpauthUrl": enrolment.URL,
		"qr":         enrolment.QR,
		"secret":     enrolment.Secret,
	})
}

// confirmTwoFactor turns the second factor on and answers the recovery codes. That
// answer is the only copy that exists in readable form.
func (h *Handler) confirmTwoFactor(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		Code string `json:"code"`
	}
	if !h.decode(w, r, &body) {
		return
	}

	codes, err := h.svc.ConfirmTwoFactor(r.Context(), user.ID, body.Code)
	if err != nil {
		h.formError(w, "confirm two-factor enrolment", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"recoveryCodes": codes})
}

// twoFactorStatus is what the Security screen draws on load. It never stages
// anything, so a page that asks cannot change the setting it is asking about.
func (h *Handler) twoFactorStatus(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}

	status, err := h.svc.TwoFactorStatus(r.Context(), user.ID)
	if err != nil {
		h.serverError(w, "read two-factor state", err)
		return
	}
	writeJSON(w, http.StatusOK, twoFactorStatusPayload(status))
}

// disableTwoFactor turns the second step off after a current code. It answers the
// state the server now has, so the screen draws an answer instead of assuming one.
func (h *Handler) disableTwoFactor(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		Code string `json:"code"`
	}
	if !h.decode(w, r, &body) {
		return
	}

	switch err := h.svc.DisableTwoFactor(r.Context(), user.ID, body.Code); {
	case errors.Is(err, ErrNoSecondFactor):
		writeError(w, http.StatusConflict, "Two-step sign-in is not on for this account.")
	case err != nil:
		h.formError(w, "disable two-step sign-in", err)
		return
	}
	writeJSON(w, http.StatusOK, twoFactorStatusPayload(TwoFactorStatus{Enabled: false}))
}

// changePassword is the signed-in person's own change. The new hash ends every
// cookie that was minted for the old one, this browser's included, so the route
// mints one for the hash it just wrote: the person stays signed in where they
// stand and every other session stops answering on its next request.
func (h *Handler) changePassword(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}
	if !h.decode(w, r, &body) {
		return
	}

	changed, err := h.svc.ChangePassword(r.Context(), user.ID, body.CurrentPassword, body.NewPassword)
	switch {
	case errors.Is(err, ErrWrongPassword):
		// A 400 and not a 401: the session is fine, the field is not. A 401 here
		// would tell the shell the person is signed out, and draw the login form
		// over a screen that is still signed in.
		writeError(w, http.StatusBadRequest, "That is not your current password.")
		return
	case err != nil:
		h.formError(w, "change password", err)
		return
	}

	if !h.signIn(w, r, changed) {
		return
	}
	writeJSON(w, http.StatusOK, sessionPayload{User: toUserPayload(changed)})
}

// logout clears the cookie. The cookie is the session, so there is no server
// side row to delete; a client that kept a copy still holds it until it expires,
// which is why the TTL is bounded. A reset is the one thing that reaches such a
// copy: the cookie carries a print of the password it was minted for, and the
// next request against a newer hash refuses it (see Sessions.Match).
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

// listAccounts is Settings → Accounts. Every account the signed-in person owns,
// primary first, with each server's host, port and username and whether a password
// is stored. No route answers a password.
func (h *Handler) listAccounts(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	accounts, err := h.svc.Accounts(r.Context(), user.ID)
	if err != nil {
		h.serverError(w, "list accounts", err)
		return
	}
	out := make([]accountPayload, 0, len(accounts))
	for _, a := range accounts {
		out = append(out, toAccountPayload(a))
	}
	writeJSON(w, http.StatusOK, map[string]any{"accounts": out})
}

// accountForm is the add, the edit and the check body. It carries no stored
// secret: an empty password means "keep the one already sealed", and the screen
// only ever sends what a person typed.
type accountForm struct {
	Label    string `json:"label"`
	Email    string `json:"email"`
	IMAPHost string `json:"imapHost"`
	IMAPPort int    `json:"imapPort"`
	// The transport each half asks for: "ssl", "starttls" or "none". Blank is the
	// default for the port, which is what a form saved before this field sent.
	IMAPEncryption string `json:"imapEncryption"`
	IMAPUser       string `json:"imapUsername"`
	IMAPPass       string `json:"imapPassword"`
	SMTPHost       string `json:"smtpHost"`
	SMTPPort       int    `json:"smtpPort"`
	SMTPEncryption string `json:"smtpEncryption"`
	SMTPUser       string `json:"smtpUsername"`
	SMTPPass       string `json:"smtpPassword"`
}

// input maps the form onto the service's own type.
func (f accountForm) input() AccountInput {
	return AccountInput{
		Label: f.Label, Email: f.Email,
		IMAPHost: f.IMAPHost, IMAPPort: f.IMAPPort, IMAPEncryption: f.IMAPEncryption,
		IMAPUser: f.IMAPUser, IMAPPass: f.IMAPPass,
		SMTPHost: f.SMTPHost, SMTPPort: f.SMTPPort, SMTPEncryption: f.SMTPEncryption,
		SMTPUser: f.SMTPUser, SMTPPass: f.SMTPPass,
	}
}

// accountInput reads the add and the edit form.
func (h *Handler) accountInput(w http.ResponseWriter, r *http.Request) (AccountInput, bool) {
	var body accountForm
	if !h.decode(w, r, &body) {
		return AccountInput{}, false
	}
	return body.input(), true
}

// createAccount adds one, then starts the import when it is the person's primary
// account: that is the row the inbox reads, and a new host is the moment it can
// fetch. It is the same call setup makes, so a run already in flight is joined
// rather than started twice.
func (h *Handler) createAccount(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	in, ok := h.accountInput(w, r)
	if !ok {
		return
	}

	account, err := h.svc.CreateAccount(r.Context(), user.ID, in)
	if err != nil {
		h.accountError(w, "create account", err)
		return
	}
	if account.IsPrimary {
		h.startImport(r, user.ID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"account": toAccountPayload(account)})
}

// updateAccount saves the form onto one account this person owns. The primary
// account's save starts the import, the way the IMAP settings save did (#83).
func (h *Handler) updateAccount(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	id, ok := h.accountID(w, r)
	if !ok {
		return
	}
	in, ok := h.accountInput(w, r)
	if !ok {
		return
	}

	account, err := h.svc.UpdateAccount(r.Context(), user.ID, id, in)
	if err != nil {
		h.accountError(w, "update account", err)
		return
	}
	if account.IsPrimary {
		h.startImport(r, user.ID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"account": toAccountPayload(account)})
}

// deleteAccount removes one. The screen asks for confirmation before it calls
// this; the server refuses the last account whatever the screen said.
func (h *Handler) deleteAccount(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	id, ok := h.accountID(w, r)
	if !ok {
		return
	}

	switch err := h.svc.DeleteAccount(r.Context(), user.ID, id); {
	case errors.Is(err, ErrLastAccount):
		writeError(w, http.StatusConflict, "This is your only account. Add another before removing this one.")
	case errors.Is(err, ErrNoSuchAccount):
		writeError(w, http.StatusNotFound, "No such account.")
	case err != nil:
		h.serverError(w, "remove account", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// checkAccount is the Test connection button: it proves the IMAP login and the
// SMTP login against the servers that were typed, before anything is saved. The
// id lets an edit borrow the passwords already stored behind the masked fields.
func (h *Handler) checkAccount(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		accountForm
		// ID names the account an edit is testing, so the check can borrow the
		// passwords already stored behind the masked fields. Zero means a new one.
		ID int32 `json:"id"`
	}
	if !h.decode(w, r, &body) {
		return
	}

	result, err := h.svc.CheckAccount(r.Context(), user.ID, body.ID, body.input())
	if err != nil {
		h.accountError(w, "check account", err)
		return
	}
	writeJSON(w, http.StatusOK, checkPayload{
		IMAP: checkOutcomePayload(result.IMAP),
		SMTP: checkOutcomePayload(result.SMTP),
	})
}

// reorderAccounts is the list's drag, and the two buttons that do the same thing
// from a keyboard (#206). The body is the accounts in the order they now read;
// nothing else about them changes.
func (h *Handler) reorderAccounts(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		IDs []int32 `json:"ids"`
	}
	if !h.decode(w, r, &body) {
		return
	}
	if err := h.svc.ReorderAccounts(r.Context(), user.ID, body.IDs); err != nil {
		h.accountError(w, "reorder accounts", err)
		return
	}
	h.listAccounts(w, r)
}

// setPrimaryAccount makes one account the one new mail is sent from (#206). The
// badge follows this flag and never the position in the list, which is the bug the
// reference's own comment describes: dragging a row used to change the From
// address.
func (h *Handler) setPrimaryAccount(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	id, ok := h.accountID(w, r)
	if !ok {
		return
	}
	account, err := h.svc.SetPrimaryAccount(r.Context(), user.ID, id)
	if err != nil {
		h.accountError(w, "set the primary account", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"account": toAccountPayload(account)})
}

// accountPreferencesForm is the row menus' body (#206): the colour menu, the
// interval menu, the services menu, or several at once. Every field is a pointer,
// so a menu that was not used is a field that was not sent.
type accountPreferencesForm struct {
	ColorIndex  *int    `json:"colorIndex"`
	CustomColor *string `json:"customColor"`
	Interval    *int    `json:"syncIntervalMinutes"`
	Services    *struct {
		Receive  bool `json:"receive"`
		Send     bool `json:"send"`
		Calendar bool `json:"calendar"`
		Contacts bool `json:"contacts"`
		Tasks    bool `json:"tasks"`
	} `json:"services"`
}

// saveAccountPreferences writes the row menus. It answers the account as it now
// reads, so the row repaints from one answer rather than from what it hoped.
func (h *Handler) saveAccountPreferences(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	id, ok := h.accountID(w, r)
	if !ok {
		return
	}
	var body accountPreferencesForm
	if !h.decode(w, r, &body) {
		return
	}
	in := AccountPreferences{ColorIndex: body.ColorIndex, CustomColor: body.CustomColor, Interval: body.Interval}
	if body.Services != nil {
		in.Flags = &AccountFlags{
			Receive: body.Services.Receive, Send: body.Services.Send, Calendar: body.Services.Calendar,
			Contacts: body.Services.Contacts, Tasks: body.Services.Tasks,
		}
	}
	account, err := h.svc.SavePreferences(r.Context(), user.ID, id, in)
	if err != nil {
		h.accountError(w, "save the account's preferences", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"account": toAccountPayload(account)})
}

// aliasPayload is one row of the Aliases subpage.
type aliasPayload struct {
	ID        int32  `json:"id"`
	AccountID int32  `json:"accountId"`
	Address   string `json:"address"`
	Name      string `json:"name,omitempty"`
	Status    string `json:"status"`
}

// listAliases is the Aliases subpage under Mail accounts (#206): every address the
// person's accounts answer as. The reference's page also adds, enables and removes
// them; this server has the read, so the page lists and says what it cannot do yet.
func (h *Handler) listAliases(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	aliases, err := h.svc.Aliases(r.Context(), user.ID)
	if err != nil {
		h.serverError(w, "list the aliases", err)
		return
	}
	out := make([]aliasPayload, 0, len(aliases))
	for _, alias := range aliases {
		out = append(out, aliasPayload{
			ID: alias.ID, AccountID: alias.AccountID, Address: alias.Address,
			Name: alias.Name, Status: alias.Status,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"aliases": out})
}

// accountID reads the {id} of an account route. The path value is a number or the
// route is not one this server answers.
func (h *Handler) accountID(w http.ResponseWriter, r *http.Request) (int32, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 32)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "That is not an account id.")
		return 0, false
	}
	return int32(id), true
}

// accountError maps the sentences the account methods answer with onto statuses.
func (h *Handler) accountError(w http.ResponseWriter, what string, err error) {
	switch {
	case errors.Is(err, ErrNoSuchAccount):
		writeError(w, http.StatusNotFound, "No such account.")
	case errors.Is(err, ErrLastAccount):
		writeError(w, http.StatusConflict, "This is your only account. Add another before removing this one.")
	default:
		var bad *BadInput
		if errors.As(err, &bad) {
			writeError(w, http.StatusBadRequest, bad.Message)
			return
		}
		h.serverError(w, what, err)
	}
}

// startImport asks the server to fill the mailbox, the way setup does. A mail
// server that is down is a retry button, not a failed save.
func (h *Handler) startImport(r *http.Request, userID int32) {
	if h.Import == nil {
		return
	}
	if err := h.Import(r.Context(), userID); err != nil {
		log.Printf("auth: start the import after saving an account for user %d: %v", userID, err)
	}
}

// --- helpers ---

// session reads the cookie and loads the user it names. A cookie for a user that
// no longer exists is no session: the address may have been removed since. A
// cookie minted for a password that has since been replaced is no session either,
// which is what ends every browser session at a reset.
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
