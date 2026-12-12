// Package vacation answers arriving mail while a person is away.
//
// Four rules keep an autoresponder from becoming a mail loop or a nuisance. The
// first, third and fourth are the reference's (its category engine already refuses
// bulk mail the same way, src/Service/Mail/MessageCategorizer.php:395-433); the
// second is this port's, because an import reads the whole mailbox at once and can
// otherwise answer mail that arrived before the person left (#101).
//
//   - One answer per sender per period. The period is the account's own setting,
//     so somebody who writes twice in a week hears once.
//   - Never answer mail older than the responder's own window. The message's Date
//     decides, not the moment the importer happens to read it, so re-importing a
//     mailbox from months ago answers nothing (#101).
//   - Never answer machine mail. An Auto-Submitted header, a bulk or list
//     precedence, a mailing-list header, a null return path, or a no-reply sender
//     all mean the same thing: nobody is waiting for an answer.
//   - Never answer the account itself, which is how a loop starts.
//
// The reply is queued as a message row with a send request on it (the port's only
// way to send), and that row carries Auto-Submitted: auto-replied. The next
// message from the same sender finds it and stays silent, so the evidence and the
// decision cannot disagree.
package vacation

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/muava12/pl_mail/server/internal/store"
)

// Incoming is what the responder may look at on an arriving message.
type Incoming struct {
	From           string
	FromName       string
	Subject        string
	Headers        map[string]string
	HasAttachments bool
	// Date is the message's own Date header. It is zero when the parser could not
	// read one, which is not the moment of arrival and never stands in for it.
	Date time.Time
}

// The reasons a message got no answer. Each is stored in a Decision so a test and
// an operator read the same word.
const (
	ReasonDisabled    = "disabled"
	ReasonAnswered    = "answered"
	ReasonAutoSubmit  = "auto-submitted"
	ReasonBulk        = "bulk"
	ReasonList        = "list"
	ReasonNoReplyAddr = "no-reply"
	ReasonNullSender  = "null-sender"
	ReasonOwnAddress  = "own-address"
	ReasonEmptyBody   = "empty-body"
	ReasonUndated     = "undated"
	ReasonBeforeStart = "before-start"
	ReasonQueued      = "queued"
)

// Decision is what the responder did with one message, and why.
type Decision struct {
	// Replied is true when a reply was queued.
	Replied bool
	// Reason is one of the constants above.
	Reason string
}

// Responder answers one account's arriving mail. Now is injectable so a test can
// move the clock instead of waiting a period out.
type Responder struct {
	Store *store.Store
	Now   func() time.Time
}

func (r *Responder) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// noReplyLocalParts are the local parts that mean "nobody reads this mailbox".
// Matching is on the whole local part, so "noreply-orders" is left alone.
var noReplyLocalParts = map[string]bool{
	"no-reply":      true,
	"noreply":       true,
	"do-not-reply":  true,
	"donotreply":    true,
	"no_reply":      true,
	"mailer-daemon": true,
	"postmaster":    true,
	"bounces":       true,
}

