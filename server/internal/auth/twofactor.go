package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	qrcode "github.com/skip2/go-qrcode"

	"github.com/muava12/pl_mail/server/internal/enc"
	"github.com/muava12/pl_mail/server/internal/store"
)

// TwoFactorEnrolment is what the enrolment panel shows: the URI to hand to an
// authenticator app, the same URI as a QR image, and the secret for anyone who
// types it in by hand.
type TwoFactorEnrolment struct {
	// Secret is the base32 secret, the part a person types when they cannot scan.
	Secret string
	// URL is the otpauth:// URI the QR encodes.
	URL string
	// QR is a data URI holding a PNG of URL, drawn here rather than in the browser:
	// the image is the secret, and the screen that shows it should not have to
	// carry a QR encoder to stay honest.
	QR string
}

// twoFactorRow is the second-factor state one account carries.
type twoFactorRow struct {
	Email       string
	Secret      *string // sealed with internal/enc; nil means no enrolment
	ConfirmedAt *time.Time
	BackupCodes []string // digests, never the codes themselves
	LastStep    int64
}

// Enabled reports whether the account has a second factor it must present. A
// secret nobody proved is not one: an abandoned enrolment leaves an account that
// still opens with a password, not one nobody can get into.
func (r twoFactorRow) Enabled() bool {
	return r.Secret != nil && *r.Secret != "" && r.ConfirmedAt != nil
}

func (s *Service) twoFactorState(ctx context.Context, userID int32) (twoFactorRow, error) {
	row, err := s.src.TwoFactorState(ctx, userID)
	if errors.Is(err, store.ErrNoUser) {
		return twoFactorRow{}, ErrNoUser
	}
	if err != nil {
		return twoFactorRow{}, err
	}
	return twoFactorRow{
		Email:       row.Email,
		Secret:      row.Secret,
		ConfirmedAt: row.ConfirmedAt,
		BackupCodes: row.Codes,
		LastStep:    row.LastStep,
	}, nil
}

// BeginTwoFactor stages a secret and answers the URI, the QR and the secret.
//
// A secret that is waiting to be confirmed is reused rather than replaced: this
// runs on every render of the panel, and minting a fresh secret on each rejected
// code would silently invalidate the QR the person scanned a moment ago, so every
// attempt after it fails for a reason nothing on screen explains.
//
// An account that already has a second factor starts a new enrolment here, which
// clears the confirmation and so suspends the prompt until the new secret is
// proved. Nothing is lost by that: an abandoned enrolment leaves the password
// login it had before, and confirming replaces the secret, the recovery codes and
// the last-used step together. The schema has one secret column, so a new secret
// and the old one cannot both be live.
//
// The step counter goes back to zero with the secret it counts. A code minted from
// the old secret says nothing about the new one, so carrying its history over would
// only refuse the first code from a fresh enrolment.
func (s *Service) BeginTwoFactor(ctx context.Context, userID int32) (TwoFactorEnrolment, error) {
	row, err := s.twoFactorState(ctx, userID)
	if err != nil {
		return TwoFactorEnrolment{}, err
	}

	secret := ""
	if row.Secret != nil {
		if secret, err = enc.Open(*row.Secret); err != nil {
			return TwoFactorEnrolment{}, fmt.Errorf("open the second factor of user %d: %w", userID, err)
		}
	}

	if secret == "" || row.ConfirmedAt != nil {
		fresh, err := newTOTPSecret()
		if err != nil {
			return TwoFactorEnrolment{}, err
		}
		box, err := sealSecret(fresh)
		if err != nil {
			return TwoFactorEnrolment{}, err
		}
		if err := s.src.StageTwoFactor(ctx, userID, box); err != nil {
			return TwoFactorEnrolment{}, err
		}
		secret = fresh
	}

	uri := otpauthURL(row.Email, secret)
	qr, err := qrDataURI(uri)
	if err != nil {
		return TwoFactorEnrolment{}, err
	}
	return TwoFactorEnrolment{Secret: secret, URL: uri, QR: qr}, nil
}

