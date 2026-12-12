package ai

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"
)

// memVectors is one mailbox's stored embeddings.
type memVectors struct {
	rows    []Stored
	queried bool
	model   string
	dims    int
}

func (m *memVectors) Vectors(_ context.Context, _ int32, model string, dimensions int) ([]Stored, error) {
	m.queried, m.model, m.dims = true, model, dimensions
	return m.rows, nil
}

func stored(id int32, vector []float32) Stored {
	return Stored{
		MessageID: id,
		Subject:   "Subject " + string(rune('A'+id)),
		From:      "Person <person@example.test>",
		When:      time.Date(2026, 3, int(id)+1, 10, 0, 0, 0, time.UTC),
		Vector:    vector,
	}
}

func TestSearchRanksByMeaningAndLabelsEveryHit(t *testing.T) {
	fake := newFakeEndpoint(t)
	vectors := &memVectors{rows: []Stored{
		stored(1, []float32{1, 0}),     // 0.6 against the query
		stored(2, []float32{0.6, 0.8}), // the query itself
		stored(3, []float32{0, 1}),     // 0.8 against the query
	}}

	result, err := Searcher{Config: fake.configured(), Vectors: vectors}.
		Search(t.Context(), 7, "invoice from the printer")
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if result.Skipped != "" {
		t.Fatalf("skipped = %q, want the pass to have run", result.Skipped)
	}
	if len(result.Hits) != 3 {
		t.Fatalf("hits = %d, want 3 above the threshold", len(result.Hits))
	}

	// Strongest first: the query's own vector, then the orthogonal pair by score.
	if result.Hits[0].MessageID != 2 {
		t.Errorf("first hit = %d, want the closest vector", result.Hits[0].MessageID)
	}
	if result.Hits[1].Score < result.Hits[2].Score {
		t.Errorf("hits are not ordered by score: %v", result.Hits)
	}
	for _, hit := range result.Hits {
		if hit.Match != "semantic" {
			t.Errorf("hit %d labelled %q, want every semantic row to say so", hit.MessageID, hit.Match)
		}
	}

	// The width the query was embedded at travels into the read, so the ranking
	// can never compare two spaces.
	if vectors.dims != 2 || vectors.model != "embed-model" {
		t.Errorf("read at %s/%d, want embed-model/2", vectors.model, vectors.dims)
	}
}

func TestSearchDropsWhatIsBelowTheThreshold(t *testing.T) {
	fake := newFakeEndpoint(t)
	cfg := fake.configured()
	cfg.MinSimilarity = 0.9

	vectors := &memVectors{rows: []Stored{
		stored(1, []float32{1, 0}),
		stored(2, []float32{0.6, 0.8}),
	}}

	result, err := Searcher{Config: cfg, Vectors: vectors}.Search(t.Context(), 7, "a long enough query")
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(result.Hits) != 1 || result.Hits[0].MessageID != 2 {
		t.Fatalf("hits = %v, want only the vector at or above 0.9", result.Hits)
	}
}

func TestSearchNeverReturnsAVectorThatIsNotANumber(t *testing.T) {
	fake := newFakeEndpoint(t)
	vectors := &memVectors{rows: []Stored{
		stored(1, []float32{0, 0}),
		stored(2, []float32{float32(math.NaN()), 0}),
		stored(3, []float32{0.6, 0.8}),
	}}

	result, err := Searcher{Config: fake.configured(), Vectors: vectors}.
		Search(t.Context(), 7, "a long enough query")
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(result.Hits) != 1 || result.Hits[0].MessageID != 3 {
		t.Fatalf("hits = %v, want the one real vector", result.Hits)
	}
}

func TestSearchOffMakesNoRequestAndSaysWhy(t *testing.T) {
	fake := newFakeEndpoint(t)
	cfg := fake.configured()
	cfg.SearchEnabled = false

	vectors := &memVectors{}
	result, err := Searcher{Config: cfg, Vectors: vectors}.Search(t.Context(), 7, "invoice")
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if result.Skipped != ProblemOff {
		t.Errorf("skipped = %q, want %q", result.Skipped, ProblemOff)
	}
	if !strings.Contains(result.Sentence, "switched off") {
		t.Errorf("sentence = %q, want a readable reason", result.Sentence)
	}
	if got := fake.calls.Load(); got != 0 {
		t.Errorf("%d requests reached the endpoint, want 0", got)
	}
	if vectors.queried {
		t.Error("the mailbox was read for a feature that is off")
	}
}

func TestShortQueryCedesToLexicalSearch(t *testing.T) {
	fake := newFakeEndpoint(t)
	vectors := &memVectors{}

	result, err := Searcher{Config: fake.configured(), Vectors: vectors}.Search(t.Context(), 7, "ab")
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if result.Skipped != ProblemQueryTooShort {
		t.Errorf("skipped = %q, want query_too_short", result.Skipped)
	}
	if got := fake.calls.Load(); got != 0 {
		t.Errorf("%d requests reached the endpoint, want 0 for four characters or fewer", got)
	}
}

func TestSearchFailureIsAnErrorNotAnEmptyList(t *testing.T) {
	// A configuration that points nowhere: the client cannot build a request.
	cfg := DefaultConfig()
	cfg.Enabled, cfg.SearchEnabled = true, true
	cfg.BaseURL, cfg.EmbeddingModel = "http://127.0.0.1:1/v1", "embed-model"

	_, err := Searcher{Config: cfg}.Search(t.Context(), 7, "a long enough query")
	if err == nil {
		t.Fatal("an unreachable endpoint produced an empty result instead of a failure")
	}
	var endpointErr *Error
	if !asError(err, &endpointErr) {
		t.Fatalf("error is %T, want *Error", err)
	}
	if !strings.Contains(endpointErr.Error(), "could not be reached") {
		t.Errorf("message = %q, want a readable failure", endpointErr.Error())
	}
}

func TestAvailabilityIsTheCeilingAndTheFloor(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled, cfg.SearchEnabled, cfg.SummaryEnabled = true, true, true
	cfg.BaseURL, cfg.EmbeddingModel = "http://model.test/v1", "embed-model"

	// Nothing a person stored can get past a false from the row above it.
	off := cfg
	off.Enabled = false
	if a := off.Availability(FeatureSearch, AiPrefs{}); a.Usable() {
		t.Error("a person's default switch let a switched-off server through")
	}

	if a := cfg.Availability(FeatureSearch, AiPrefs{SearchOff: true}); a.Usable() || a.Problem != ProblemPersonalOff {
		t.Errorf("availability = %+v, want the person's own switch to subtract", a)
	}

	if a := cfg.Availability(FeatureSearch, AiPrefs{}); !a.Usable() {
		t.Errorf("availability = %+v, want both switches and the model to add up", a)
	}

	// The summary needs a chat model, which this configuration does not have.
	if a := cfg.Availability(FeatureSummary, AiPrefs{}); a.Problem != ProblemNotConfigured {
		t.Errorf("problem = %q, want not_configured: no chat model is named", a.Problem)
	}

	// errors.Is against the sentinel, so a caller does not match on words.
	refused := &Refused{Feature: FeatureSearch, Problem: ProblemPersonalOff}
	if !errors.Is(refused, ErrFeatureOff) {
		t.Error("a refusal does not match ErrFeatureOff")
	}
}
