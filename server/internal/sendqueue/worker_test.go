package sendqueue

import (
	"errors"
	"fmt"
	"testing"

	"github.com/muava12/pl_mail/server/internal/smtp"
)

// The queue is what writes send_failure, so the queue is where the assertion
// belongs: whatever the transport returns, the stored value is a code the frozen
// varchar(20) column can hold, never the provider's sentence (#49).
func TestFailureReasonIsTheTransportCode(t *testing.T) {
	cause := errors.New("smtp auth: unencrypted connection is not allowed for this account")
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"auth", &smtp.Failure{Code: smtp.CodeAuth, Err: cause}, "auth"},
		{"wrapped", fmt.Errorf("send: %w", &smtp.Failure{Code: smtp.CodeRefused, Err: cause}), "refused"},
		{"tls", &smtp.Failure{Code: smtp.CodeTLS, Err: cause}, "tls"},
		{"unclassified", cause, "send"},
	}
	for _, tc := range cases {
		got := failureReason(tc.err)
		if got != tc.want {
			t.Fatalf("%s: reason = %q, want %q", tc.name, got, tc.want)
		}
		if len(got) > smtp.Maximum {
			t.Fatalf("%s: reason %q does not fit the column", tc.name, got)
		}
	}
}

// The two reasons the queue gives on its own are stored words too, so they carry
// the same limit.
func TestQueueReasonsFitTheColumn(t *testing.T) {
	for _, reason := range []string{reasonNoServer, reasonCredential} {
		if reason == "" || len(reason) > smtp.Maximum {
			t.Fatalf("reason %q does not fit the column of %d bytes", reason, smtp.Maximum)
		}
	}
}
