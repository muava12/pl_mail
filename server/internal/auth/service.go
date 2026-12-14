package auth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/muava12/pl_mail/server/internal/enc"
	"github.com/muava12/pl_mail/server/internal/smtp"
)

// DB is the slice of pgx this package needs. A pool and a transaction both
// satisfy it, so the tests can drive the same code inside a rollback.
type DB interface {
	Begin(ctx context.Context) (pgx.Tx, error)
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// setupLockClass is the advisory-lock class that serialises first-run setup. Two
// operators who submit the form at the same moment must not both win.
const setupLockClass int32 = 8302

// Sentinel errors a caller maps to an HTTP status. BadInput carries a sentence a
// person reads, so the screen can say what to fix instead of "400".
var (
	ErrAlreadySetUp     = errors.New("setup is already done")
	ErrWrongCredentials = errors.New("wrong email or password")
	ErrNoSuchToken      = errors.New("no such app password")
	ErrNoUser           = errors.New("no such user")

	// ErrTwoFactorRequired is the password being right and the second factor not
	// presented yet. It is its own answer because the screen has to ask for one
	// more field, which is not the same as being refused.
	ErrTwoFactorRequired = errors.New("a second factor is required")

	// ErrWrongCode is a second factor that did not check out: the wrong six
	// digits, a code already spent, or a recovery code already used.
	ErrWrongCode = errors.New("that code is not valid")
)

// BadInput is a form error. Message is shown to the person, so it says what to
// change and never what the server saw.
type BadInput struct{ Message string }

func (e *BadInput) Error() string { return e.Message }

// User is the row the session names. PasswordHash is filled by the two lookups
// that decide a login or check a cookie, and is empty elsewhere: a user read for
// a screen has no use for it.
type User struct {
	ID           int32
	Email        string
	NameFirst    string
	NameLast     string
	PasswordHash string
}

// LoginInput is one sign-in: the password, and the second factor when the account
// has one. Code is the TOTP code or a recovery code, and the account's own state
// decides which of the two a login needs.
type LoginInput struct {
	Email    string
	Password string
	Code     string
}

// SetupInput is the first-run form: one person, one mail account.
type SetupInput struct {
	Email        string
	Password     string
	NameFirst    string
	NameLast     string
	IMAPHost     string
	IMAPPort     int
	IMAPUser     string
	IMAPPassword string
}

// AppPassword is one row of the Settings list. The secret is never a field: it
// exists once, in the answer that minted it.
type AppPassword struct {
	ID         int32
	Name       string
	Hint       string
	CreatedAt  time.Time
	LastUsedAt *time.Time
	RevokedAt  *time.Time
}

// Service answers the three jobs in this slice against the frozen schema.
type Service struct {
	db DB

	// The two logins a Test connection button proves (#93). A nil field means the
	// real transport, so a test can answer them without a mail server.
	imapCheck func(ctx context.Context, addr, username, password string) error
	smtpCheck func(ctx context.Context, cfg smtp.Config) error
}

// NewService wraps the pool.
func NewService(db DB) *Service { return &Service{db: db} }

// SetupNeeded reports whether this installation has no account yet, which is
// what makes the web app offer the setup form.
func (s *Service) SetupNeeded(ctx context.Context) (bool, error) {
	var exists bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM "user" WHERE deleted_at IS NULL)`).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("setup status: %w", err)
	}
	return !exists, nil
}

// Setup creates the first user and their primary account, then answers the user
// so the caller can sign them in. A second call refuses: the installation has an
// owner, and a public form that can add another one would hand out the mailbox.
//
// The whole thing runs under one advisory lock and one transaction, so the check
// and the two inserts cannot be separated by a second request.
func (s *Service) Setup(ctx context.Context, in SetupInput) (User, error) {
	in.Email = strings.TrimSpace(in.Email)
	in.NameFirst = strings.TrimSpace(in.NameFirst)
	in.NameLast = strings.TrimSpace(in.NameLast)
	in.IMAPHost = strings.TrimSpace(in.IMAPHost)
	in.IMAPUser = strings.TrimSpace(in.IMAPUser)

	switch {
	case in.Email == "" || !strings.Contains(in.Email, "@"):
		return User{}, &BadInput{"Enter the email address of the account you want to read."}
	case in.NameFirst == "":
		return User{}, &BadInput{"Enter your first name."}
	case len(in.Password) < MinPasswordLen:
		return User{}, &BadInput{fmt.Sprintf("Use a password of at least %d characters.", MinPasswordLen)}
	case in.IMAPUser == "":
		return User{}, &BadInput{"Enter the username the mail server knows you by."}
	}

	hash, err := HashPassword(in.Password)
	if err != nil {
		return User{}, err
	}

	sealed, err := sealAccountPassword(in.IMAPPassword)
	if err != nil {
		return User{}, err
	}

	var port *int
	if in.IMAPPort > 0 {
		p := in.IMAPPort
		port = &p
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return User{}, fmt.Errorf("begin setup: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1, 0)`, setupLockClass); err != nil {
		return User{}, fmt.Errorf("setup lock: %w", err)
	}
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM "user")`).Scan(&exists); err != nil {
		return User{}, fmt.Errorf("setup status: %w", err)
	}
	if exists {
		return User{}, ErrAlreadySetUp
	}

	var user User
	err = tx.QueryRow(ctx, `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, $2, $3, $4, now(), now())
		RETURNING id, email, name_first, name_last`,
		in.Email, hash, in.NameFirst, in.NameLast).Scan(&user.ID, &user.Email, &user.NameFirst, &user.NameLast)
	if err != nil {
		return User{}, fmt.Errorf("insert user: %w", err)
	}
	// The hash that was just written travels with the user, so the session setup
	// mints is bound to it exactly as a login's is.
	user.PasswordHash = hash

	_, err = tx.Exec(ctx, `
		INSERT INTO account (username, email, auth_type, password, imap_host, imap_port,
		                     created_at, updated_at, usr_id, is_primary, graph_delta_links,
		                     incoming_protocol)
		VALUES ($1, $2, 'password', $3, NULLIF($4, ''), $5, now(), now(), $6, true, '{}'::json, 'imap')`,
		in.IMAPUser, in.Email, sealed, in.IMAPHost, port, user.ID)
	if err != nil {
		return User{}, fmt.Errorf("insert account: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return User{}, fmt.Errorf("commit setup: %w", err)
	}
	return user, nil
}

// sealAccountPassword encrypts the IMAP password with APP_ENCRYPTION_KEY, the
// format the reference reads (Encryptor.php). An empty password stays NULL: a
// server that wants none is legitimate, and enc would store an empty box.
func sealAccountPassword(password string) (string, error) {
	if password == "" {
		return "", nil
	}
	key, err := enc.KeyFromEnv()
	if err != nil {
		return "", &BadInput{"The server needs APP_ENCRYPTION_KEY set before it can store a mail password."}
	}
	sealed, err := enc.Seal(password, key)
	if err != nil {
		return "", fmt.Errorf("encrypt account password: %w", err)
	}
	return sealed, nil
}

// dummyHash gives a failed lookup the same cost as a failed password, so the
// answer time does not say whether an address has an account.
var dummyHash = sync.OnceValue(func() string {
	h, err := HashPassword("plmail-no-such-user")
	if err != nil {
		return ""
	}
	return h
})

// Login verifies a password and, for an account that has one, a second factor,
// then answers the user they belong to.
//
// The password is checked first and the code second, so a code is only ever
// compared against an account whose password has already been proved. A nil
// second factor is no second factor: an app password or a mail client never
// reaches this function at all (see store.AuthAppPassword), which is why TOTP here
// cannot lock an IMAP or JMAP client out.
func (s *Service) Login(ctx context.Context, in LoginInput) (User, error) {
	var (
		user User
		hash string
	)
	err := s.db.QueryRow(ctx, `
		SELECT id, email, name_first, name_last, password
		FROM "user"
		WHERE lower(email) = lower($1) AND deleted_at IS NULL
		LIMIT 1`, strings.TrimSpace(in.Email)).
		Scan(&user.ID, &user.Email, &user.NameFirst, &user.NameLast, &hash)
	if errors.Is(err, pgx.ErrNoRows) {
		_ = VerifyPassword(dummyHash(), in.Password)
		return User{}, ErrWrongCredentials
	}
	if err != nil {
		return User{}, fmt.Errorf("find user: %w", err)
	}

	if verr := VerifyPassword(hash, in.Password); verr != nil {
		if errors.Is(verr, ErrWrongPassword) {
			return User{}, ErrWrongCredentials
		}
		// An unreadable hash is a server problem, not a wrong password, and it
		// must not read as one.
		return User{}, fmt.Errorf("login %s: %w", user.Email, verr)
	}

	second, err := s.twoFactorState(ctx, user.ID)
	if err != nil {
		return User{}, err
	}
	if err := s.checkSecondFactor(ctx, user.ID, second, in.Code); err != nil {
		return User{}, err
	}
	// Only a verified password travels with the user: the session it mints is
	// bound to the hash that just answered.
	user.PasswordHash = hash

	if _, err := s.db.Exec(ctx, `UPDATE "user" SET last_login = now() WHERE id = $1`, user.ID); err != nil {
		return User{}, fmt.Errorf("stamp last_login: %w", err)
	}
	return user, nil
}

// UserByID loads the user a session cookie names, so a deleted row or a renamed
// address is noticed on the next request instead of at the next login. The
// password hash comes with it, because the cookie is only a session while that
// hash is the one it was minted for.
func (s *Service) UserByID(ctx context.Context, id int32) (User, error) {
	var user User
	err := s.db.QueryRow(ctx, `
		SELECT id, email, name_first, name_last, password FROM "user"
		WHERE id = $1 AND deleted_at IS NULL`, id).
		Scan(&user.ID, &user.Email, &user.NameFirst, &user.NameLast, &user.PasswordHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrNoUser
	}
	if err != nil {
		return User{}, fmt.Errorf("load user: %w", err)
	}
	return user, nil
}

// UserByEmail loads the user an operator names on the command line, so a token
// can be minted for a row without a browser. The address is compared the way
// Login compares it, case-insensitively, because that is the address a person
// types. A deleted or unknown row answers ErrNoUser, which is the subcommand's
// refusal.
func (s *Service) UserByEmail(ctx context.Context, email string) (User, error) {
	var user User
	err := s.db.QueryRow(ctx, `
		SELECT id, email, name_first, name_last, password FROM "user"
		WHERE lower(email) = lower($1) AND deleted_at IS NULL
		LIMIT 1`, strings.TrimSpace(email)).
		Scan(&user.ID, &user.Email, &user.NameFirst, &user.NameLast, &user.PasswordHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrNoUser
	}
	if err != nil {
		return User{}, fmt.Errorf("find user by address: %w", err)
	}
	return user, nil
}

// AppPasswords lists every credential of the user, revoked ones included: a
// revocation is history the screen shows, not a row that disappears.
func (s *Service) AppPasswords(ctx context.Context, userID int32) ([]AppPassword, error) {
	rows, err := s.db.Query(ctx, `
		SELECT id, name, hint, created_at, last_used_at, revoked_at
		FROM api_token WHERE usr_id = $1 ORDER BY created_at DESC, id DESC`, userID)
	if err != nil {
		return nil, fmt.Errorf("list app passwords: %w", err)
	}
	defer rows.Close()

	var out []AppPassword
	for rows.Next() {
		var t AppPassword
		if err := rows.Scan(&t.ID, &t.Name, &t.Hint, &t.CreatedAt, &t.LastUsedAt, &t.RevokedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// MintAppPassword creates a credential and answers it with the one and only copy
// of the secret. Nothing stores the secret: the row keeps the SHA-256 digest and
// a six-character hint, so a lost secret is replaced, not recovered.
func (s *Service) MintAppPassword(ctx context.Context, userID int32, name string) (AppPassword, string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "App password"
	}
	if len(name) > 100 {
		name = name[:100]
	}

	secret, err := newSecret()
	if err != nil {
		return AppPassword{}, "", err
	}

	out := AppPassword{Name: name, Hint: secret[len(AppPasswordPrefix) : len(AppPasswordPrefix)+6]}
	err = s.db.QueryRow(ctx, `
		INSERT INTO api_token (name, token_hash, hint, created_at, updated_at, usr_id)
		VALUES ($1, $2, $3, now(), now(), $4)
		RETURNING id, created_at`, name, HashAppPassword(secret), out.Hint, userID).
		Scan(&out.ID, &out.CreatedAt)
	if err != nil {
		return AppPassword{}, "", fmt.Errorf("insert app password: %w", err)
	}
	return out, secret, nil
}

// AppPasswordPrefix marks our own credentials, so a leaked one is greppable and
// the JMAP authenticator can tell an app password from a JWT by inspection.
const AppPasswordPrefix = "plmail_"

// RevokeAppPassword ends one credential. The row stays, with revoked_at set:
// store.AuthAppPassword refuses a revoked token, and the screen still shows what
// was ended and when.
func (s *Service) RevokeAppPassword(ctx context.Context, userID, id int32) error {
	tag, err := s.db.Exec(ctx, `
		UPDATE api_token SET revoked_at = now(), updated_at = now()
		WHERE id = $1 AND usr_id = $2 AND revoked_at IS NULL`, id, userID)
	if err != nil {
		return fmt.Errorf("revoke app password: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNoSuchToken
	}
	return nil
}

// newSecret is the credential itself: 32 bytes of CSPRNG output behind the
// prefix, the same shape ApiToken::create mints.
func newSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("app password secret: %w", err)
	}
	return AppPasswordPrefix + hex.EncodeToString(b), nil
}
