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

	"github.com/muava12/pl_mail/server/internal/enc"
	"github.com/muava12/pl_mail/server/internal/imap"
	"github.com/muava12/pl_mail/server/internal/smtp"
	"github.com/muava12/pl_mail/server/internal/store"
)

// Source is the persistence this package needs. The statements themselves live in
// internal/store, so a schema change lands in one package; this is the list of them
// this package calls, and nothing else.
//
// *store.Store satisfies it. A test can pass a fake, which is what keeps the HTTP
// routes free of a database.
type Source interface {
	// The user row and first-run setup.
	HasUser(ctx context.Context) (bool, error)
	Owner(ctx context.Context, in store.OwnerInput) (store.UserRow, error)
	UserByEmail(ctx context.Context, email string) (store.UserRow, error)
	UserByID(ctx context.Context, id int32) (store.UserRow, error)
	StampLogin(ctx context.Context, userID int32) error
	ChangeUserPassword(ctx context.Context, userID int32, oldHash, newHash string) (bool, error)
	ResetPassword(ctx context.Context, email, newHash string) (store.Reset, error)

	// The credentials a person mints, revokes and signs in with.
	AppPasswordRows(ctx context.Context, userID int32) ([]store.AppPasswordRow, error)
	AddAppPassword(ctx context.Context, userID int32, in store.NewAppPassword) (store.AppPasswordRow, error)
	RevokeAppPassword(ctx context.Context, userID, id int32) (bool, error)

	// Settings → Accounts.
	SettingsAccounts(ctx context.Context, userID int32) ([]store.AccountSettings, error)
	SettingsAccount(ctx context.Context, userID, id int32) (store.AccountSettings, error)
	AccountsByUser(ctx context.Context, userID int32) ([]store.Account, error)
	InsertAccount(ctx context.Context, userID int32, in store.AccountWrite) (int32, error)
	UpdateAccount(ctx context.Context, userID, id int32, in store.AccountWrite) (bool, error)
	DeleteAccount(ctx context.Context, userID, id int32) error
	AccountSecrets(ctx context.Context, userID, id int32) (sealedIMAP, sealedSMTP *string, err error)
	ReorderAccounts(ctx context.Context, userID int32, ids []int32) error
	SetPrimaryAccount(ctx context.Context, userID, id int32) error
	SaveAccountPreferences(ctx context.Context, userID, id int32, in store.AccountPreferences) (bool, error)
	SettingsAliases(ctx context.Context, userID int32) ([]store.AliasRow, error)

	// The second factor on the user row.
	TwoFactorState(ctx context.Context, userID int32) (store.TwoFactorRow, error)
	StageTwoFactor(ctx context.Context, userID int32, sealedSecret string) error
	ConfirmTwoFactor(ctx context.Context, userID int32, sealedSecret, codesJSON string) (bool, error)
	ClearTwoFactor(ctx context.Context, userID int32) (bool, error)
	SpendTOTPStep(ctx context.Context, userID int32, step int64) (bool, error)
	SpendRecoveryCode(ctx context.Context, userID int32, digest string) (bool, error)
}

// sourceOrNil is the compile-time proof that the store implements what this package
// asks for: a method added to one side without the other fails here, not at boot.
var _ Source = (*store.Store)(nil)

// userOf maps a store row onto the user this package answers with.
func userOf(row store.UserRow) User {
	return User{
		ID:           row.ID,
		Email:        row.Email,
		NameFirst:    row.NameFirst,
		NameLast:     row.NameLast,
		PasswordHash: row.PasswordHash,
	}
}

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
	src Source

	// The two logins a Test connection button proves (#93). A nil field means the
	// real transport, so a test can answer them without a mail server.
	imapCheck func(ctx context.Context, addr, username, password string, enc imap.Encryption) error
	smtpCheck func(ctx context.Context, cfg smtp.Config) error
}

// NewService wraps the store: the rules of this package over the queries of the
// store package.
func NewService(src Source) *Service { return &Service{src: src} }

