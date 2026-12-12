package ai

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// MinQueryLength is where a query stops being worth a round trip to the model.
//
// Short strings embed to something, but that something is dominated by whatever
// the model does with fragments: the results are noise wearing the costume of a
// semantic match, and they arrive several hundred milliseconds late. Lexical
// search is better at short queries anyway, which is the case this cedes to it.
const MinQueryLength = 4

// SearchLimit is one page of semantic matches. The same number the inbox list
// shows before scrolling, because these are appended to a page of results.
const SearchLimit = 25

// Stored is one embedded message, as the search reads it.
//
// The display fields travel with the vector so a matched row can be drawn
// without a second query per hit, and so the rows and the scores come from one
// statement: two reads could disagree about which messages exist.
type Stored struct {
	MessageID int32
	Subject   string
	From      string
	When      time.Time
	// Vector is the stored embedding. It is expected to be unit length, and it
	// is normalised again on the way in because a row written by another tool —
	// the PHP server, a fixture — need not be.
	Vector []float32
}

// VectorSource is the person's stored embeddings, and only theirs.
//
// Scoped by user id inside the query rather than by the caller, because the
// caller is an HTTP handler and a filter it forgets is somebody else's mail
// ranked under a search box. The model and the width are part of the query for
// the reason the reference gives: vectors from two models are not comparable,
// and on a real[] column a 768-wide query against 1024-wide rows is compared
// over the first 768 components and answers a plausible number that means
// nothing.
type VectorSource interface {
	Vectors(ctx context.Context, userID int32, model string, dimensions int) ([]Stored, error)
}

// Hit is one semantic match. Match is always "semantic", and it is in the answer
// so a screen can label the row and a person can see that it came from meaning
// rather than from words.
type Hit struct {
	MessageID int32   `json:"messageId"`
	Subject   string  `json:"subject"`
	From      string  `json:"from"`
	Date      string  `json:"date"`
	Score     float64 `json:"score"`
	Match     string  `json:"match"`
}

// SearchResult is one search: hits, or the reason there are none.
type SearchResult struct {
	// Skipped is why the pass did not run. Empty means it did.
	Skipped  Problem `json:"skipped,omitempty"`
	Sentence string  `json:"sentence,omitempty"`
	Hits     []Hit   `json:"hits"`
}

// Searcher runs one semantic pass over one person's mail.
type Searcher struct {
	Config  Config
	Prefs   AiPrefs
	Vectors VectorSource
	// Limit caps the page. Zero uses SearchLimit.
	Limit int
}

// Search embeds the query once and ranks the closest messages.
//
// The failure modes are returns, not fallbacks: a feature that is off, an
// endpoint that is down and a query that is too short all come back as a
// Skips with a sentence, and the caller prints it. The reference's own
// docblock is the argument (SemanticQuery.php:20): an operator switches this on,
// the box is unplugged, and every search quietly answers with less than the
// person expects — nothing errors, nothing is logged where they can see it, and
// the feature gets blamed for a cable.
func (s Searcher) Search(ctx context.Context, userID int32, query string) (SearchResult, error) {
	text := strings.TrimSpace(query)

	// Asked before the length check, and that order is deliberate: "you typed two
	// letters" is the wrong thing to tell somebody on a server where the feature
	// is switched off entirely.
	availability := s.Config.Availability(FeatureSearch, s.Prefs)
	if !availability.Usable() {
		return SearchResult{
			Skipped:  availability.Problem,
			Sentence: availability.Problem.Sentence(FeatureSearch),
			Hits:     []Hit{},
		}, nil
	}

	if utf8.RuneCountInString(text) < MinQueryLength {
		return SearchResult{
			Skipped:  ProblemQueryTooShort,
			Sentence: ProblemQueryTooShort.Sentence(FeatureSearch),
			Hits:     []Hit{},
		}, nil
	}

	client, err := s.Config.Endpoint()
	if err != nil {
		return SearchResult{}, err
	}

	// The instruction goes on the QUERY, and only here. Embedding models are
	// asymmetric — trained to be told which side of a search they are looking at
	// — and an unlabelled query is treated as one more document. A mailbox is
	// mostly boilerplate, so an unlabelled query lands nearest the most
	// boilerplate thing in it: measured in the reference on qwen3-embedding:0.6b,
	// "mails about food" ranked five newsletters above every mail about food.
	//
	// Not applied to the stored documents, which is what makes it free to change:
	// nothing in the mailbox has to be re-indexed when this setting moves, and
	// there is no window in which half the vectors were made under one rule.
	// The instruction is concatenated exactly as stored: its own trailing space is
	// the separator between the instruction and the words the person typed, so
	// trimming it here would send "Query:invoice".
	vector, err := client.Embed(ctx, s.Config.EmbeddingModel, s.Config.QueryInstruction+text)
	if err != nil {
		return SearchResult{}, err
	}

	unit, ok := unitVector(vector)
	if !ok {
		return SearchResult{}, errors.New("the embedding model answered a vector that cannot be normalised, so nothing can be compared with it")
	}
	if s.Vectors == nil {
		return SearchResult{}, errors.New("this server has no index to search")
	}

	stored, err := s.Vectors.Vectors(ctx, userID, s.Config.EmbeddingModel, len(unit))
	if err != nil {
		return SearchResult{}, fmt.Errorf("read stored embeddings: %w", err)
	}

	limit := s.Limit
	if limit <= 0 {
		limit = SearchLimit
	}
	threshold := s.Config.MinSimilarity
	if threshold <= 0 {
		threshold = DefaultMinSimilarity
	}

	hits := make([]Hit, 0, len(stored))
	for _, row := range stored {
		doc, ok := unitVector(row.Vector)
		if !ok || len(doc) != len(unit) {
			continue
		}
		score := dot(unit, doc)
		if score < threshold {
			continue
		}
		hits = append(hits, Hit{
			MessageID: row.MessageID,
			Subject:   row.Subject,
			From:      row.From,
			Date:      row.When.UTC().Format(time.RFC3339),
			Score:     math.Round(score*1000) / 1000,
			Match:     "semantic",
		})
	}

	// Strongest first, and the id breaks a tie so two runs over one mailbox
	// answer in the same order.
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].MessageID < hits[j].MessageID
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}

	return SearchResult{Hits: hits}, nil
}

// unitVector normalises, and refuses a vector that has no direction.
//
// A vector of zeros stores without complaint and matches nothing, forever, which
// is the shape of a bug nobody reports: the feature looks like it is not very
// good rather than broken.
func unitVector(v []float32) ([]float32, bool) {
	var sum float64
	for _, component := range v {
		f := float64(component)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, false
		}
		sum += f * f
	}
	if sum == 0 {
		return nil, false
	}
	norm := math.Sqrt(sum)
	out := make([]float32, len(v))
	for i, component := range v {
		out[i] = float32(float64(component) / norm)
	}
	return out, true
}

// dot is cosine similarity, because both sides are unit length.
func dot(a, b []float32) float64 {
	var sum float64
	for i := range a {
		sum += float64(a[i]) * float64(b[i])
	}
	return sum
}
