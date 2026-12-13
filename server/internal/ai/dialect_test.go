package ai

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// fakeOllama is Ollama's own API, over a real socket, counting what it was
// asked. The dialect is driven over HTTP rather than through a stubbed
// interface, so what is checked is what goes on the wire: the paths, the fields,
// and the token by token reassembly.
type fakeOllama struct {
	*httptest.Server

	calls atomic.Int32

	chatAnswer  string
	embedVector []float64
	modelList   []string
	// noModernEmbed serves 404 on /api/embed, which is what a host older than
	// the rename does.
	noModernEmbed bool
	// refused answers every request with this status when it is not zero.
	refused int

	lastChatBody map[string]any
	// embedPaths is every embedding path that was asked, in order, so a test can
	// see the fallback rather than merely its result.
	embedPaths []string
}

func newFakeOllama(t *testing.T) *fakeOllama {
	t.Helper()

	f := &fakeOllama{
		chatAnswer:  "Line one.\nLine two.",
		embedVector: []float64{0.6, 0.8},
		modelList:   []string{"qwen3:8b", "llama3.1:8b"},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		if f.refused != 0 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(f.refused)
			_, _ = w.Write([]byte(`{"error":"model 'nope' not found, try pulling it first"}`))
			return
		}

		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.lastChatBody = body

		if streamed, _ := body["stream"].(bool); streamed {
			// Newline-delimited JSON, and the token counts only on the last
			// object: both are Ollama's own shape and neither is the other
			// dialect's.
			w.Header().Set("Content-Type", "application/x-ndjson")
			for _, delta := range strings.SplitAfter(f.chatAnswer, " ") {
				if delta == "" {
					continue
				}
				line, _ := json.Marshal(map[string]any{
					"message": map[string]any{"role": "assistant", "content": delta},
					"done":    false,
				})
				_, _ = w.Write(append(line, '\n'))
			}
			last, _ := json.Marshal(map[string]any{
				"message":           map[string]any{"role": "assistant", "content": ""},
				"done":              true,
				"prompt_eval_count": 21,
				"eval_count":        9,
			})
			_, _ = w.Write(append(last, '\n'))
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"message":           map[string]any{"role": "assistant", "content": f.chatAnswer},
			"prompt_eval_count": 21,
			"eval_count":        9,
			"done":              true,
		})
	})
	mux.HandleFunc("/api/embed", func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		f.embedPaths = append(f.embedPaths, "/api/embed")
		if f.noModernEmbed {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"404 page not found"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"embeddings": []any{f.embedVector}})
	})
	mux.HandleFunc("/api/embeddings", func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		f.embedPaths = append(f.embedPaths, "/api/embeddings")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"embedding": f.embedVector})
	})
	mux.HandleFunc("/api/tags", func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		data := make([]any, 0, len(f.modelList))
		for _, name := range f.modelList {
			data = append(data, map[string]any{"name": name, "size": 1})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"models": data})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		w.WriteHeader(http.StatusNotFound)
	})

	f.Server = httptest.NewServer(mux)
	t.Cleanup(f.Close)
	return f
}

// client is the address as an operator would type it for an Ollama: the root of
// its port, because its own API is not under /v1.
func (f *fakeOllama) client() *Client {
	return &Client{BaseURL: f.URL, Key: "secret-token", Provider: ProviderOllama}
}

// configured is a configuration pointing at this host, switched on.
func (f *fakeOllama) configured() Config {
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.Provider = ProviderOllama
	cfg.BaseURL = f.URL
	cfg.ChatModel = "qwen3:8b"
	cfg.EmbeddingModel = "qwen3-embed:0.6b"
	cfg.SearchEnabled = true
	cfg.SummaryEnabled = true
	return cfg
}

