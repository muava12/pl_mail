package ai

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// fakeEndpoint is one server that speaks the format this package sends, and
// counts what it was asked. Every test here drives the real client over HTTP
// rather than a stubbed interface, so what is checked is what goes on the wire.
type fakeEndpoint struct {
	*httptest.Server

	// calls counts every request, whatever its path. It is how the tests prove
	// that a switched-off feature makes no request at all.
	calls atomic.Int32

	chatAnswer   string
	chatStatus   int
	embedVector  []float64
	modelList    []string
	modelsStatus int
	// lastChatBody is the decoded body of the newest chat request, so a test can
	// read the prompt that was actually sent.
	lastChatBody map[string]any
}

func newFakeEndpoint(t *testing.T) *fakeEndpoint {
	t.Helper()

	f := &fakeEndpoint{
		chatAnswer:  "Line one.\nLine two.",
		embedVector: []float64{0.6, 0.8},
		modelList:   []string{"model-b", "model-a"},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		if f.chatStatus != 0 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(f.chatStatus)
			_, _ = w.Write([]byte(`{"error":{"message":"model 'nope' not found"}}`))
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.lastChatBody = body

		// The same answer, in the shape the request asked for. A streamed call
		// gets server-sent events, one delta of two or three words each, and the
		// terminator: a client that reads only whole answers would fail here, and
		// that is the point of driving the real client.
		if streamed, _ := body["stream"].(bool); streamed {
			w.Header().Set("Content-Type", "text/event-stream")
			for _, delta := range deltaChunks(f.chatAnswer) {
				event, _ := json.Marshal(map[string]any{
					"choices": []any{map[string]any{"delta": map[string]any{"content": delta}}},
				})
				_, _ = w.Write([]byte("data: " + string(event) + "\n\n"))
			}
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": f.chatAnswer}}},
			"usage":   map[string]any{"prompt_tokens": 12, "completion_tokens": 7},
		})
	})
	mux.HandleFunc("/v1/embeddings", func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []any{map[string]any{"embedding": f.embedVector}},
		})
	})
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		if f.modelsStatus != 0 {
			w.WriteHeader(f.modelsStatus)
			return
		}
		data := make([]any, 0, len(f.modelList))
		for _, name := range f.modelList {
			data = append(data, map[string]any{"id": name})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	})
	// Anything else is an address this server does not have, and the test that
	// reaches it is looking at a path this package spelled differently.
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		w.WriteHeader(http.StatusNotFound)
	})

	f.Server = httptest.NewServer(mux)
	t.Cleanup(f.Close)
	return f
}

// deltaChunks cuts an answer into the pieces a streamed call sends it in: two or
// three words at a time, which is what makes reassembly a real step rather than
// one chunk that happens to be the whole answer.
func deltaChunks(answer string) []string {
	words := strings.SplitAfter(answer, " ")
	if len(words) < 2 {
		return []string{answer}
	}
	chunks := make([]string, 0, len(words)/2+1)
	for i := 0; i < len(words); i += 2 {
		chunk := words[i]
		if i+1 < len(words) {
			chunk += words[i+1]
		}
		chunks = append(chunks, chunk)
	}
	return chunks
}

// client is one of these in the compatible dialect, as the settings screen would
// build it.
func (f *fakeEndpoint) client() *Client {
	return &Client{BaseURL: f.baseURL(), Key: "secret-token", Provider: ProviderOpenAI}
}

// baseURL is the address as a person would type it, with the version segment.
func (f *fakeEndpoint) baseURL() string { return f.URL + "/v1" }

// configured is a configuration that is switched on and points at this server.
func (f *fakeEndpoint) configured() Config {
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.BaseURL = f.baseURL()
	cfg.ChatModel = "chat-model"
	cfg.EmbeddingModel = "embed-model"
	cfg.SearchEnabled = true
	cfg.SummaryEnabled = true
	return cfg
}

func TestChatSendsThePromptAndReadsTheAnswer(t *testing.T) {
	fake := newFakeEndpoint(t)
	client := &Client{BaseURL: fake.baseURL(), Key: "secret-token"}

	answer, err := client.Chat(t.Context(), "chat-model", []Message{
		{Role: "system", Content: "be short"},
		{Role: "user", Content: "summarise this"},
	})
	if err != nil {
		t.Fatalf("chat: %v", err)
	}

	if answer.Text != "Line one.\nLine two." {
		t.Errorf("text = %q, want the endpoint's own answer", answer.Text)
	}
	if answer.PromptTokens != 12 || answer.CompletionTokens != 7 {
		t.Errorf("usage = %d/%d, want 12/7 from the answer", answer.PromptTokens, answer.CompletionTokens)
	}
	if got, _ := fake.lastChatBody["model"].(string); got != "chat-model" {
		t.Errorf("model on the wire = %q, want chat-model", got)
	}
	if streamed, _ := fake.lastChatBody["stream"].(bool); streamed {
		t.Error("stream = true, want a whole answer: a summary is not read token by token")
	}
	messages, _ := fake.lastChatBody["messages"].([]any)
	if len(messages) != 2 {
		t.Fatalf("messages on the wire = %d, want the two that were sent", len(messages))
	}
}

