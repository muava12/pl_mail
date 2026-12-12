// Package compose builds the draft that answers a message.
//
// Reply, reply-all and forward are one question asked three ways: who the draft
// goes to, what its subject becomes, and how the original is quoted underneath.
// The three live here rather than in the HTTP face because the composer's route
// is not the only caller a test needs — everything below is a pure function over
// the message being answered.
//
// The rules are derived from the reference (src/Service/Mail/ReplyDraftBuilder.php
// and the quote in that class), because a reply that the reference would have
// addressed differently is a reply sent to the wrong people. Two of its decisions
// are kept deliberately: Reply-To wins over From, and "everyone else" is the
// original's To and Cc minus every address the answering account owns.
//
// The quote is plain text, where the reference builds HTML. This port has no HTML
// body to compose: the stored column is body_text and the composer is a textarea,
// so the attribution line and the `> ` quoting below are the same shape written
// in the format the message actually travels in.
package compose

import (
	"strings"
	"time"
)

// Mode is which of the three answers is being built.
type Mode string

const (
	Reply    Mode = "reply"
	ReplyAll Mode = "reply-all"
	Forward  Mode = "forward"
)

// ParseMode reads the mode a route or a test names. Anything else is refused
// rather than defaulted: a forward assembled as a reply puts the original's
// sender in To and is sent by accident.
func ParseMode(value string) (Mode, bool) {
	switch Mode(strings.TrimSpace(value)) {
	case Reply:
		return Reply, true
	case ReplyAll:
		return ReplyAll, true
	case Forward:
		return Forward, true
	}
	return "", false
}

// Address is one recipient, in the shape the stored json columns hold.
type Address struct {
	Name  string
	Email string
}

// String renders the address the way a quote and a header show it.
func (a Address) String() string {
	if a.Name != "" && a.Email != "" {
		return a.Name + " <" + a.Email + ">"
	}
	if a.Email != "" {
		return a.Email
	}
	return a.Name
}

// Source is the message being answered: the fields the composer's three
// questions need, and nothing else.
type Source struct {
	Subject string
	From    Address
	// ReplyTo is the sender's explicit instruction (RFC 5322 3.6.2), read from
	// the stored header bag. Empty means the reply goes to From.
	ReplyTo    []Address
	To         []Address
	Cc         []Address
	ReceivedAt time.Time
	Body       string
	// Own lists every address the answering account owns, lowercased. A
	// reply-all must not put the person answering it in their own Cc.
	Own []string
}

// Draft is what the composer opens with.
type Draft struct {
	Mode    Mode
	To      []Address
	Cc      []Address
	Subject string
	Body    string
}

// Build assembles the draft that answers src.
func Build(mode Mode, src Source) Draft {
	draft := Draft{
		Mode:    mode,
		To:      []Address{},
		Cc:      []Address{},
		Subject: prefixSubject(mode, src.Subject),
		Body:    quote(mode, src),
	}

	switch mode {
	case Forward:
		// A forward names its recipients itself: passing the original's sender
		// on to the original's sender is the mistake this shape prevents.
		return draft
	}

	// Answering mail this account sent is continuing that conversation with the
	// people it wrote to, which is what every client does. The reference applies
	// this to a reply and a reply-all alike, and only when the original named
	// somebody else.
	if sentByOwn(src) {
		if recipients := withoutOwn(src.To, src.Own); len(recipients) > 0 {
			draft.To = recipients
			if mode == ReplyAll {
				draft.Cc = minus(draft.To, withoutOwn(src.Cc, src.Own))
			}
			return draft
		}
	}

	draft.To = replyAddresses(src)
	if mode == ReplyAll {
		draft.Cc = minus(draft.To, withoutOwn(append(append([]Address{}, src.To...), src.Cc...), src.Own))
	}
	return draft
}

// replyAddresses is where an answer goes: Reply-To when the mail has one, From
// otherwise.
func replyAddresses(src Source) []Address {
	kept := make([]Address, 0, len(src.ReplyTo))
	for _, address := range src.ReplyTo {
		if address.Email != "" {
			kept = append(kept, address)
		}
	}
	if len(kept) > 0 {
		return kept
	}
	if src.From.Email == "" && src.From.Name == "" {
		return []Address{}
	}
	return []Address{src.From}
}

// sentByOwn reports whether the message being answered came from this account.
func sentByOwn(src Source) bool {
	return isOwn(src.From.Email, src.Own)
}

// withoutOwn drops the account's own addresses, so a reply-all reaches the other
// people and not the sender.
func withoutOwn(list []Address, own []string) []Address {
	kept := make([]Address, 0, len(list))
	for _, address := range list {
		if address.Email == "" || isOwn(address.Email, own) {
			continue
		}
		kept = append(kept, address)
	}
	return kept
}

