package auth

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

// rfcSecret is the shared secret of RFC 6238's appendix B, in base32: the ASCII
// string "12345678901234567890". The codes below are that RFC's own vectors, cut
// to six digits, which is how every authenticator app reads them.
const rfcSecret = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"

func TestTOTPCodeMatchesRFC6238(t *testing.T) {
	for _, tc := range []struct {
		unix int64
		want string
	}{
		{59, "287082"},          // RFC vector 94287082
		{1111111109, "081804"},  // 07081804
		{1111111111, "050471"},  // 14050471
		{1234567890, "005924"},  // 89005924
		{2000000000, "279037"},  // 69279037
		{20000000000, "353130"}, // 65353130
	} {
		got, err := totpCode(rfcSecret, stepAt(time.Unix(tc.unix, 0)))
		if err != nil {
			t.Fatalf("t=%d: %v", tc.unix, err)
		}
		if got != tc.want {
			t.Errorf("t=%d: code %q, want %q", tc.unix, got, tc.want)
		}
	}
}

// A code is good for the step it was minted in and one either side of it, which is
// thirty seconds of clock drift. It stays good for the same step until that step has
// been spent, and no longer.
func TestVerifyTOTPAcceptsDriftAndSpendsEachStep(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	step, ok := verifyTOTP(rfcSecret, mustCode(t, rfcSecret, now), now, 0)
	if !ok {
		t.Fatal("the code for this moment was refused")
	}

	if _, ok := verifyTOTP(rfcSecret, mustCode(t, rfcSecret, now), now, step); ok {
		t.Error("a code that was already spent was accepted again")
	}

	// A code from one step earlier still passes a clock that has ticked over, and a
	// recorded step lower than it does not stop it.
	earlier := now.Add(-totpPeriod * time.Second)
	if _, ok := verifyTOTP(rfcSecret, mustCode(t, rfcSecret, earlier), now, step-totpSkew-2); !ok {
		t.Error("a code one step old was refused")
	}

	// Two steps back is outside the window, and no amount of drift covers it.
	far := now.Add(-2 * totpPeriod * time.Second)
	if _, ok := verifyTOTP(rfcSecret, mustCode(t, rfcSecret, far), now, 0); ok {
		t.Error("a code two steps old was accepted")
	}
}

func TestVerifyTOTPRefusesWhatIsNotACode(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	code := mustCode(t, rfcSecret, now)

	for _, bad := range []string{"", "      ", "12345", "1234567", "abcdef", "12345a"} {
		if _, ok := verifyTOTP(rfcSecret, bad, now, 0); ok {
			t.Errorf("%q was accepted as a code", bad)
		}
	}
	if _, ok := verifyTOTP("not base32!", code, now, 0); ok {
		t.Error("a code was checked against a secret that is not base32")
	}

	// What a person types off a phone screen: grouped, with a stray space.
	grouped := code[0:3] + " " + code[3:6]
	if _, ok := verifyTOTP(rfcSecret, grouped, now, 0); !ok {
		t.Errorf("%q was refused; the digits are the code", grouped)
	}
}

// The URI is what a camera reads and what an app lists. The parameters are the ones
// RFC 6238 defaults to: an app that has to guess them reads the code wrong.
func TestOTPAuthURL(t *testing.T) {
	raw := otpauthURL("owner@plmail.test", rfcSecret)
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse %q: %v", raw, err)
	}
	if parsed.Scheme != "otpauth" || parsed.Host != "totp" {
		t.Errorf("scheme and host = %q %q, want otpauth totp", parsed.Scheme, parsed.Host)
	}
	if got := strings.TrimPrefix(parsed.Path, "/"); got != "owner@plmail.test" {
		t.Errorf("label = %q, want the address alone", got)
	}
	want := map[string]string{
		"secret": rfcSecret, "issuer": "plMail", "algorithm": "SHA1", "digits": "6", "period": "30",
	}
	for key, value := range want {
		if got := parsed.Query().Get(key); got != value {
			t.Errorf("%s = %q, want %q", key, got, value)
		}
	}
}

// The codes are shown once and stored as digests. Reading one back has to survive
// the dashes the screen draws and the case a keyboard happens to be in.
func TestRecoveryCodes(t *testing.T) {
	plain, hashes, err := newRecoveryCodes()
	if err != nil {
		t.Fatal(err)
	}
	if len(plain) != recoveryCodeCount || len(hashes) != recoveryCodeCount {
		t.Fatalf("%d codes, %d hashes, want %d of each", len(plain), len(hashes), recoveryCodeCount)
	}

	seen := map[string]bool{}
	for i, code := range plain {
		if len(code) != 19 || strings.Count(code, "-") != 3 {
			t.Errorf("code %q is not xxxx-xxxx-xxxx-xxxx", code)
		}
		if seen[code] {
			t.Errorf("code %q was issued twice", code)
		}
		seen[code] = true
		if hashes[i] == code {
			t.Errorf("the row keeps the code itself: %q", hashes[i])
		}
	}

	code := plain[0]
	for _, variant := range []string{
		code,
		strings.ToUpper(code),
		strings.ReplaceAll(code, "-", ""),
		" " + code + " ",
	} {
		digest, ok := matchRecoveryCode(hashes, variant)
		if !ok {
			t.Errorf("%q did not match its own digest", variant)
			continue
		}
		if digest != hashes[0] {
			t.Errorf("%q matched %q, want %q", variant, digest, hashes[0])
		}
	}

	if _, ok := matchRecoveryCode(hashes, "0000-0000-0000-0000"); ok {
		t.Error("a code that was never issued matched")
	}
	if _, ok := matchRecoveryCode(nil, code); ok {
		t.Error("a code matched against an empty set")
	}
}

// mustCode is the code for the step a moment falls in, which is what an app shows.
func mustCode(t *testing.T, secret string, at time.Time) string {
	t.Helper()
	code, err := totpCode(secret, stepAt(at))
	if err != nil {
		t.Fatalf("code for %s: %v", at, err)
	}
	return code
}
