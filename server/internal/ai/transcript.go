package ai

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"unicode/utf8"
)

// TranscriptBudget is how much of a conversation is sent, in characters.
// Measured, not chosen: the reference arrives at the same 8000 from two
// ceilings, and the smaller one is silent (ThreadSummariser.php:93). Nothing
// arrives from the endpoint between the request and the first token, so a
// model that is asked for more than its context holds truncates the prompt
// itself — HTTP 200, no error anywhere, a summary confidently about the wrong
// end of the conversation.
const TranscriptBudget = 8000

// FullCeiling bounds a conversation asked for whole. Above it the clip still
// applies: one thread that is not bounded would ask the host for a context
// window it has no memory to allocate.
const FullCeiling = 96000

// The two absences, announced inside the text.
//
// The marker is English inside a possibly German transcript on purpose: it is a
// note about the document, not part of it. A model told the conversation was cut
// says so; a model handed a silently truncated one invents the middle, and an
// invented middle is indistinguishable from a real one to the person who asked
// for a summary so they would not have to read the messages.
const (
	// elision marks whole turns dropped from the middle. %d is how many: two
	// dropped turns and forty are different documents, and a reader told forty
	// knows to open the thread.
	elisionFmt = "[… %d messages omitted here …]"
	// elisionMark is the part of it with no placeholder, so IsPartial recognises
	// a marker that has already been formatted.
	elisionMark = " messages omitted here …]"
	// clippedFmt is one turn that is not all here.
	clippedMark = "[… the rest of this message is not shown …]"
)

// Turn is one message as the model sees it.
type Turn struct {
	// From is the header line's own rendering: "Name <address>".
	From string
	// Body is the readable text, without markup.
	Body string
	// Unreadable marks a message whose text may not go to a model. It counts as
	// a turn with no text rather than not existing, because dropping it would
	// silently close a gap in the conversation.
	Unreadable bool
}

// Transcript is the conversation as the one piece of text a summary is made
// from, and the one piece of text its freshness is measured against.
//
// Built FORWARDS, which is the opposite of a reply's context. The opening of a
// thread is the request — what this is about, who asked, what for — and
// everything after it is qualification: drop the opening and the summary
// describes the last three replies to a question it never states. So this keeps
// the head, keeps the newest turn as well, and drops the middle, where the "as
// discussed" and the scheduling live.
func Transcript(turns []Turn, full bool) string {
	if len(turns) == 0 {
		return ""
	}

	limit := turnLimit()
	if full {
		limit = FullCeiling
	}

	blocks := make([]string, 0, len(turns))
	for _, turn := range turns {
		blocks = append(blocks, block(turn, limit))
	}
	if full {
		// The point of a full run is that nothing is dropped, so the ceiling above
		// is what holds the total down and the clip inside block() still says so.
		return strings.Join(blocks, "\n\n")
	}
	return strings.Join(trimmed(blocks), "\n\n")
}

// turnLimit is two thirds of the budget.
//
// Dropping whole turns is not a bound on its own: trimmed() keeps the first and
// the last whatever they cost, so on a two-message thread the budget was never
// applied at all. One deeply forwarded mail is a single turn of several hundred
// kilobytes, and it went to the model whole. Two thirds, so a thread that really
// is one long mail and one "yes" still summarises the long mail, while two
// oversized turns together cannot exceed the budget by more than a third.
func turnLimit() int { return TranscriptBudget * 2 / 3 }

// block is one turn as the model sees it.
func block(turn Turn, limit int) string {
	body := ""
	if !turn.Unreadable {
		body = turn.Body
	}
	body = strings.TrimSpace(body)

	if utf8.RuneCountInString(body) > limit {
		body = clipRunes(body, limit) + "\n" + clippedMark
	}

	if body == "" {
		return "From: " + strings.TrimSpace(turn.From)
	}
	return strings.TrimSpace("From: " + strings.TrimSpace(turn.From) + "\n" + body)
}

// trimmed is the head, the gap, and the newest turn.
//
// The last block is reserved BEFORE the head is filled: fill first and the newest
// turn is the one thing guaranteed not to fit. The first block is kept whatever
// it costs, because a transcript with nothing in it is refused outright and a
// head that is over budget is still the request the thread is about.
//
// +2 on every cost is the blank line the blocks are joined with, counted before
// the block is kept, so the budget describes what is sent and not what was
// intended.
func trimmed(blocks []string) []string {
	total := 0
	for _, b := range blocks {
		total += utf8.RuneCountInString(b) + 2
	}
	if total <= TranscriptBudget || len(blocks) == 1 {
		return blocks
	}

	last := blocks[len(blocks)-1]
	reserved := utf8.RuneCountInString(last) + 2 + len(fmt.Sprintf(elisionFmt, len(blocks))) + 2

	kept := make([]string, 0, len(blocks))
	spent := 0
	for _, b := range blocks[:len(blocks)-1] {
		cost := utf8.RuneCountInString(b) + 2
		if len(kept) > 0 && spent+cost+reserved > TranscriptBudget {
			break
		}
		kept = append(kept, b)
		spent += cost
	}

	dropped := len(blocks) - len(kept) - 1
	if dropped == 0 {
		// The reservation was pessimistic by exactly the marker: everything fits
		// after all, and announcing a gap that is not there would be a lie about
		// the one thing the marker exists to be honest about.
		return blocks
	}

	return append(kept, fmt.Sprintf(elisionFmt, dropped), last)
}

// IsPartial reports whether the model was shown less than the whole
// conversation.
//
// Read back off the transcript rather than carried beside it, so a caller that
// has the text cannot hold the wrong answer about it: both kinds of absence
// count, because the reader's question is not which mechanism trimmed it.
func IsPartial(transcript string) bool {
	return strings.Contains(transcript, clippedMark) || strings.Contains(transcript, elisionMark)
}

// Fingerprint is the staleness key: a hash of the transcript.
//
// Over the transcript and not over the thread, which is what makes it total: a
// new message, a deleted one, a draft edited in place and a row re-pointed into
// the thread all change this string, while marking read, starring or labelling
// do not appear in it at all. Changing TranscriptBudget or a marker invalidates
// every stored summary automatically, which is correct — a summary built from
// different material is a different summary.
func Fingerprint(transcript string) string {
	sum := sha256.Sum256([]byte(transcript))
	return hex.EncodeToString(sum[:])
}

// clipRunes cuts to n runes, never splitting one.
func clipRunes(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n])
}