func TestOllamaDialectRoundTrip(t *testing.T) {
	fake := newFakeOllama(t)
	client := fake.client()

	answer, err := client.Chat(t.Context(), "qwen3:8b", []Message{
		{Role: "system", Content: "be short"},
		{Role: "user", Content: "summarise this"},
	})
	if err != nil {
		t.Fatalf("chat: %v", err)
	}
	if answer.Text != "Line one.\nLine two." {
		t.Errorf("text = %q, want the host's own answer", answer.Text)
	}
	// Ollama counts tokens as prompt_eval_count and eval_count, and a dialect
	// that read the other dialect's names would report zero for both.
	if answer.PromptTokens != 21 || answer.CompletionTokens != 9 {
		t.Errorf("usage = %d/%d, want 21/9 from the host", answer.PromptTokens, answer.CompletionTokens)
	}
	if got, _ := fake.lastChatBody["model"].(string); got != "qwen3:8b" {
		t.Errorf("model on the wire = %q, want qwen3:8b", got)
	}
	if streamed, _ := fake.lastChatBody["stream"].(bool); streamed {
		t.Error("stream = true, want a whole answer: this call is the short one")
	}

	vector, err := client.Embed(t.Context(), "qwen3-embed:0.6b", "invoice")
	if err != nil {
		t.Fatalf("embed: %v", err)
	}
	if len(vector) != 2 || vector[0] != 0.6 || vector[1] != 0.8 {
		t.Errorf("vector = %v, want the host's own components", vector)
	}

	models, err := client.Models(t.Context())
	if err != nil {
		t.Fatalf("models: %v", err)
	}
	if len(models) != 2 || models[0] != "llama3.1:8b" || models[1] != "qwen3:8b" {
		t.Errorf("models = %v, want both names, sorted", models)
	}
}

func TestOllamaFallsBackToTheOlderEmbeddingEndpoint(t *testing.T) {
	fake := newFakeOllama(t)
	fake.noModernEmbed = true

	vector, err := fake.client().Embed(t.Context(), "qwen3-embed:0.6b", "invoice")
	if err != nil {
		t.Fatalf("embed: %v", err)
	}
	if len(vector) != 2 {
		t.Errorf("vector = %v, want the older endpoint's components", vector)
	}
	want := []string{"/api/embed", "/api/embeddings"}
	if len(fake.embedPaths) != len(want) {
		t.Fatalf("paths asked = %v, want %v", fake.embedPaths, want)
	}
	for i := range want {
		if fake.embedPaths[i] != want[i] {
			t.Errorf("paths asked = %v, want %v", fake.embedPaths, want)
			break
		}
	}
}

func TestOllamaStreamIsNewlineDelimitedJSON(t *testing.T) {
	fake := newFakeOllama(t)

	var pieces []string
	answer, err := fake.client().ChatStream(t.Context(), "qwen3:8b", []Message{
		{Role: "user", Content: "summarise this"},
	}, func(token string) { pieces = append(pieces, token) })
	if err != nil {
		t.Fatalf("stream: %v", err)
	}

	if answer.Text != "Line one.\nLine two." {
		t.Errorf("reassembled text = %q, want the answer whole again", answer.Text)
	}
	if len(pieces) < 2 {
		t.Errorf("pieces = %v, want the answer delivered in more than one", pieces)
	}
	// The counts live on the final object only, which is where this dialect has
	// to pick them up.
	if answer.PromptTokens != 21 || answer.CompletionTokens != 9 {
		t.Errorf("usage = %d/%d, want 21/9 from the final object", answer.PromptTokens, answer.CompletionTokens)
	}
	if fake.calls.Load() != 1 {
		t.Errorf("calls = %d, want one request for one stream", fake.calls.Load())
	}
}