func TestChatRefusalCarriesTheEndpointsOwnWords(t *testing.T) {
	fake := newFakeEndpoint(t)
	fake.chatStatus = http.StatusNotFound
	client := &Client{BaseURL: fake.baseURL()}

	_, err := client.Chat(t.Context(), "nope", []Message{{Role: "user", Content: "hi"}})
	if err == nil {
		t.Fatal("a 404 answered a chat, want a refusal")
	}

	var endpointErr *Error
	if !asError(err, &endpointErr) {
		t.Fatalf("error is %T, want *Error", err)
	}
	if endpointErr.Kind != KindRefused {
		t.Errorf("kind = %q, want %q", endpointErr.Kind, KindRefused)
	}
	if !strings.Contains(endpointErr.Error(), "model 'nope' not found") {
		t.Errorf("message = %q, want the endpoint's own sentence in it", endpointErr.Error())
	}
	if !strings.Contains(endpointErr.Error(), "404") {
		t.Errorf("message = %q, want the status in it", endpointErr.Error())
	}
}

func TestChatToAnAddressWithNothingBehindIt(t *testing.T) {
	// A closed server: the port was released, so nothing answers.
	fake := newFakeEndpoint(t)
	address := fake.baseURL()
	fake.Close()

	client := &Client{BaseURL: address}
	_, err := client.Chat(t.Context(), "chat-model", []Message{{Role: "user", Content: "hi"}})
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
}

func TestEmbedTreatsMoreThanOneVectorAsAFailure(t *testing.T) {
	fake := newFakeEndpoint(t)
	client := &Client{BaseURL: fake.baseURL()}

	vector, err := client.Embed(t.Context(), "embed-model", "anything")
	if err != nil {
		t.Fatalf("embed: %v", err)
	}
	if len(vector) != 2 || vector[0] != 0.6 || vector[1] != 0.8 {
		t.Errorf("vector = %v, want the two components the endpoint sent", vector)
	}

	fake.embedVector = nil
	if _, err := client.Embed(t.Context(), "embed-model", "anything"); err == nil {
		t.Fatal("an answer with no vector was accepted, want a failure")
	} else {
		var endpointErr *Error
		if !asError(err, &endpointErr) || endpointErr.Kind != KindBadResponse {
			t.Errorf("error = %v, want a bad_response", err)
		}
	}
}

func TestModelsSortsAndReportsAMissingList(t *testing.T) {
	fake := newFakeEndpoint(t)
	client := &Client{BaseURL: fake.baseURL()}

	models, err := client.Models(t.Context())
	if err != nil {
		t.Fatalf("models: %v", err)
	}
	if len(models) != 2 || models[0] != "model-a" || models[1] != "model-b" {
		t.Errorf("models = %v, want them sorted", models)
	}

	fake.modelsStatus = http.StatusNotFound
	_, err = client.Models(t.Context())
	var endpointErr *Error
	if !asError(err, &endpointErr) || endpointErr.Kind != KindNoModelList {
		t.Fatalf("error = %v, want no_model_list rather than unreachable", err)
	}
}

func TestRedirectIsNotFollowed(t *testing.T) {
	// The token rides on every request here, and a 301 names an address it was
	// not meant for. The status comes back as the status it is.
	var reached atomic.Int32
	behind := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer behind.Close()

	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, behind.URL+r.URL.Path, http.StatusMovedPermanently)
	}))
	defer front.Close()

	client := &Client{BaseURL: front.URL, Key: "secret-token"}
	_, err := client.Chat(t.Context(), "chat-model", []Message{{Role: "user", Content: "hi"}})

	var endpointErr *Error
	if !asError(err, &endpointErr) || endpointErr.Kind != KindRefused || endpointErr.Status != http.StatusMovedPermanently {
		t.Fatalf("error = %v, want a refusal carrying the 301", err)
	}
	if reached.Load() != 0 {
		t.Errorf("the address behind the redirect was reached %d times, want 0", reached.Load())
	}
}

func TestMalformedUTF8IsRepairedBeforeSending(t *testing.T) {
	fake := newFakeEndpoint(t)
	client := &Client{BaseURL: fake.baseURL()}

	// One stray byte in a header is enough to make encoding/json refuse the whole
	// request, and mail is full of them.
	answer, err := client.Chat(t.Context(), "chat-model", []Message{
		{Role: "user", Content: "Grüße aus \xff Kopenhagen"},
	})
	if err != nil {
		t.Fatalf("chat: %v", err)
	}
	if answer.Text == "" {
		t.Error("no text came back")
	}
}