// Consider decides one arriving message and, when the answer is yes, queues the
// reply. A store failure is an error; every refusal is a Decision.
func (r *Responder) Consider(ctx context.Context, accountID int32, in Incoming) (Decision, error) {
	if r == nil || r.Store == nil {
		return Decision{Reason: ReasonDisabled}, nil
	}

	settings, err := r.Store.VacationSettingsForAccount(ctx, accountID)
	if err != nil {
		return Decision{}, err
	}
	if !settings.Enabled {
		return Decision{Reason: ReasonDisabled}, nil
	}
	if strings.TrimSpace(settings.Body) == "" {
		return Decision{Reason: ReasonEmptyBody}, nil
	}

	sender := strings.ToLower(strings.TrimSpace(in.From))
	if sender == "" {
		return Decision{Reason: ReasonNullSender}, nil
	}
	own, err := r.Store.AccountAddress(ctx, accountID)
	if err != nil {
		return Decision{}, err
	}
	if sender == strings.ToLower(strings.TrimSpace(own)) {
		return Decision{Reason: ReasonOwnAddress}, nil
	}
	if noReplyLocalParts[localPart(sender)] {
		return Decision{Reason: ReasonNoReplyAddr}, nil
	}
	if reason := machineMail(in.Headers); reason != "" {
		return Decision{Reason: reason}, nil
	}

	// The message's own date is what says whether the person was away when it was
	// written. A message with no date cannot be placed in the window at all, and
	// guessing current time for it is how a re-import answers old mail.
	if in.Date.IsZero() {
		return Decision{Reason: ReasonUndated}, nil
	}
	start := settings.StartedAt
	if start.IsZero() {
		// A settings row from before the start was recorded: the quiet window is
		// the oldest mail this responder can still call recent.
		start = r.now().AddDate(0, 0, -periodDays(settings.PeriodDays))
	}
	if in.Date.Before(start) {
		return Decision{Reason: ReasonBeforeStart}, nil
	}

	since := r.now().AddDate(0, 0, -periodDays(settings.PeriodDays))
	answered, err := r.Store.AutoRepliedToSince(ctx, accountID, sender, since)
	if err != nil {
		return Decision{}, err
	}
	if answered {
		return Decision{Reason: ReasonAnswered}, nil
	}

	subject := strings.TrimSpace(settings.Subject)
	if subject == "" {
		// The template left the subject open, so the person who wrote to us sees
		// their own subject back instead of a word they did not write.
		subject = strings.TrimSpace(in.Subject)
	}
	if subject == "" {
		subject = "Re: your message"
	}

	if _, err := r.Store.QueueVacationReply(ctx, accountID, sender, subject, settings.Body); err != nil {
		return Decision{}, err
	}
	return Decision{Replied: true, Reason: ReasonQueued}, nil
}

// machineMail names why a message is not from a person, or "" when it is.
func machineMail(headers map[string]string) string {
	if headers == nil {
		return ""
	}
	if v, ok := header(headers, "auto-submitted"); ok && !strings.EqualFold(strings.TrimSpace(v), "no") {
		// RFC 3834: anything but "no" says the message was generated.
		return ReasonAutoSubmit
	}
	switch strings.ToLower(strings.TrimSpace(headerOr(headers, "precedence"))) {
	case "bulk", "list", "junk", "auto_reply":
		return ReasonBulk
	}
	for _, name := range []string{"list-id", "list-unsubscribe", "list-post", "list-help"} {
		if _, ok := header(headers, name); ok {
			return ReasonList
		}
	}
	if v, ok := header(headers, "return-path"); ok {
		// A bounce has no envelope sender: an answer to one is a second bounce.
		if strings.TrimSpace(v) == "" || strings.TrimSpace(v) == "<>" {
			return ReasonNullSender
		}
	}
	return ""
}

// header reads a header the way the parser stored it: name folded, first value.
func header(headers map[string]string, name string) (string, bool) {
	for k, v := range headers {
		if strings.EqualFold(k, name) {
			return v, strings.TrimSpace(v) != ""
		}
	}
	return "", false
}

func headerOr(headers map[string]string, name string) string {
	v, _ := header(headers, name)
	return v
}

// localPart is the address before the @, or the whole value when there is none.
func localPart(address string) string {
	if at := strings.LastIndex(address, "@"); at > 0 {
		return strings.ToLower(strings.TrimSpace(address[:at]))
	}
	return strings.ToLower(strings.TrimSpace(address))
}

// periodDays bounds a stored period to something a responder can use: a zero or
// negative window would answer every message twice, which is the one thing this
// must never do.
func periodDays(days int) int {
	if days < store.MinVacationPeriodDays {
		return store.DefaultVacationPeriodDays
	}
	if days > store.MaxVacationPeriodDays {
		return store.MaxVacationPeriodDays
	}
	return days
}

// Validate judges a posted settings body before it is stored, so the screen shows
// the same refusal the responder would otherwise apply silently.
func Validate(v store.VacationSettings) error {
	v = v.Normalise()
	if v.PeriodDays < store.MinVacationPeriodDays || v.PeriodDays > store.MaxVacationPeriodDays {
		return fmt.Errorf("the period must be between %d and %d days",
			store.MinVacationPeriodDays, store.MaxVacationPeriodDays)
	}
	if len([]rune(v.Subject)) > store.VacationSubjectWidth {
		return fmt.Errorf("the subject is longer than %d characters", store.VacationSubjectWidth)
	}
	if len([]rune(v.Body)) > store.VacationBodyWidth {
		return fmt.Errorf("the message is longer than %d characters", store.VacationBodyWidth)
	}
	if v.Enabled && strings.TrimSpace(v.Body) == "" {
		return fmt.Errorf("a message is needed before the responder can be switched on")
	}
	return nil
}