func TestOpenAIStreamIsServerSentEvents(t *testing.T) {
	fake := newFakeEndpoint(t)

	var pieces []string
	answer, err := fake.client().ChatStream(t.Context(), "chat-model", []Message{
		{Role: "user", Content: "summarise this"},
	}, func(token string) { pieces = append(pieces, token) })
	if err != nil {
		t.Fatalf("stream: %v", err)
	}

	if answer.Text != "Line one.\nLine two." {
		t.Errorf("reassembled text = %q, want the answer whole again", answer.Text)
	}
	if len(pieces) < 2 {
		t.Errorf("pieces = %v, want the answer delivered in more than one", pieces)
	}
	if streamed, _ := fake.lastChatBody["stream"].(bool); !streamed {
		t.Error("stream = false on the wire, want true for a streamed call")
	}
	// The [DONE] line is the terminator, and a client that took it for a token
	// would carry a piece of protocol into somebody's summary.
	for _, piece := range pieces {
		if strings.Contains(piece, "DONE") || strings.HasPrefix(piece, "data:") {
			t.Errorf("piece = %q, want only the answer's own words", piece)
		}
	}
}

func TestALongConversationIsStreamedAndAssembled(t *testing.T) {
	fake := newFakeOllama(t)

	// Forty turns of two thousand characters is ten times the budget, so the
	// transcript is cut and the answer is asked for token by token.
	result, err := Summariser{Config: fake.configured()}.Summarise(t.Context(), turns(40, 2000))
	if err != nil {
		t.Fatalf("summarise: %v", err)
	}
	if result.Text != "Line one.\nLine two." {
		t.Errorf("text = %q, want the stream reassembled", result.Text)
	}
	if !IsPartial(Transcript(turns(40, 2000), false)) {
		t.Fatal("a forty-turn thread was not cut, so this test proves nothing about the streamed path")
	}
	if streamed, _ := fake.lastChatBody["stream"].(bool); !streamed {
		t.Error("stream = false on the wire, want true for a cut transcript")
	}
}

// TestNeitherDialectTouchesAHostWhileTheFeatureIsOff is the whole promise of the
// two switches: off means no request, on either dialect, for either feature.
func TestNeitherDialectTouchesAHostWhileTheFeatureIsOff(t *testing.T) {
	openai := newFakeEndpoint(t)
	ollama := newFakeOllama(t)

	off := map[string]Config{
		"openai": func() Config {
			cfg := openai.configured()
			cfg.Enabled = false
			return cfg
		}(),
		"ollama": func() Config {
			cfg := ollama.configured()
			cfg.Enabled = false
			return cfg
		}(),
	}

	for provider, cfg := range off {
		t.Run(provider, func(t *testing.T) {
			if _, err := (Summariser{Config: cfg}).Summarise(t.Context(), turns(2, 40)); !errors.Is(err, ErrFeatureOff) {
				t.Errorf("summary error = %v, want a refusal", err)
			}
			result, err := Searcher{Config: cfg, Vectors: &memVectors{}}.Search(t.Context(), 7, "invoice")
			if err != nil {
				t.Fatalf("search: %v", err)
			}
			if result.Skipped != ProblemOff {
				t.Errorf("skipped = %q, want %q", result.Skipped, ProblemOff)
			}

			// And the person's own switch is the same promise.
			mine := cfg
			mine.Enabled = true
			mine.SearchEnabled, mine.SummaryEnabled = true, true
			if _, err := (Summariser{Config: mine, Prefs: AiPrefs{SummaryOff: true}}).Summarise(t.Context(), turns(2, 40)); !errors.Is(err, ErrFeatureOff) {
				t.Errorf("summary error = %v, want a refusal from the person's own switch", err)
			}
		})
	}

	if got := openai.calls.Load(); got != 0 {
		t.Errorf("%d requests reached the OpenAI-compatible host, want 0 while the feature is off", got)
	}
	if got := ollama.calls.Load(); got != 0 {
		t.Errorf("%d requests reached the Ollama host, want 0 while the feature is off", got)
	}
}

