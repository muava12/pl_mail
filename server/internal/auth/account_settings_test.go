package auth

import (
	"errors"
	"strings"
	"testing"
)

// fill is a form the screen would send once every required field is filled, so a
// test can take one field away and see what the refusal names.
func fill() AccountInput {
	return AccountInput{
		Label: "Work", Email: "owner@example.test",
		IMAPHost: "imap.example.test", IMAPPort: 993, IMAPUser: "owner@example.test", IMAPPass: "secret",
		SMTPHost: "smtp.example.test", SMTPPort: 587, SMTPUser: "", SMTPPass: "",
	}
}

// A half-filled form is refused field by field, and the sentence names the field a
// person has to fix: the screen prints these words beside it, so they are the
// contract between the route and the form.
func TestCleanNamesTheFieldThatIsMissing(t *testing.T) {
	for _, call := range []struct {
		name   string
		break_ func(in *AccountInput)
		want   string
	}{
		{"no email", func(in *AccountInput) { in.Email = " " }, "Enter the email address of the account"},
		{"email with no at", func(in *AccountInput) { in.Email = "owner.example.test" }, "Enter the email address of the account"},
		{"no incoming host", func(in *AccountInput) { in.IMAPHost = "" }, "Enter the address of the incoming mail server"},
		{"no incoming username", func(in *AccountInput) { in.IMAPUser = "" }, "Enter the username the incoming mail server knows you by."},
		{"no outgoing host", func(in *AccountInput) { in.SMTPHost = "" }, "Enter the address of the outgoing mail server"},
		{"incoming port out of range", func(in *AccountInput) { in.IMAPPort = 70000 }, "The incoming port must be a number between 1 and 65535."},
		{"outgoing port out of range", func(in *AccountInput) { in.SMTPPort = -1 }, "The outgoing port must be a number between 1 and 65535."},
	} {
		t.Run(call.name, func(t *testing.T) {
			in := fill()
			call.break_(&in)
			err := in.clean()
			var bad *BadInput
			if !errors.As(err, &bad) {
				t.Fatalf("clean() = %v, want a refusal a person can read", err)
			}
			if !strings.Contains(bad.Message, call.want) {
				t.Fatalf("refusal = %q, want it to name %q", bad.Message, call.want)
			}
		})
	}
}

// The TLS mode the screen asks for is stored, and its default is the one the port
// means: 993 is implicit TLS and a submission port other than 465 upgrades with
// STARTTLS. A value that is none of the three is refused, not guessed at.
func TestCleanSettlesTheTLSMode(t *testing.T) {
	// Defaults, from the ports alone.
	in := fill()
	if err := in.clean(); err != nil {
		t.Fatalf("clean() = %v, want no refusal", err)
	}
	if in.IMAPEncryption != EncryptionSSL {
		t.Fatalf("incoming mode = %q, want ssl for 993", in.IMAPEncryption)
	}
	if in.SMTPEncryption != EncryptionStartTLS {
		t.Fatalf("outgoing mode = %q, want starttls for 587", in.SMTPEncryption)
	}

	in = fill()
	in.SMTPPort = 465
	if err := in.clean(); err != nil {
		t.Fatalf("clean() = %v, want no refusal", err)
	}
	if in.SMTPEncryption != EncryptionSSL {
		t.Fatalf("outgoing mode = %q, want ssl for 465", in.SMTPEncryption)
	}

	// What the screen typed is what is kept, on both halves.
	in = fill()
	in.IMAPEncryption, in.SMTPEncryption = EncryptionStartTLS, EncryptionNone
	if err := in.clean(); err != nil {
		t.Fatalf("clean() = %v, want no refusal", err)
	}
	if in.IMAPEncryption != EncryptionStartTLS || in.SMTPEncryption != EncryptionNone {
		t.Fatalf("modes = %q/%q, want the ones that were typed", in.IMAPEncryption, in.SMTPEncryption)
	}

	// And a mode the transport cannot honour is refused, naming the half.
	in = fill()
	in.IMAPEncryption = "ssl-ish"
	err := in.clean()
	var bad *BadInput
	if !errors.As(err, &bad) || !strings.Contains(bad.Message, "incoming TLS mode") {
		t.Fatalf("clean() = %v, want a refusal that names the incoming TLS field", err)
	}

	in = fill()
	in.SMTPEncryption = "ssl-ish"
	err = in.clean()
	if !errors.As(err, &bad) || !strings.Contains(bad.Message, "outgoing TLS mode") {
		t.Fatalf("clean() = %v, want a refusal that names the outgoing TLS field", err)
	}
}

// The stored row is read with the mode that side has always dialled, so an account
// written before the screen asked for one still works.
func TestStoredModeFallsBackToWhatTheHalfAlwaysDialled(t *testing.T) {
	if got := encryptionOr("", EncryptionSSL); got != EncryptionSSL {
		t.Fatalf("empty incoming column = %q, want ssl", got)
	}
	if got := encryptionOr("STARTTLS", EncryptionSSL); got != EncryptionStartTLS {
		t.Fatalf("stored STARTTLS = %q, want starttls", got)
	}
	if got := encryptionOr("nonsense", EncryptionStartTLS); got != EncryptionStartTLS {
		t.Fatalf("unrecognised column = %q, want the half's own default", got)
	}
}
