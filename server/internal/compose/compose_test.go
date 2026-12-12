package compose

import (
	"strings"
	"testing"
	"time"
)

// The three answers are asserted here without a database or an HTTP request: who
// a reply goes to, what a forward leaves empty, and what the quote underneath says
// are decided by these functions and by nothing else.

func received() time.Time {
	return time.Date(2026, 3, 4, 15, 7, 0, 0, time.UTC)
}

func source() Source {
	return Source{
		Subject:    "Quarterly numbers",
		From:       Address{Name: "Priya Raman", Email: "priya@example.test"},
		To:         []Address{{Name: "Ada", Email: "ada@example.test"}},
		Cc:         []Address{{Name: "Ops", Email: "ops@example.test"}},
		ReceivedAt: received(),
		Body:       "Here are the numbers.\nSecond line.",
		Own:        []string{"ada@example.test"},
	}
}

func emails(list []Address) []string {
	out := make([]string, 0, len(list))
	for _, address := range list {
		out = append(out, address.Email)
	}
	return out
}

func equal(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for index := range got {
		if got[index] != want[index] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

// A reply goes to the sender, with no Cc at all: "reply all" is the act that
// brings everyone else in.
func TestReplyAddressesTheSenderAndCopiesNobody(t *testing.T) {
	draft := Build(Reply, source())

	equal(t, emails(draft.To), []string{"priya@example.test"})
	equal(t, emails(draft.Cc), []string{})
	if draft.To[0].Name != "Priya Raman" {
		t.Errorf("name = %q, want the sender's", draft.To[0].Name)
	}
}

// Reply-To is the sender's explicit instruction, so it wins over From: a mailing
// list, a support desk and a no-reply sender all route answers through it.
func TestReplyFollowsReplyToOverFrom(t *testing.T) {
	src := source()
	src.ReplyTo = []Address{{Email: "list@example.test"}}

	draft := Build(Reply, src)

	equal(t, emails(draft.To), []string{"list@example.test"})
}

// Reply-all copies the original's To and Cc, minus every address the answering
// account owns — including one that arrived only in To.
func TestReplyAllCopiesEveryoneElseOnce(t *testing.T) {
	src := source()
	src.Cc = append(src.Cc, Address{Name: "Ada again", Email: "ada@example.test"})

	draft := Build(ReplyAll, src)

	equal(t, emails(draft.To), []string{"priya@example.test"})
	equal(t, emails(draft.Cc), []string{"ops@example.test"})
}

// An address already in To is not copied into Cc: a Reply-To naming a list the
// mail was also sent to would otherwise appear in both.
func TestReplyAllDoesNotRepeatAToAddressInCc(t *testing.T) {
	src := source()
	src.ReplyTo = []Address{{Email: "ops@example.test"}}
	src.Cc = []Address{{Email: "ops@example.test"}, {Email: "team@example.test"}}
	src.To = []Address{{Email: "ops@example.test"}}

	draft := Build(ReplyAll, src)

	equal(t, emails(draft.To), []string{"ops@example.test"})
	equal(t, emails(draft.Cc), []string{"team@example.test"})
}

// Answering mail the account sent continues that conversation with the people it
// wrote to, rather than addressing the reply to the account itself.
func TestReplyToOwnMailAddressesItsRecipients(t *testing.T) {
	src := Source{
		Subject: "Numbers",
		From:    Address{Email: "ada@example.test"},
		To:      []Address{{Email: "priya@example.test"}, {Email: "ada@example.test"}},
		Cc:      []Address{{Email: "ops@example.test"}},
		Own:     []string{"ada@example.test"},
	}

	reply := Build(Reply, src)
	equal(t, emails(reply.To), []string{"priya@example.test"})

	all := Build(ReplyAll, src)
	equal(t, emails(all.To), []string{"priya@example.test"})
	equal(t, emails(all.Cc), []string{"ops@example.test"})
}

// A forward names its own recipients, so both lists start empty.
func TestForwardAddressesNobody(t *testing.T) {
	draft := Build(Forward, source())

	equal(t, emails(draft.To), []string{})
	equal(t, emails(draft.Cc), []string{})
}

// The subject answers once. "Re: Re: x" is noise, and forwarding a reply is a
// different act from replying again.
func TestSubjectKeepsOnePrefix(t *testing.T) {
	cases := []struct {
		name    string
		mode    Mode
		subject string
		want    string
	}{
		{"plain", Reply, "Quarterly numbers", "Re: Quarterly numbers"},
		{"already a reply", Reply, "Re: Quarterly numbers", "Re: Quarterly numbers"},
		{"lowercase", Reply, "re: Quarterly numbers", "re: Quarterly numbers"},
		{"answered forward", Reply, "Fwd: Quarterly numbers", "Fwd: Quarterly numbers"},
		{"forward of a reply", Forward, "Re: Quarterly numbers", "Fwd: Re: Quarterly numbers"},
		{"empty", Reply, "", "Re: "},
		{"empty forward", Forward, "", "Fwd: "},
	}
	for _, tc := range cases {
		got := Build(tc.mode, Source{Subject: tc.subject}).Subject
		if got != tc.want {
			t.Errorf("%s: subject = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// The quote names the original's sender, its date and its text — the three things
// the reference's quote puts under the writing space.
func TestReplyQuoteCarriesTheOriginal(t *testing.T) {
	body := Build(Reply, source()).Body

	for _, want := range []string{
		"On Wed, Mar 4, 2026 at 3:07 pm, Priya Raman <priya@example.test> wrote:",
		"> Here are the numbers.",
		"> Second line.",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("quote is missing %q:\n%s", want, body)
		}
	}
}

// A forward carries the block a reader recognises, with the original's own
// headers, and its text unquoted: it is being passed on, not answered.
func TestForwardQuoteCarriesTheHeaderBlock(t *testing.T) {
	body := Build(Forward, source()).Body

	for _, want := range []string{
		"---------- Forwarded message ----------",
		"From: Priya Raman <priya@example.test>",
		"Date: Wed, Mar 4, 2026 at 3:07 pm",
		"Subject: Quarterly numbers",
		"To: Ada <ada@example.test>",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("forward is missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "> Here are the numbers.") {
		t.Errorf("a forward must not quote its body:\n%s", body)
	}
}

// A message with no text body still quotes: the attribution line is worth having,
// and dropping it would leave a reply with nowhere to show what it answers.
func TestQuoteOfAnEmptyBodyIsTheAttribution(t *testing.T) {
	src := source()
	src.Body = ""

	body := Build(Reply, src).Body
	if !strings.Contains(body, "wrote:") {
		t.Errorf("quote = %q, want the attribution line", body)
	}
}

// The signature is appended once, however often the message is assembled: the
// queue retries a failed send by building the same message again.
func TestSignatureIsAppendedOnce(t *testing.T) {
	once := AppendSignature("Hello.", "Ada Lovelace\nada@example.test")
	twice := AppendSignature(once, "Ada Lovelace\nada@example.test")

	if strings.Count(twice, "Ada Lovelace") != 1 {
		t.Fatalf("signature appears %d times:\n%s", strings.Count(twice, "Ada Lovelace"), twice)
	}
	if once != twice {
		t.Errorf("second assembly changed the body:\n%q\n%q", once, twice)
	}
	if !strings.Contains(once, "\n-- \nAda Lovelace\n") {
		t.Errorf("signature block = %q, want the RFC 3676 separator", once)
	}
}

// An account with no signature sends the body it was given, byte for byte.
func TestNoSignatureLeavesTheBodyAlone(t *testing.T) {
	for _, signature := range []string{"", "   ", "\n"} {
		if got := AppendSignature("Hello.\n", signature); got != "Hello.\n" {
			t.Errorf("signature %q: body = %q", signature, got)
		}
	}
}

// A body that is nothing but the signature is still exactly one signature.
func TestSignatureOnAnEmptyBody(t *testing.T) {
	got := AppendSignature("", "Ada")

	if got != "-- \nAda\n" {
		t.Errorf("body = %q", got)
	}
	if second := AppendSignature(got, "Ada"); second != got {
		t.Errorf("second assembly = %q, want %q", second, got)
	}
}

// The mode a route names is read strictly: an unknown one is refused rather than
// defaulted, because a forward assembled as a reply goes to the wrong people.
func TestParseModeRefusesWhatItDoesNotKnow(t *testing.T) {
	for _, value := range []string{"reply", "reply-all", "forward", " forward "} {
		if _, ok := ParseMode(value); !ok {
			t.Errorf("%q was refused", value)
		}
	}
	for _, value := range []string{"", "replyall", "send", "repl"} {
		if _, ok := ParseMode(value); ok {
			t.Errorf("%q was accepted", value)
		}
	}
}
