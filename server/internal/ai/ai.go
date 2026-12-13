// Package ai is the port's one door to a language model.
//
// One configuration, two features: search by meaning over the signed-in person's
// own mail, and a summary of one conversation. The endpoint speaks one of two
// dialects — the OpenAI request format (llama.cpp, vLLM, LM Studio, LiteLLM, a
// hosted provider, Ollama under /v1) or Ollama's own API — and asks it three
// things: a completion (whole or streamed), an embedding, and a model list. Those
// three are what every one of those servers implements; reaching past them would
// work against one server and be reported as broken by the rest.
//
// OFF BY DEFAULT, AND OFF IS A REAL STATE
// ---------------------------------------
// plMail is a complete mail client with this package doing nothing: no degraded
// search, no empty panel, no nagging card. So every entry point asks
// Config.Availability first, and the answer is a plain no until two switches
// agree — the server's (ai_settings, set in Settings → AI) and the person's
// (AiPrefs, their own row) — and the endpoint and model are both named. Three
// conditions, because two of them are the ones people actually get wrong:
// switched on with no address, or an address with no model.
//
// NO SILENT NOTHING
// -----------------
// Every refusal here carries a sentence: Availability.Sentence, or an *Error
// from the client. A screen that printed an empty list for "the box is
// unplugged" would report the feature as working and its results as merely
// poor, which is the failure the reference names SemanticSkipReason for.
//
// THE PERSON'S SWITCH IS A SUBTRACTION, NEVER AN ADDITION
// ------------------------------------------------------
// The reference stores each of the person's answers as OFF ("ai_search_off"),
// and this port keeps that spelling and those columns. A field spelled
// "searchEnabled" on the user row would be one `?? settings.Search` away from
// letting a person switch on something the server switched off; a field spelled
// "searchOff" cannot express that at all. See AiPrefs.
package ai

import (
	"errors"
	"fmt"
	"strings"
)

// Feature is one purpose a model may be used for.
//
// An enum rather than "is AI on", which is never a question with an answer: it
// is on for a purpose, with a model chosen for that purpose.
type Feature string

const (
	// FeatureSearch needs the embedding model. It is the expensive one per
	// message and the free one per search.
	FeatureSearch Feature = "search"

	// FeatureSummary needs the chat model. It is asked for explicitly by
	// somebody looking at the result, which is what makes its mistakes
	// different from a categoriser's.
	FeatureSummary Feature = "summary"
)

// Label is what a screen calls this feature.
func (f Feature) Label() string {
	switch f {
	case FeatureSearch:
		return "Search by meaning"
	case FeatureSummary:
		return "Summarise a conversation"
	}
	return string(f)
}

// Features is every feature this port runs, in the order a screen draws them.
// The reference has five more (categorisation, writing help, translation,
// contact help, tab sorting); each lands with its own screen and its own
// columns, and naming them here before they exist would be a switch that
// switches nothing.
var Features = []Feature{FeatureSearch, FeatureSummary}

// Problem is why a feature cannot run. The zero value means it can.
type Problem string

const (
	// ProblemOff is the server's switch. Silent by design in the reference: an
	// installation that never switched this on has no degraded feature to
	// explain. It is named here anyway, because a settings screen has to say
	// which of the three switches is the one holding the door shut.
	ProblemOff Problem = "off"

	// ProblemNotConfigured is on and unusable: no address, or no model for this
	// feature. Half a setup that will never answer, which nobody is otherwise
	// told about.
	ProblemNotConfigured Problem = "not_configured"

	// ProblemPersonalOff is the person's own answer. Their decision, and the one
	// a notice under the search box must not treat as a fault.
	ProblemPersonalOff Problem = "personal_off"

	// ProblemQueryTooShort is a search of fewer than four characters. Short
	// strings embed to something dominated by whatever the model does with
	// fragments, and lexical search is better at them.
	ProblemQueryTooShort Problem = "query_too_short"
)

// ErrNoThread is a summary asked for a conversation this person has no messages
// in, which is also what a thread id that does not exist answers.
var ErrNoThread = errors.New("ai: no such conversation")