// minus drops addresses already present in taken, so a Reply-To naming a list
// the mail was also addressed to does not put the list in both To and Cc.
func minus(taken, list []Address) []Address {
	seen := make(map[string]bool, len(taken))
	for _, address := range taken {
		seen[strings.ToLower(address.Email)] = true
	}

	kept := make([]Address, 0, len(list))
	for _, address := range list {
		lower := strings.ToLower(address.Email)
		if seen[lower] {
			continue
		}
		seen[lower] = true
		kept = append(kept, address)
	}
	return kept
}

func isOwn(email string, own []string) bool {
	if email == "" {
		return false
	}
	lower := strings.ToLower(email)
	for _, address := range own {
		if address == lower {
			return true
		}
	}
	return false
}

// prefixSubject answers "Re: x" and "Fwd: x", following the reference: a subject
// that already answers something keeps the one prefix it has, and a forward is
// not that case, because forwarding a reply is a different act from replying
// again — "Fwd: Re: x" says so.
func prefixSubject(mode Mode, subject string) string {
	trimmed := strings.TrimSpace(subject)
	prefix := "Re:"
	if mode == Forward {
		prefix = "Fwd:"
	}
	if trimmed == "" {
		return prefix + " "
	}
	if mode != Forward && alreadyAnswering(trimmed) {
		return trimmed
	}
	return prefix + " " + trimmed
}

// alreadyAnswering reports a subject that starts with a reply or forward prefix,
// in any case and with any spacing before the colon.
func alreadyAnswering(subject string) bool {
	lower := strings.ToLower(subject)
	for _, prefix := range []string{"re", "fwd", "fw"} {
		if !strings.HasPrefix(lower, prefix) {
			continue
		}
		rest := strings.TrimLeft(lower[len(prefix):], " \t")
		if len(rest) > 0 && rest[0] == ':' {
			return true
		}
	}
	return false
}

// quote renders the original underneath the writing space: the attribution line
// and the body for a reply, the forwarded header block and the body for a
// forward.
func quote(mode Mode, src Source) string {
	if mode == Forward {
		return "\n\n" + forwardHeader(src) + "\n\n" + strings.TrimRight(src.Body, "\n") + "\n"
	}
	return "\n\n" + attribution(src) + "\n" + quoteLines(src.Body) + "\n"
}

// attribution is the line that says whose mail this was and when it arrived.
func attribution(src Source) string {
	date := formatDate(src.ReceivedAt)
	from := src.From.String()
	switch {
	case date == "" && from == "":
		return "wrote:"
	case date == "":
		return from + " wrote:"
	case from == "":
		return "On " + date + ", wrote:"
	}
	return "On " + date + ", " + from + " wrote:"
}

// forwardHeader is the block a forwarded message carries above its text.
func forwardHeader(src Source) string {
	lines := []string{
		"---------- Forwarded message ----------",
		"From: " + src.From.String(),
		"Date: " + formatDate(src.ReceivedAt),
		"Subject: " + strings.TrimSpace(src.Subject),
		"To: " + joinAddresses(src.To),
	}
	return strings.Join(lines, "\n")
}

// quoteLines prefixes every line of the original with "> ", including an empty
// one, which is how a quoted body reads in a plain-text client.
func quoteLines(body string) string {
	trimmed := strings.TrimRight(body, "\n")
	if trimmed == "" {
		return ">"
	}
	lines := strings.Split(trimmed, "\n")
	for index, line := range lines {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			lines[index] = ">"
			continue
		}
		lines[index] = "> " + line
	}
	return strings.Join(lines, "\n")
}

func joinAddresses(list []Address) string {
	parts := make([]string, 0, len(list))
	for _, address := range list {
		parts = append(parts, address.String())
	}
	return strings.Join(parts, ", ")
}

// formatDate is the reference's 'D, M j, Y \a\t g:i a' — "Tue, Mar 4, 2025 at
// 3:07 pm" — written in the layout Go parses.
func formatDate(at time.Time) string {
	if at.IsZero() {
		return ""
	}
	return at.Format("Mon, Jan 2, 2006") + " at " + at.Format("3:04 pm")
}

// SignatureSeparator opens the signature block, as RFC 3676 4.3 has it. A client
// that shows a signature folded uses this to find it.
const SignatureSeparator = "-- "

// AppendSignature returns body with the account's signature at the end, exactly
// once.
//
// It is idempotent on purpose: the queue assembles a message again when a send
// fails and is retried, and the composer's body may already carry the sign-off if
// the person typed it. A second `-- ` block is the failure this guards, so a body
// that already ends with the signature is returned unchanged.
func AppendSignature(body, signature string) string {
	signature = strings.TrimSpace(signature)
	if signature == "" {
		return body
	}

	trimmedBody := strings.TrimRight(body, "\n")
	if strings.HasSuffix(trimmedBody, signature) {
		return body
	}
	if trimmedBody == "" {
		return SignatureSeparator + "\n" + signature + "\n"
	}
	return trimmedBody + "\n\n" + SignatureSeparator + "\n" + signature + "\n"
}
