package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Two-factor authentication as the reference defines it (User.php: TOTP_ALGORITHM,
// TOTP_PERIOD, TOTP_DIGITS, BACKUP_CODE_COUNT). The values are not tunable: Google
// Authenticator ignores `algorithm` and `digits` in the otpauth:// URI and assumes
// SHA-1 and six digits, so an enrolment configured otherwise scans cleanly and then
// rejects every code.
const (
	// totpIssuer is the label an authenticator app lists the entry under.
	totpIssuer = "plMail"

	// totpPeriod is one time step, in seconds.
	totpPeriod = 30

	// totpDigits is the length of a code.
	totpDigits = 6

	// totpSkew is how many steps either side of now a code is accepted at. One
	// step is thirty seconds of clock drift, which is the ordinary state of a home
	// server, and the failure it prevents ("my code is always wrong") is one no
	// user can diagnose. Wider than one is not worth it: each extra step doubles
	// the number of guesses a code survives.
	totpSkew = 1

	// totpSecretBytes is the entropy behind a secret: 160 bits, the length RFC
	// 4226 recommends for HMAC-SHA-1.
	totpSecretBytes = 20

	// recoveryCodeCount is how many recovery codes one enrolment hands out. The
	// reference issues eight; ten is what this port shows, and the count is the
	// only thing that decides how many the screen lists.
	recoveryCodeCount = 10

	// recoveryCodeBytes is the entropy behind one recovery code.
	recoveryCodeBytes = 8
)

// newTOTPSecret mints a secret as lowercase-free base32 without padding: the form
// an authenticator app reads out of an otpauth:// URI.
func newTOTPSecret() (string, error) {
	raw := make([]byte, totpSecretBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("totp secret: %w", err)
	}
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw), nil
}

// decodeTOTPSecret reads a stored secret. Case and spacing are the user's, not
// ours: a secret typed in by hand arrives in either case, and a space in the middle
// of it is a transcription habit, not an error.
func decodeTOTPSecret(secret string) ([]byte, error) {
	clean := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(secret), " ", ""))
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(clean)
	if err != nil {
		return nil, fmt.Errorf("totp secret is not base32: %w", err)
	}
	if len(key) == 0 {
		return nil, errors.New("totp secret is empty")
	}
	return key, nil
}

// totpCode is the code for one time step, HOTP (RFC 4226) over the step number.
func totpCode(secret string, step int64) (string, error) {
	key, err := decodeTOTPSecret(secret)
	if err != nil {
		return "", err
	}
	var counter [8]byte
	binary.BigEndian.PutUint64(counter[:], uint64(step))

	mac := hmac.New(sha1.New, key)
	mac.Write(counter[:])
	sum := mac.Sum(nil)

	// Dynamic truncation, RFC 4226 §5.3.
	offset := sum[len(sum)-1] & 0x0f
	value := (uint32(sum[offset]&0x7f) << 24) |
		(uint32(sum[offset+1]) << 16) |
		(uint32(sum[offset+2]) << 8) |
		uint32(sum[offset+3])
	return fmt.Sprintf("%0*d", totpDigits, value%1_000_000), nil
}

// stepAt is the time step a moment falls in.
func stepAt(t time.Time) int64 { return t.Unix() / totpPeriod }

// verifyTOTP reports whether code was minted from secret near now, and the step it
// belongs to.
//
// A step at or below lastStep is refused. That is what makes a code single use: it
// is valid for its whole thirty-second window, so without this an attacker who read
// one over a shoulder could spend it again inside the same window. lastStep is 0
// for an account that has never completed a login.
func verifyTOTP(secret, code string, now time.Time, lastStep int64) (int64, bool) {
	code = normalizeDigits(code)
	if len(code) != totpDigits || !allDigits(code) {
		return 0, false
	}

	current := stepAt(now)
	for delta := int64(-totpSkew); delta <= totpSkew; delta++ {
		step := current + delta
		if step <= lastStep {
			continue
		}
		want, err := totpCode(secret, step)
		if err != nil {
			return 0, false
		}
		if subtle.ConstantTimeCompare([]byte(want), []byte(code)) == 1 {
			return step, true
		}
	}
	return 0, false
}

// otpauthURL is the enrolment URI: what a QR encodes, and what a person types in
// by hand when the camera is not an option.
//
// The label is the address alone. The account name is already unique here, and a
// label that repeats the issuer ("plMail:you@example.com") is what some apps list
// as "plMail:you@example.com@plMail".
func otpauthURL(account, secret string) string {
	q := url.Values{
		"secret":    {secret},
		"issuer":    {totpIssuer},
		"algorithm": {"SHA1"},
		"digits":    {strconv.Itoa(totpDigits)},
		"period":    {strconv.Itoa(totpPeriod)},
	}
	return "otpauth://totp/" + url.PathEscape(account) + "?" + q.Encode()
}

// newRecoveryCode mints one recovery code, as two dash-separated groups of hex. The
// dashes are for reading the code off paper without losing your place; hashing
// strips them again (hashRecoveryCode).
func newRecoveryCode() (string, error) {
	raw := make([]byte, recoveryCodeBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("recovery code: %w", err)
	}
	hexed := hex.EncodeToString(raw)
	return hexed[0:4] + "-" + hexed[4:8] + "-" + hexed[8:12] + "-" + hexed[12:16], nil
}

// newRecoveryCodes mints a full set, and the digests that are all the row keeps.
func newRecoveryCodes() (plain []string, hashes []string, err error) {
	plain = make([]string, 0, recoveryCodeCount)
	hashes = make([]string, 0, recoveryCodeCount)
	for i := 0; i < recoveryCodeCount; i++ {
		code, err := newRecoveryCode()
		if err != nil {
			return nil, nil, err
		}
		plain = append(plain, code)
		hashes = append(hashes, hashRecoveryCode(code))
	}
	return plain, hashes, nil
}

// hashRecoveryCode is the digest stored in the backup_codes column, and the same
// digest the reference writes (User::hashBackupCode): SHA-256 over the code with
// its dashes and case removed, so neither decides whether a valid code is accepted.
func hashRecoveryCode(code string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(code) {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') {
			b.WriteRune(r)
		}
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

// matchRecoveryCode answers the stored digest a submitted code hashes to, or false.
// Every stored digest is compared in constant time, and the loop does not stop at
// the match: the position of the code in the list is not something to leak.
func matchRecoveryCode(hashes []string, code string) (string, bool) {
	candidate := hashRecoveryCode(code)
	if len(candidate) == 0 {
		return "", false
	}
	var found string
	for _, stored := range hashes {
		if subtle.ConstantTimeCompare([]byte(stored), []byte(candidate)) == 1 {
			found = stored
		}
	}
	return found, found != ""
}

// normalizeDigits keeps the digits of a submitted code and drops the rest, which is
// what lets "123 456" and "123-456" through as the six digits they were meant to be.
func normalizeDigits(code string) string {
	var b strings.Builder
	for _, r := range code {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func allDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