// SetupNeeded reports whether this installation has no account yet, which is
// what makes the web app offer the setup form.
func (s *Service) SetupNeeded(ctx context.Context) (bool, error) {
	exists, err := s.src.HasUser(ctx)
	if err != nil {
		return false, err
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

	row, err := s.src.Owner(ctx, store.OwnerInput{
		Email:              in.Email,
		PasswordHash:       hash,
		NameFirst:          in.NameFirst,
		NameLast:           in.NameLast,
		IMAPEmail:          in.Email,
		IMAPUser:           in.IMAPUser,
		IMAPHost:           in.IMAPHost,
		IMAPPort:           port,
		SealedIMAPPassword: sealed,
	})
	if errors.Is(err, store.ErrAlreadySetUp) {
		return User{}, ErrAlreadySetUp
	}
	if err != nil {
		return User{}, err
	}
	return userOf(row), nil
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
	row, err := s.src.UserByEmail(ctx, in.Email)
	if errors.Is(err, store.ErrNoUser) {
		_ = VerifyPassword(dummyHash(), in.Password)
		return User{}, ErrWrongCredentials
	}
	if err != nil {
		return User{}, err
	}
	user, hash := userOf(row), row.PasswordHash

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

	if err := s.src.StampLogin(ctx, user.ID); err != nil {
		return User{}, err
	}
	return user, nil
}

// UserByID loads the user a session cookie names, so a deleted row or a renamed
// address is noticed on the next request instead of at the next login. The
// password hash comes with it, because the cookie is only a session while that
// hash is the one it was minted for.
func (s *Service) UserByID(ctx context.Context, id int32) (User, error) {
	row, err := s.src.UserByID(ctx, id)
	if errors.Is(err, store.ErrNoUser) {
		return User{}, ErrNoUser
	}
	if err != nil {
		return User{}, err
	}
	return userOf(row), nil
}

// UserByEmail loads the user an operator names on the command line, so a token
// can be minted for a row without a browser. The address is compared the way
// Login compares it, case-insensitively, because that is the address a person
// types. A deleted or unknown row answers ErrNoUser, which is the subcommand's
// refusal.
func (s *Service) UserByEmail(ctx context.Context, email string) (User, error) {
	row, err := s.src.UserByEmail(ctx, email)
	if errors.Is(err, store.ErrNoUser) {
		return User{}, ErrNoUser
	}
	if err != nil {
		return User{}, err
	}
	return userOf(row), nil
}

// AppPasswords lists every credential of the user, revoked ones included: a
// revocation is history the screen shows, not a row that disappears.
func (s *Service) AppPasswords(ctx context.Context, userID int32) ([]AppPassword, error) {
	rows, err := s.src.AppPasswordRows(ctx, userID)
	if err != nil {
		return nil, err
	}

	out := make([]AppPassword, 0, len(rows))
	for _, row := range rows {
		out = append(out, appPasswordOf(row))
	}
	return out, nil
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

	row, err := s.src.AddAppPassword(ctx, userID, store.NewAppPassword{
		Name:      name,
		Hint:      secret[len(AppPasswordPrefix) : len(AppPasswordPrefix)+6],
		TokenHash: HashAppPassword(secret),
	})
	if err != nil {
		return AppPassword{}, "", err
	}
	return appPasswordOf(row), secret, nil
}

// AppPasswordPrefix marks our own credentials, so a leaked one is greppable and
// the JMAP authenticator can tell an app password from a JWT by inspection.
const AppPasswordPrefix = "plmail_"

// RevokeAppPassword ends one credential. The row stays, with revoked_at set:
// store.AuthAppPassword refuses a revoked token, and the screen still shows what
// was ended and when.
func (s *Service) RevokeAppPassword(ctx context.Context, userID, id int32) error {
	revoked, err := s.src.RevokeAppPassword(ctx, userID, id)
	if err != nil {
		return err
	}
	if !revoked {
		return ErrNoSuchToken
	}
	return nil
}

// appPasswordOf maps a store row onto the list a screen reads.
func appPasswordOf(row store.AppPasswordRow) AppPassword {
	return AppPassword{
		ID:         row.ID,
		Name:       row.Name,
		Hint:       row.Hint,
		CreatedAt:  row.CreatedAt,
		LastUsedAt: row.LastUsedAt,
		RevokedAt:  row.RevokedAt,
	}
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