// Provider is which wire format a model host speaks.
//
// Two, because there are two that matter to somebody running their own mail
// client, and they are two spellings of the same three requests rather than two
// vendors. Ollama is the one whose own API is at the root of its port; the other
// is the request shape OpenAI published, which nearly everything else has since
// copied — llama.cpp's server, vLLM, LM Studio, LiteLLM, the hosted providers,
// and Ollama itself under /v1.
//
// WHY "COMPATIBLE" AND NOT A LIST OF VENDORS. A list goes stale between releases
// and refuses a server that works. What is being chosen is a wire format, and an
// operator who knows their endpoint speaks it does not need this port to have
// heard of it.
type Provider string

const (
	// ProviderOpenAI is anything that answers /chat/completions, /embeddings and
	// /models. It is also what an empty Provider means: that is what this port
	// shipped before there were two, and a row written then named no dialect.
	ProviderOpenAI Provider = "openai"

	// ProviderOllama is Ollama's own API: /api/chat, /api/embed, /api/tags.
	ProviderOllama Provider = "ollama"
)

// Providers is every dialect the settings screen offers, in the order it draws
// them: the compatible one first, because it is the one almost everybody points
// this at.
var Providers = []Provider{ProviderOpenAI, ProviderOllama}

// Label is what the screen calls this dialect.
func (p Provider) Label() string {
	switch p {
	case ProviderOllama:
		return "Ollama (its own API)"
	case ProviderOpenAI:
		return "OpenAI-compatible (/chat/completions)"
	}
	return string(p)
}

// Known reports whether this is a dialect this server speaks. It is asked at the
// boundary, where a browser's value arrives, and the answer is a 400 rather than
// a row that names a dialect nothing implements.
func (p Provider) Known() bool {
	switch p {
	case "", ProviderOpenAI, ProviderOllama:
		return true
	}
	return false
}

// orDefault is what a row with no dialect in it means.
func (p Provider) orDefault() Provider {
	if p == "" {
		return ProviderOpenAI
	}
	return p
}

// Dialect is the client that speaks this wire format. An unknown provider answers
// the compatible one, which is the only defensible fallback: it is what every
// caller and every stored row meant before the second dialect existed.
func (p Provider) Dialect() Dialect {
	if p.orDefault() == ProviderOllama {
		return ollamaDialect{}
	}
	return openAIDialect{}
}

// Config is the ai_settings singleton as this port reads it.
//
// The key is absent deliberately: it lives in key, unexported, so no answer and
// no encoding can carry it to a browser by accident. WasKeySet says whether one
// is stored, and the screen masks with that.
type Config struct {
	Enabled          bool     `json:"enabled"`
	Provider         Provider `json:"provider"`
	BaseURL          string   `json:"baseUrl"`
	ChatModel        string   `json:"chatModel"`
	EmbeddingModel   string   `json:"embeddingModel"`
	SearchEnabled    bool     `json:"searchEnabled"`
	SummaryEnabled   bool     `json:"summaryEnabled"`
	MinSimilarity    float64  `json:"minSimilarity"`
	QueryInstruction string   `json:"queryInstruction"`

	// HasKey is whether a token is stored. It is not the token.
	HasKey bool `json:"hasKey"`

	// key is the token, opened, and only ever in memory.
	key string
}

// DefaultMinSimilarity is where a fresh installation starts, and it is the
// reference's measured value for the model it ships rather than a round number:
// cosine similarity is not comparable between models, so a threshold that does
// not travel with the model it filters is wrong on most installations — silently,
// because too tight and too loose both look like the feature not being very good.
const DefaultMinSimilarity = 0.42

// DefaultConfig is what a server with no ai_settings row answers: everything
// off, nothing named.
func DefaultConfig() Config {
	return Config{MinSimilarity: DefaultMinSimilarity}
}

// Missing names the fields this feature still needs. Empty means configured.
//
// The list is what the screen prints, so a person reads the field they have to
// fill in rather than a sentence about "configuration".
func (c Config) Missing(f Feature) []string {
	missing := make([]string, 0, 2)

	if strings.TrimSpace(c.BaseURL) == "" {
		missing = append(missing, "baseUrl")
	}
	switch f {
	case FeatureSearch:
		if strings.TrimSpace(c.EmbeddingModel) == "" {
			missing = append(missing, "embeddingModel")
		}
	case FeatureSummary:
		if strings.TrimSpace(c.ChatModel) == "" {
			missing = append(missing, "chatModel")
		}
	}

	return missing
}