// ConfirmTwoFactor finishes an enrolment: the code proved the secret, so the
// second factor is on and the recovery codes are handed back.
//
// The codes are the only copy a person ever gets. The row keeps their digests, and
// nothing here or anywhere else can turn one back into a code.
func (s *Service) ConfirmTwoFactor(ctx context.Context, userID int32, code string) ([]string, error) {
	row, err := s.twoFactorState(ctx, userID)
	if err != nil {
		return nil, err
	}
	if row.Secret == nil || *row.Secret == "" {
		return nil, &BadInput{"Start the enrolment before you enter a code."}
	}

	secret, err := enc.Open(*row.Secret)
	if err != nil {
		return nil, fmt.Errorf("open the second factor of user %d: %w", userID, err)
	}
	step, ok := verifyTOTP(secret, code, time.Now(), row.LastStep)
	if !ok {
		return nil, ErrWrongCode
	}

	// The code that proved the secret is spent before the factor is switched on, and
	// not after: a step that was already spent has to end this call with the account
	// exactly as it was, because the recovery codes below exist only in the answer
	// that would otherwise have carried them.
	if err := s.spendStep(ctx, userID, step); err != nil {
		return nil, err
	}

	plain, hashes, err := newRecoveryCodes()
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(hashes)
	if err != nil {
		return nil, fmt.Errorf("encode recovery codes: %w", err)
	}

	// The staged secret is the match, so a second panel that got as far as staging
	// another secret is not confirmed by a code minted from the first one.
	confirmed, err := s.src.ConfirmTwoFactor(ctx, userID, *row.Secret, string(encoded))
	if err != nil {
		return nil, err
	}
	if !confirmed {
		return nil, &BadInput{"That enrolment was replaced. Scan the code on screen again."}
	}
	return plain, nil
}

// TwoFactorStatus is what Settings → Security reads on load: whether the second
// step is on, and how many recovery codes are still unspent.
type TwoFactorStatus struct {
	Enabled bool
	// RecoveryCodesRemaining counts the codes the row still holds a digest of. A
	// spent code is removed, so this is the number a person can still use.
	RecoveryCodesRemaining int
}

// ErrNoSecondFactor means the account has no confirmed second factor, so there is
// nothing to report and nothing to turn off.
var ErrNoSecondFactor = errors.New("no second factor is on")

// TwoFactorStatus answers a screen's question: is the second step on, and how
// many recovery codes are left. It writes nothing.
//
// Read-only on purpose, and BeginTwoFactor is why. Begin exists for an enrolment
// panel, and on an account that already has a factor it clears totp_confirmed_at
// before it answers, which suspends the prompt until the new secret is proved. A
// screen that called Begin to find out whether the factor was on would switch it
// off by asking: the first page load after enabling it would leave the account on
// its password alone, and nothing on that page would say so. The state has to be
// readable without that side effect, so it is a SELECT and nothing else.
func (s *Service) TwoFactorStatus(ctx context.Context, userID int32) (TwoFactorStatus, error) {
	row, err := s.twoFactorState(ctx, userID)
	if err != nil {
		return TwoFactorStatus{}, err
	}
	// An enrolment nobody proved carries no codes yet, and a half-written row is
	// not a second factor either, so both answer zero rather than a number that
	// would promise codes the account cannot use.
	if !row.Enabled() {
		return TwoFactorStatus{Enabled: false}, nil
	}
	return TwoFactorStatus{Enabled: true, RecoveryCodesRemaining: len(row.BackupCodes)}, nil
}

