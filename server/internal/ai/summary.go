package ai

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// summaryPrompt is the shipped instruction, ported from the reference's
// PromptRules::SUMMARY (PromptRules.php:122). It is the part that gets tuned, so
// it is one constant rather than a sentence inside the calling function.
//
// Three lines and no markdown because the card draws its own bullets; outcome
// before history because a summary is read instead of the mail; and "state only
// what the messages actually say" because a summary is a statement about
// somebody else's mail, presented as fact, to a reader who does not check it
// against the messages underneath.
const summaryPrompt = "You summarise email conversations. Write only the summary:" +
	" no preamble about what you are doing, no heading, no closing remark, and no markdown." +
	" Give AT MOST THREE LINES, one per line, and no bullet characters — the card draws those." +
	" Each line is one short sentence carrying one thing that happened or one thing that is" +
	" still open. There is no opening paragraph — the first line is already the summary." +
	" Prefer the outcome to the history: where a conversation reached a decision, say what it was" +
	" and leave out the steps that led to it. Leave out greetings, thanks, apologies and" +
	" sign-offs entirely; they are never the point of the conversation. State only what the" +
	" messages actually say — never infer an outcome that is not written down, and say so when" +
	" something was asked and left unanswered. Name people the way the messages name them."

// MinMessages is the shortest conversation worth summarising: one message is a
// message, and a "summary" of it is the message with its words changed.
const MinMessages = 2

// Summary is what one conversation came to.
type Summary struct {
	Text string
	// Partial says the model was shown less than the whole thread. It travels
	// with the text because a reader deciding whether to open the thread needs
	// it, and because a summary that hides its own cut is worse than none.
	Partial bool
	// Omitted is how many whole turns did not fit. Zero when only a single turn
	// was clipped.
	Omitted int
	// Fingerprint is the hash of the transcript this was built from, so a caller
	// can tell later whether the stored summary still describes the thread.
	Fingerprint      string
	PromptTokens     int
	CompletionTokens int
}

// Summariser turns one conversation into a summary, or says why it cannot.
//
// Availability is checked HERE rather than by the caller, so a route that
// forgets to ask cannot reach a model for a feature the server has off. That is
// the same rule the reference puts inside AiAssistant rather than trusting its
// call sites.
type Summariser struct {
	Config Config
	Prefs  AiPrefs
	// Full sends the whole conversation up to FullCeiling, for a once-per-thread
	// run that is not on a screen's clock. Off is the interactive budget.
	Full bool
}

// Summarise asks the model about a conversation.
func (s Summariser) Summarise(ctx context.Context, turns []Turn) (Summary, error) {
	availability := s.Config.Availability(FeatureSummary, s.Prefs)
	if !availability.Usable() {
		return Summary{}, &Refused{Feature: FeatureSummary, Problem: availability.Problem}
	}
	if len(turns) < MinMessages {
		return Summary{}, fmt.Errorf("%w: a summary needs at least %d messages", ErrNoThread, MinMessages)
	}

	transcript := Transcript(turns, s.Full)
	if strings.TrimSpace(transcript) == "" {
		return Summary{}, fmt.Errorf("%w: no message in this conversation has text to summarise", ErrNoThread)
	}

	client, err := s.Config.Endpoint()
	if err != nil {
		return Summary{}, err
	}

	messages := []Message{
		{Role: "system", Content: summaryPrompt},
		{Role: "user", Content: transcript},
	}

	// A transcript that had to be cut is the long answer, and a long answer is
	// what a proxy in front of the model cuts off: it sees a POST that says
	// nothing for a hundred seconds and closes it, which arrives here as a
	// timeout with no model at the other end of it. So the cut threads are asked
	// for token by token, and the whole thread — one or two hundred words, one
	// round trip — is asked for whole. Same Answer either way; nothing below this
	// line knows which was used.
	var answer Answer
	if IsPartial(transcript) {
		answer, err = client.ChatStream(ctx, s.Config.ChatModel, messages, nil)
	} else {
		answer, err = client.Chat(ctx, s.Config.ChatModel, messages)
	}
	if err != nil {
		return Summary{}, err
	}

	return Summary{
		Text:             answer.Text,
		Partial:          IsPartial(transcript),
		Omitted:          omittedCount(transcript),
		Fingerprint:      Fingerprint(transcript),
		PromptTokens:     answer.PromptTokens,
		CompletionTokens: answer.CompletionTokens,
	}, nil
}

// omittedCount reads the elision marker back off the transcript.
//
// Read rather than carried, for the reason the transcript is one function: a
// count passed beside the text would be a second copy of a fact the text already
// holds, and the two would disagree the first time either was tuned.
func omittedCount(transcript string) int {
	match := elisionPattern.FindStringSubmatch(transcript)
	if match == nil {
		return 0
	}
	n, err := strconv.Atoi(match[1])
	if err != nil {
		return 0
	}
	return n
}

// elisionPattern is elisionFmt as a matcher. A pattern beside the format string
// rather than a second spelling of it in prose.
var elisionPattern = regexp.MustCompile(`\[… ([0-9]+) messages omitted here …\]`)

// Refused is a feature that was asked for while it was switched off or not set
// up. It is an error rather than an empty answer, because the whole point of
// this package is that no route reports a switch as an empty result.
type Refused struct {
	Feature Feature
	Problem Problem
}

func (r *Refused) Error() string { return r.Problem.Sentence(r.Feature) }

// Is lets a caller ask errors.Is(err, ErrFeatureOff) without matching its own
// error strings.
func (r *Refused) Is(target error) bool {
	return target == ErrFeatureOff
}

// ErrFeatureOff matches any refusal, whatever the switch behind it was.
var ErrFeatureOff = errors.New("ai: feature is off")

// AsRefused reports whether an error is a refusal, and returns it.
func AsRefused(err error) (*Refused, bool) {
	var refused *Refused
	if errors.As(err, &refused) {
		return refused, true
	}
	return nil, false
}