// Availability is what one person may use, and why not when the answer is no.
type Availability struct {
	// Server is the ceiling: the row says this feature may run at all.
	Server bool
	// Ready is whether the endpoint and this feature's model are named.
	Ready bool
	// Personal is the person's own answer. False means they switched it off.
	Personal bool

	Problem Problem
}

// Usable is the one question the callers ask.
func (a Availability) Usable() bool { return a.Problem == "" }

// Sentence is the readable form of Problem, and it is what a screen prints
// beside a disabled switch or under a search box.
func (p Problem) Sentence(f Feature) string {
	switch p {
	case ProblemOff:
		return string(f.Label()) + " is switched off for this server. An administrator turns it on in Settings → AI."
	case ProblemNotConfigured:
		return "This server has switched " + strings.ToLower(string(f.Label())) +
			" on but not finished setting it up: the address or the model is missing. Fill it in at Settings → AI."
	case ProblemPersonalOff:
		return "You switched this off for yourself. Turn it back on in Settings → AI."
	case ProblemQueryTooShort:
		return "Type at least four characters to search by meaning."
	}
	return ""
}

// Availability answers both switches and the configuration for one feature.
//
// Both switches are asked in the order that makes the server's answer a ceiling:
// nothing a person stored can get past a false from the row above it.
func (c Config) Availability(f Feature, p AiPrefs) Availability {
	a := Availability{Personal: p.allows(f)}

	if !c.Enabled || !c.featureSwitch(f) {
		a.Problem = ProblemOff
		return a
	}
	a.Server = true

	if len(c.Missing(f)) > 0 {
		a.Problem = ProblemNotConfigured
		return a
	}
	a.Ready = true

	if !a.Personal {
		a.Problem = ProblemPersonalOff
		return a
	}
	return a
}

// featureSwitch is the server's per-feature switch, which is separate from the
// master switch because the features have very different appetites for being
// wrong: a summary is read INSTEAD of the mail, and an operator may reasonably
// want search without it.
func (c Config) featureSwitch(f Feature) bool {
	switch f {
	case FeatureSearch:
		return c.SearchEnabled
	case FeatureSummary:
		return c.SummaryEnabled
	}
	return false
}

// AiPrefs is what one person has decided about the features the server offers.
//
// Stored as OFF, and the columns are the reference's ai_search_off and
// ai_summary_off, so an imported database keeps every answer its people already
// gave.
type AiPrefs struct {
	SearchOff  bool `json:"searchOff"`
	SummaryOff bool `json:"summaryOff"`
}

// allows is the person's half of the AND.
func (p AiPrefs) allows(f Feature) bool {
	switch f {
	case FeatureSearch:
		return !p.SearchOff
	case FeatureSummary:
		return !p.SummaryOff
	}
	return false
}

// Set records one feature's answer for this person.
func (p AiPrefs) Set(f Feature, on bool) AiPrefs {
	switch f {
	case FeatureSearch:
		p.SearchOff = !on
	case FeatureSummary:
		p.SummaryOff = !on
	}
	return p
}

// Get reports one feature's answer for this person.
func (p AiPrefs) Get(f Feature) bool { return p.allows(f) }

// Endpoint is the client this configuration describes. The error is the one a
// person can act on: an unconfigured endpoint, or a stored token this server
// cannot open.
func (c Config) Endpoint() (*Client, error) {
	if strings.TrimSpace(c.BaseURL) == "" {
		return nil, fmt.Errorf("%w: no address is configured", ErrNotConfigured)
	}
	return &Client{BaseURL: c.BaseURL, Key: c.key, Provider: c.Provider.orDefault()}, nil
}

// ErrNotConfigured is returned where a caller needs a client and there is no
// endpoint to build one from. It is never wrapped into a silent skip.
var ErrNotConfigured = errors.New("ai: no endpoint is configured")
