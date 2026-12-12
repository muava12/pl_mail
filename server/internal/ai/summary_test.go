package ai

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// asError is errors.As with the target spelled out, so a test reads as one line.
func asError(err error, target **Error) bool { return errors.As(err, target) }

// turns builds n messages whose bodies are `size` characters each.
func turns(n, size int) []Turn {
	out := make([]Turn, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, Turn{
			From: "Person " + string(rune('A'+i)) + " <person" + string(rune('a'+i)) + "@example.test>",
			Body: strings.Repeat("body ", size/5),
		})
	}
	return out
}

func TestSummariseAsksTheEndpointAndReadsItBack(t *testing.T) {
	fake := newFakeEndpoint(t)
	cfg := fake.configured()

	result, err := Summariser{Config: cfg}.Summarise(t.Context(), []Turn{
		{From: "Alice <alice@example.test>", Body: "Can we move the review to Thursday?"},
		{From: "Bob <bob@example.test>", Body: "Thursday works. I will send the invite."},
	})
	if err != nil {
		t.Fatalf("summarise: %v", err)
	}

	if result.Text != "Line one.\nLine two." {
		t.Errorf("text = %q, want the endpoint's answer", result.Text)
	}
	if result.Partial {
		t.Error("partial = true, want false: both messages fit the budget")
	}
	if result.Omitted != 0 {
		t.Errorf("omitted = %d, want 0", result.Omitted)
	}
	if result.Fingerprint == "" {
		t.Error("fingerprint is empty, want the hash a caller compares later")
	}

	// The prompt is the one that was actually sent, not one this test rebuilt.
	messages, _ := fake.lastChatBody["messages"].([]any)
	if len(messages) != 2 {
		t.Fatalf("messages = %d, want the instruction and the transcript", len(messages))
	}
	system, _ := messages[0].(map[string]any)
	if content, _ := system["content"].(string); content != summaryPrompt {
		t.Error("the first message is not the shipped summary instruction")
	}
	user, _ := messages[1].(map[string]any)
	transcript, _ := user["content"].(string)
	if !strings.Contains(transcript, "Thursday works. I will send the invite.") {
		t.Errorf("transcript = %q, want the conversation's own words", transcript)
	}
}

func TestLongThreadReportsThatItWasCut(t *testing.T) {
	// Forty turns of two thousand characters is eighty thousand: ten times the
	// budget, so whole turns have to go.
	long := turns(40, 2000)

	transcript := Transcript(long, false)
	if !IsPartial(transcript) {
		t.Fatal("a trimmed transcript does not report itself as partial")
	}

	fake := newFakeEndpoint(t)
	result, err := Summariser{Config: fake.configured()}.Summarise(t.Context(), long)
	if err != nil {
		t.Fatalf("summarise: %v", err)
	}
	if !result.Partial {
		t.Error("partial = false, want true: the model saw less than the thread")
	}
	if result.Omitted <= 0 {
		t.Errorf("omitted = %d, want the number of turns that did not fit", result.Omitted)
	}
	if result.Omitted >= len(long) {
		t.Errorf("omitted = %d of %d, want the newest turn kept", result.Omitted, len(long))
	}

	// The head and the newest turn are the two the summary needs most.
	if !strings.Contains(transcript, strings.TrimSpace(long[0].Body)) {
		t.Error("the opening turn was dropped, and it is the request the thread is about")
	}
	if !strings.Contains(transcript, strings.TrimSpace(long[len(long)-1].Body)) {
		t.Error("the newest turn was dropped, and it is where the conversation got to")
	}
}

func TestOneOversizedTurnIsClippedAndAnnounced(t *testing.T) {
	// A single deeply forwarded mail is one turn of several hundred kilobytes,
	// and dropping whole turns is not a bound on its own.
	huge := []Turn{
		{From: "Alice <alice@example.test>", Body: strings.Repeat("forwarded chain ", 200_000)},
		{From: "Bob <bob@example.test>", Body: "yes"},
	}

	transcript := Transcript(huge, false)
	if !IsPartial(transcript) {
		t.Fatal("a clipped turn does not report itself as partial")
	}
	if len(transcript) > TranscriptBudget+2_000 {
		t.Errorf("transcript = %d characters, want it inside the budget", len(transcript))
	}

	fake := newFakeEndpoint(t)
	result, err := Summariser{Config: fake.configured()}.Summarise(t.Context(), huge)
	if err != nil {
		t.Fatalf("summarise: %v", err)
	}
	if !result.Partial {
		t.Error("partial = false, want true: the model saw half of a message")
	}
}