// DisableTwoFactor turns the second step off for one account, after a current
// TOTP code or an unspent recovery code.
//
// The code is spent before anything is cleared, in this order and not the other:
// the code is the proof, so a disable that cannot prove one must leave the account
// exactly as it was. Clearing first would let a wrong code turn the factor off,
// which is the one thing this route has to refuse. The cost is that a clear which
// fails after the spend needs the next code, which is what single use means.
func (s *Service) DisableTwoFactor(ctx context.Context, userID int32, code string) error {
	row, err := s.twoFactorState(ctx, userID)
	if err != nil {
		return err
	}
	if !row.Enabled() {
		return ErrNoSecondFactor
	}
	if strings.TrimSpace(code) == "" {
		return &BadInput{"Enter a code from your authenticator app, or one of your recovery codes."}
	}
	if err := s.checkSecondFactor(ctx, userID, row, code); err != nil {
		return err
	}

	// The step counter goes with the secret it counts: a code from the next
	// enrolment has nothing to do with the one being removed here.
	cleared, err := s.src.ClearTwoFactor(ctx, userID)
	if err != nil {
		return err
	}
	if !cleared {
		// Another tab disabled it between the read and this write. The account is
		// already where this call wanted it, so the sentence is about the state,
		// not about a failure.
		return ErrNoSecondFactor
	}
	return nil
}

// checkSecondFactor decides the code half of a password login: nothing to check
// when the account has no second factor, otherwise a TOTP code or a recovery code.
//
// It runs after the password has been verified, never before: a code checked
// against an unproven password is a free guess at somebody else's factor.
func (s *Service) checkSecondFactor(ctx context.Context, userID int32, row twoFactorRow, code string) error {
	if !row.Enabled() {
		return nil
	}
	if strings.TrimSpace(code) == "" {
		return ErrTwoFactorRequired
	}

	secret, err := enc.Open(*row.Secret)
	if err != nil {
		// A key that no longer opens the secret is a broken installation, not a
		// wrong code: failing closed here must not read as a refused login.
		return fmt.Errorf("open the second factor of user %d: %w", userID, err)
	}
	if step, ok := verifyTOTP(secret, code, time.Now(), row.LastStep); ok {
		return s.spendStep(ctx, userID, step)
	}
	// The other proof of the same factor: a recovery code, for the person whose
	// phone is gone. It is spent on the way past.
	if digest, ok := matchRecoveryCode(row.BackupCodes, code); ok {
		return s.spendRecoveryCode(ctx, userID, digest)
	}
	return ErrWrongCode
}

// spendStep records that a code for this step has been used, and refuses when it
// already was.
//
// One statement, so two logins racing on the same code cannot both win: the UPDATE
// matches only a row whose recorded step is lower, and a second request finds it
// equal and changes nothing.
func (s *Service) spendStep(ctx context.Context, userID int32, step int64) error {
	spent, err := s.src.SpendTOTPStep(ctx, userID, step)
	if err != nil {
		return err
	}
	if !spent {
		return ErrWrongCode
	}
	return nil
}

// spendRecoveryCode removes one digest from the row, and refuses when it is already
// gone. The removal is the whole of "works once", and doing it in the UPDATE's
// WHERE means a code presented twice at the same moment is accepted once.
func (s *Service) spendRecoveryCode(ctx context.Context, userID int32, digest string) error {
	spent, err := s.src.SpendRecoveryCode(ctx, userID, digest)
	if err != nil {
		return err
	}
	if !spent {
		return ErrWrongCode
	}
	return nil
}

// sealSecret encrypts a TOTP secret with APP_ENCRYPTION_KEY, which is how the
// reference stores it (EncryptedStringType) and what keeps a database dump from
// being every account's second factor.
func sealSecret(secret string) (string, error) {
	key, err := enc.KeyFromEnv()
	if err != nil {
		return "", &BadInput{"This server has no encryption key, so it cannot store a second factor. Set APP_ENCRYPTION_KEY and try again."}
	}
	box, err := enc.Seal(secret, key)
	if err != nil {
		return "", fmt.Errorf("encrypt a totp secret: %w", err)
	}
	return box, nil
}

// qrDataURI renders the enrolment URI as a PNG data URI. Medium correction and 256
// pixels: large enough for a phone camera at arm's length, small enough to send as
// one JSON field.
func qrDataURI(uri string) (string, error) {
	png, err := qrcode.Encode(uri, qrcode.Medium, 256)
	if err != nil {
		return "", fmt.Errorf("draw the enrolment QR: %w", err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(png), nil
}