func TestNeitherDialectHasAnAddressToAsk(t *testing.T) {
	for _, provider := range Providers {
		t.Run(string(provider), func(t *testing.T) {
			client := &Client{Provider: provider}

			if _, err := client.Chat(t.Context(), "model", []Message{{Role: "user", Content: "hi"}}); !errors.Is(err, ErrNotConfigured) {
				t.Errorf("chat error = %v, want ErrNotConfigured", err)
			}
			if _, err := client.ChatStream(t.Context(), "model", []Message{{Role: "user", Content: "hi"}}, nil); !errors.Is(err, ErrNotConfigured) {
				t.Errorf("stream error = %v, want ErrNotConfigured", err)
			}
			if _, err := client.Embed(t.Context(), "model", "hi"); !errors.Is(err, ErrNotConfigured) {
				t.Errorf("embed error = %v, want ErrNotConfigured", err)
			}
			if _, err := client.Models(t.Context()); !errors.Is(err, ErrNotConfigured) {
				t.Errorf("models error = %v, want ErrNotConfigured", err)
			}

			// A model nobody named is the same class of mistake and gets its own
			// sentence, because the fix is a different field.
			named := &Client{BaseURL: "http://model.test", Provider: provider}
			if _, err := named.Chat(t.Context(), "", []Message{{Role: "user", Content: "hi"}}); !errors.Is(err, ErrNotConfigured) {
				t.Errorf("chat with no model = %v, want ErrNotConfigured", err)
			}
		})
	}
}

func TestNeitherDialectIsReachableWithTheHostDown(t *testing.T) {
	for _, provider := range Providers {
		t.Run(string(provider), func(t *testing.T) {
			// A closed server: the port was released, so nothing answers.
			closed := httptest.NewServer(http.NotFoundHandler())
			address := closed.URL
			closed.Close()

			client := &Client{BaseURL: address, Provider: provider}
			_, err := client.Chat(t.Context(), "model", []Message{{Role: "user", Content: "hi"}})
			if err == nil {
				t.Fatal("a closed port answered a chat, want a failure")
			}

			var endpointErr *Error
			if !asError(err, &endpointErr) {
				t.Fatalf("error is %T, want *Error", err)
			}
			if endpointErr.Kind != KindUnreachable {
				t.Errorf("kind = %q, want %q", endpointErr.Kind, KindUnreachable)
			}
			if !strings.Contains(endpointErr.Error(), "Settings → AI") {
				t.Errorf("message = %q, want the sentence to name where the address is fixed", endpointErr.Error())
			}
		})
	}
}

func TestTheProviderDecidesWhichPathsAreAsked(t *testing.T) {
	openai := newFakeEndpoint(t)
	ollama := newFakeOllama(t)

	// The same three calls, against each dialect, and the model list is what
	// tells them apart without guessing: /models on one, /api/tags on the other.
	openaiConfig := openai.configured()
	openaiConfig.Provider = ProviderOpenAI
	openaiClient, err := openaiConfig.Endpoint()
	if err != nil {
		t.Fatalf("endpoint: %v", err)
	}
	if _, err := openaiClient.Models(t.Context()); err != nil {
		t.Fatalf("models: %v", err)
	}

	ollamaConfig := ollama.configured()
	ollamaClient, err := ollamaConfig.Endpoint()
	if err != nil {
		t.Fatalf("endpoint: %v", err)
	}
	models, err := ollamaClient.Models(t.Context())
	if err != nil {
		t.Fatalf("models: %v", err)
	}
	if len(models) != 2 {
		t.Errorf("models = %v, want the host's own list", models)
	}

	// And a row with no dialect in it — written before there were two — is still
	// the compatible one, which is what it was when it was written.
	unset := openai.configured()
	unset.Provider = ""
	client, err := unset.Endpoint()
	if err != nil {
		t.Fatalf("endpoint: %v", err)
	}
	if client.Provider != ProviderOpenAI {
		t.Errorf("provider = %q, want the compatible dialect for a row that names none", client.Provider)
	}
	if _, err := client.Models(t.Context()); err != nil {
		t.Fatalf("models: %v", err)
	}
	if got := ollama.calls.Load(); got != 1 {
		t.Errorf("the Ollama host was asked %d times, want 1: the other two calls belong to the other dialect", got)
	}
}