func TestFeatureOffMakesNoRequestAtAll(t *testing.T) {
	fake := newFakeEndpoint(t)

	cfg := fake.configured()
	cfg.Enabled = false // the server's master switch, which is the default

	_, err := Summariser{Config: cfg}.Summarise(t.Context(), turns(3, 200))
	if err == nil {
		t.Fatal("a switched-off feature produced a summary")
	}

	var refused *Refused
	if !errors.As(err, &refused) {
		t.Fatalf("error is %T, want a refusal with a sentence", err)
	}
	if refused.Problem != ProblemOff {
		t.Errorf("problem = %q, want %q", refused.Problem, ProblemOff)
	}
	if !strings.Contains(err.Error(), "Settings → AI") {
		t.Errorf("message = %q, want a sentence naming where it is switched on", err.Error())
	}

	// The whole point: off means the endpoint is not touched, so nothing of
	// somebody's mail leaves the server.
	if got := fake.calls.Load(); got != 0 {
		t.Errorf("%d requests reached the endpoint, want 0 while the feature is off", got)
	}
}

func TestPersonSwitchedOffMakesNoRequestEither(t *testing.T) {
	fake := newFakeEndpoint(t)
	prefs := AiPrefs{SummaryOff: true}

	_, err := Summariser{Config: fake.configured(), Prefs: prefs}.Summarise(t.Context(), turns(3, 200))
	if err == nil {
		t.Fatal("a feature the person switched off produced a summary")
	}
	var refused *Refused
	if !errors.As(err, &refused) || refused.Problem != ProblemPersonalOff {
		t.Fatalf("error = %v, want the person's own switch named", err)
	}
	if got := fake.calls.Load(); got != 0 {
		t.Errorf("%d requests reached the endpoint, want 0", got)
	}
}

func TestHalfAConfigurationSaysWhichFieldIsMissing(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.SearchEnabled = true
	cfg.SummaryEnabled = true
	// On, and no address and no model.

	_, err := Summariser{Config: cfg}.Summarise(t.Context(), turns(2, 50))
	if err == nil {
		t.Fatal("an unconfigured feature produced a summary")
	}
	var refused *Refused
	if !errors.As(err, &refused) || refused.Problem != ProblemNotConfigured {
		t.Fatalf("error = %v, want not_configured", err)
	}
	if !strings.Contains(err.Error(), "address or the model is missing") {
		t.Errorf("message = %q, want the missing field named", err.Error())
	}

	missing := cfg.Missing(FeatureSummary)
	if len(missing) != 2 || missing[0] != "baseUrl" || missing[1] != "chatModel" {
		t.Errorf("missing = %v, want baseUrl and chatModel", missing)
	}
	if got := cfg.Missing(FeatureSearch); len(got) != 2 || got[1] != "embeddingModel" {
		t.Errorf("missing for search = %v, want the embedding model", got)
	}
}

func TestFailingEndpointSurfacesItsOwnWords(t *testing.T) {
	fake := newFakeEndpoint(t)
	fake.chatStatus = 500

	_, err := Summariser{Config: fake.configured()}.Summarise(t.Context(), turns(3, 200))
	if err == nil {
		t.Fatal("a 500 endpoint produced a summary, want a readable failure")
	}
	var endpointErr *Error
	if !asError(err, &endpointErr) {
		t.Fatalf("error is %T, want *Error", err)
	}
	if endpointErr.Kind != KindRefused {
		t.Errorf("kind = %q, want refused", endpointErr.Kind)
	}
	if !strings.Contains(endpointErr.Error(), "refused the request") || !strings.Contains(endpointErr.Error(), "500") {
		t.Errorf("message = %q, want the status and what to check", endpointErr.Error())
	}
}

func TestASingleMessageIsNotAConversation(t *testing.T) {
	fake := newFakeEndpoint(t)
	_, err := Summariser{Config: fake.configured()}.Summarise(context.Background(), turns(1, 100))
	if !errors.Is(err, ErrNoThread) {
		t.Fatalf("error = %v, want ErrNoThread: a summary of one message is the message", err)
	}
	if got := fake.calls.Load(); got != 0 {
		t.Errorf("%d requests reached the endpoint, want 0", got)
	}
}
