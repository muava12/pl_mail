package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/muava12/pl_mail/server/internal/auth"
)

// fakeRepo is the storage the routes need, as values a test sets directly.
type fakeRepo struct {
	cfg      Config
	prefs    AiPrefs
	operator bool
	hash     string
	turns    []Turn
	stored   []Stored

	savedConfig *Config
	savedKey    *string
	savedPrefs  *AiPrefs
}

func (f *fakeRepo) Load(context.Context) (Config, error) { return f.cfg, nil }

func (f *fakeRepo) Save(_ context.Context, cfg Config, apiKey *string) error {
	f.savedConfig, f.savedKey = &cfg, apiKey
	f.cfg = cfg
	return nil
}

func (f *fakeRepo) Prefs(context.Context, int32) (AiPrefs, error) { return f.prefs, nil }

func (f *fakeRepo) SavePrefs(_ context.Context, _ int32, p AiPrefs) error {
	f.savedPrefs, f.prefs = &p, p
	return nil
}

func (f *fakeRepo) Thread(context.Context, int32, int32) ([]Turn, error) { return f.turns, nil }

func (f *fakeRepo) Vectors(context.Context, int32, string, int) ([]Stored, error) {
	return f.stored, nil
}

func (f *fakeRepo) Credential(context.Context, int32) (bool, string, error) {
	return f.operator, f.hash, nil
}

// signedIn builds the cookie a browser would send after a login.
func signedIn(t *testing.T, sessions *auth.Sessions, hash string) *http.Cookie {
	t.Helper()
	sealed, err := sessions.Seal(sessions.New(7, "person@example.test", hash))
	if err != nil {
		t.Fatalf("seal session: %v", err)
	}
	return &http.Cookie{Name: auth.CookieName, Value: sealed}
}

// handlerUnderTest is the whole surface over one fake repository.
func handlerUnderTest(t *testing.T, repo Repo, hash string) (*httptest.Server, *auth.Sessions, *http.Cookie) {
	t.Helper()
	sessions := auth.NewSessions([32]byte{3: 9})
	cookie := signedIn(t, sessions, hash)

	mux := http.NewServeMux()
	(&Handler{Repo: repo, Sessions: sessions}).Register(mux)

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server, sessions, cookie
}

// call sends one request with the session cookie and returns the answer.
func call(t *testing.T, server *httptest.Server, cookie *http.Cookie, method, path string, body any) (int, map[string]any) {
	t.Helper()

	var reader *bytes.Reader
	if body == nil {
		reader = bytes.NewReader(nil)
	} else {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("encode body: %v", err)
		}
		reader = bytes.NewReader(encoded)
	}

	req, err := http.NewRequest(method, server.URL+path, reader)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.AddCookie(cookie)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()

	var decoded map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&decoded)
	return resp.StatusCode, decoded
}

func TestScreenSaysTheInstallationIsOffAndNeverPrintsTheToken(t *testing.T) {
	repo := &fakeRepo{cfg: DefaultConfig(), hash: "hash-1"}
	server, _, cookie := handlerUnderTest(t, repo, "hash-1")

	status, body := call(t, server, cookie, http.MethodGet, "/api/settings/ai", nil)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}

	config, _ := body["config"].(map[string]any)
	if config == nil {
		t.Fatalf("body = %v, want a config object", body)
	}
	if _, present := config["apiKey"]; present {
		t.Error("the answer carries an apiKey field, and no route may read a token back")
	}
	if hasKey, _ := config["hasKey"].(bool); hasKey {
		t.Error("hasKey = true, want false: nothing is stored")
	}

	// The select is drawn from the server's list, so a dialect this release does
	// not implement can never be chosen on a screen that does.
	providers, _ := config["providers"].([]any)
	if len(providers) != 2 {
		t.Fatalf("providers = %v, want the two dialects", config["providers"])
	}
	for i, want := range []string{string(ProviderOpenAI), string(ProviderOllama)} {
		entry, _ := providers[i].(map[string]any)
		if value, _ := entry["value"].(string); value != want {
			t.Errorf("providers[%d] = %q, want %q", i, value, want)
		}
		if label, _ := entry["label"].(string); label == "" {
			t.Errorf("providers[%d] has no label to draw", i)
		}
	}

	features, _ := body["features"].([]any)
	if len(features) != 2 {
		t.Fatalf("features = %d, want the two this port runs", len(features))
	}
	for _, entry := range features {
		feature, _ := entry.(map[string]any)
		if usable, _ := feature["usable"].(bool); usable {
			t.Errorf("feature %v is usable on an installation where everything is off", feature["feature"])
		}
		if problem, _ := feature["problem"].(string); problem != string(ProblemOff) {
			t.Errorf("problem = %q, want %q on a fresh server", problem, ProblemOff)
		}
	}
}

func TestSummaryWhileOffAnswers409AndTouchesNothing(t *testing.T) {
	fake := newFakeEndpoint(t)
	repo := &fakeRepo{cfg: DefaultConfig(), hash: "hash-1", turns: turns(4, 100)}
	server, _, cookie := handlerUnderTest(t, repo, "hash-1")

	status, body := call(t, server, cookie, http.MethodPost, "/api/ai/summary", map[string]any{"threadId": 12})
	if status != http.StatusConflict {
		t.Fatalf("status = %d, want 409 with the reason", status)
	}
	message, _ := body["error"].(string)
	if !strings.Contains(message, "switched off") {
		t.Errorf("error = %q, want the sentence a person can act on", message)
	}
	if got := fake.calls.Load(); got != 0 {
		t.Errorf("%d requests reached the endpoint, want 0", got)
	}
}

func TestSummaryAnswersTheEndpointAndReportsTheCut(t *testing.T) {
	fake := newFakeEndpoint(t)
	repo := &fakeRepo{cfg: fake.configured(), hash: "hash-1", turns: turns(40, 2000)}
	server, _, cookie := handlerUnderTest(t, repo, "hash-1")

	status, body := call(t, server, cookie, http.MethodPost, "/api/ai/summary", map[string]any{"threadId": 12})
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%v)", status, body)
	}
	if summary, _ := body["summary"].(string); summary != "Line one.\nLine two." {
		t.Errorf("summary = %q, want the endpoint's answer", summary)
	}
	if partial, _ := body["partial"].(bool); !partial {
		t.Error("partial = false, want true: the model saw less than the whole thread")
	}
	if omitted, _ := body["omitted"].(float64); omitted <= 0 {
		t.Errorf("omitted = %v, want how many turns did not fit", body["omitted"])
	}
}

func TestAnEndpointThatRefusesSurfacesAsA502WithItsWords(t *testing.T) {
	fake := newFakeEndpoint(t)
	fake.chatStatus = http.StatusUnauthorized
	repo := &fakeRepo{cfg: fake.configured(), hash: "hash-1", turns: turns(3, 100)}
	server, _, cookie := handlerUnderTest(t, repo, "hash-1")

	status, body := call(t, server, cookie, http.MethodPost, "/api/ai/summary", map[string]any{"threadId": 12})
	if status != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502 (%v)", status, body)
	}
	message, _ := body["error"].(string)
	if !strings.Contains(message, "model 'nope' not found") {
		t.Errorf("error = %q, want the endpoint's own sentence quoted", message)
	}
}

func TestOnlyTheOperatorChangesTheEndpoint(t *testing.T) {
	repo := &fakeRepo{cfg: DefaultConfig(), hash: "hash-1", operator: false}
	server, _, cookie := handlerUnderTest(t, repo, "hash-1")

	status, body := call(t, server, cookie, http.MethodPut, "/api/settings/ai", map[string]any{
		"enabled": true, "baseUrl": "http://model.test/v1", "chatModel": "chat",
	})
	if status != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 (%v)", status, body)
	}
	if repo.savedConfig != nil {
		t.Error("a non-operator's body was written")
	}

	// The same person may still set their own two switches.
	status, body = call(t, server, cookie, http.MethodPut, "/api/settings/ai/prefs", map[string]any{
		"search": true, "summary": false,
	})
	if status != http.StatusOK {
		t.Fatalf("prefs status = %d, want 200 (%v)", status, body)
	}
	if repo.savedPrefs == nil {
		t.Fatal("the person's own switches were not written")
	}
	if repo.savedPrefs.SearchOff || !repo.savedPrefs.SummaryOff {
		t.Errorf("prefs = %+v, want search on and summary off", *repo.savedPrefs)
	}
}

func TestOperatorSavesTheEndpointAndTheTokenGoesInWriteOnly(t *testing.T) {
	repo := &fakeRepo{cfg: DefaultConfig(), hash: "hash-1", operator: true}
	server, _, cookie := handlerUnderTest(t, repo, "hash-1")

	status, body := call(t, server, cookie, http.MethodPut, "/api/settings/ai", map[string]any{
		"enabled":        true,
		"baseUrl":        "http://model.test/v1",
		"apiKey":         "sk-typed-into-the-form",
		"chatModel":      "chat",
		"embeddingModel": "embed",
		"searchEnabled":  true,
		"summaryEnabled": true,
	})
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%v)", status, body)
	}
	if repo.savedConfig == nil {
		t.Fatal("nothing was saved")
	}
	if repo.savedKey == nil || *repo.savedKey != "sk-typed-into-the-form" {
		t.Errorf("token = %v, want the one that was typed", repo.savedKey)
	}

	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("encode answer: %v", err)
	}
	if strings.Contains(string(encoded), "sk-typed-into-the-form") {
		t.Error("the answer carries the token back to the browser")
	}
}

func TestSearchWhileOffAnswersTheReasonAndNotAnEmptyList(t *testing.T) {
	repo := &fakeRepo{cfg: DefaultConfig(), hash: "hash-1"}
	server, _, cookie := handlerUnderTest(t, repo, "hash-1")

	status, body := call(t, server, cookie, http.MethodGet, "/api/ai/search?q=invoice", nil)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if skipped, _ := body["skipped"].(string); skipped != string(ProblemOff) {
		t.Errorf("skipped = %q, want %q", skipped, ProblemOff)
	}
	if sentence, _ := body["sentence"].(string); !strings.Contains(sentence, "switched off") {
		t.Errorf("sentence = %q, want the readable reason", sentence)
	}
}

func TestNoSessionIsRefusedBeforeAnythingElse(t *testing.T) {
	repo := &fakeRepo{cfg: DefaultConfig(), hash: "hash-1"}
	server, _, _ := handlerUnderTest(t, repo, "hash-1")

	// No cookie at all.
	req, err := http.NewRequest(http.MethodGet, server.URL+"/api/settings/ai", nil)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", resp.StatusCode)
	}
}

func TestProbeOfAnUnconfiguredServerSaysSoWithoutA500(t *testing.T) {
	repo := &fakeRepo{cfg: DefaultConfig(), hash: "hash-1", operator: true}
	server, _, cookie := handlerUnderTest(t, repo, "hash-1")

	status, body := call(t, server, cookie, http.MethodPost, "/api/settings/ai/test", nil)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200: the screen has a place to print the reason", status)
	}
	if reachable, _ := body["reachable"].(bool); reachable {
		t.Error("reachable = true, want false: no address is saved")
	}
	if message, _ := body["message"].(string); !strings.Contains(message, "address") {
		t.Errorf("message = %q, want it to name what is missing", message)
	}
}

func TestProbeListsTheModelNames(t *testing.T) {
	fake := newFakeEndpoint(t)
	repo := &fakeRepo{cfg: fake.configured(), hash: "hash-1", operator: true}
	server, sessions, cookie := handlerUnderTest(t, repo, "hash-1")

	// The handler's own client is pointed at the fake endpoint, which is how the
	// probe reaches it without a real model host.
	mux := http.NewServeMux()
	(&Handler{Repo: repo, Sessions: sessions, HTTP: &http.Client{}}).Register(mux)
	probe := httptest.NewServer(mux)
	defer probe.Close()

	status, body := call(t, probe, cookie, http.MethodPost, "/api/settings/ai/test", nil)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if reachable, _ := body["reachable"].(bool); !reachable {
		t.Fatalf("reachable = false, want true (%v)", body)
	}
	models, _ := body["models"].([]any)
	if len(models) != 2 || models[0] != "model-a" {
		t.Errorf("models = %v, want the sorted list", models)
	}
	_ = server
}

func TestOperatorSavesTheDialectAndAnUnknownOneIsRefused(t *testing.T) {
	repo := &fakeRepo{cfg: DefaultConfig(), hash: "hash-1", operator: true}
	server, _, cookie := handlerUnderTest(t, repo, "hash-1")

	status, body := call(t, server, cookie, http.MethodPut, "/api/settings/ai", map[string]any{
		"enabled":   true,
		"provider":  "ollama",
		"baseUrl":   "http://192.168.1.9:11434",
		"chatModel": "qwen3:8b",
	})
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%v)", status, body)
	}
	if repo.savedConfig == nil || repo.savedConfig.Provider != ProviderOllama {
		t.Fatalf("saved provider = %v, want the dialect the operator chose", repo.savedConfig)
	}

	// The screen reads the dialect back, because the form it draws depends on it:
	// an Ollama's address is the root of its port and the other's carries /v1.
	config, _ := body["config"].(map[string]any)
	if provider, _ := config["provider"].(string); provider != string(ProviderOllama) {
		t.Errorf("answer provider = %q, want %q", provider, ProviderOllama)
	}

	// A dialect nothing implements is refused here: stored, it would be a 404 the
	// next summary would blame on the model name.
	before := repo.savedConfig
	status, body = call(t, server, cookie, http.MethodPut, "/api/settings/ai", map[string]any{
		"enabled":  true,
		"provider": "gemini",
		"baseUrl":  "http://model.test/v1",
	})
	if status != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (%v)", status, body)
	}
	if message, _ := body["error"].(string); !strings.Contains(message, "OpenAI-compatible or Ollama") {
		t.Errorf("error = %q, want it to name the two dialects there are", message)
	}
	if repo.savedConfig != before {
		t.Error("an unknown dialect was written")
	}
}

func TestProbeOfAHostWithAMegabyteModelListListsIt(t *testing.T) {
	// The screen path for the same bug: a list past the 1 MiB this package used
	// to read has to come back as a list of models, not as "something that is not
	// JSON" beside an empty dropdown (#143).
	list, entries := bigModelList(1500 << 10)
	if len(list) <= 1<<20 {
		t.Fatalf("the fixture is %d bytes, want more than the 1 MiB that used to be read", len(list))
	}

	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(list))
	}))
	defer host.Close()

	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.Provider = ProviderOpenAI
	cfg.BaseURL = host.URL + "/v1"

	repo := &fakeRepo{cfg: cfg, hash: "hash-1", operator: true}
	mux := http.NewServeMux()
	sessions := auth.NewSessions([32]byte{4: 11})
	cookie := signedIn(t, sessions, "hash-1")
	(&Handler{Repo: repo, Sessions: sessions, HTTP: &http.Client{}}).Register(mux)
	probe := httptest.NewServer(mux)
	defer probe.Close()

	status, body := call(t, probe, cookie, http.MethodPost, "/api/settings/ai/test", nil)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if reachable, _ := body["reachable"].(bool); !reachable {
		t.Fatalf("reachable = false, want true (%v)", body)
	}
	models, _ := body["models"].([]any)
	if len(models) != entries {
		t.Errorf("models = %d, want all %d the host offered", len(models), entries)
	}
	if message, _ := body["message"].(string); !strings.Contains(message, "offers") {
		t.Errorf("message = %q, want the sentence that counts the models", message)
	}
}

func TestProbeOfAnOllamaHostListsItsModels(t *testing.T) {
	fake := newFakeOllama(t)
	repo := &fakeRepo{cfg: fake.configured(), hash: "hash-1", operator: true}

	mux := http.NewServeMux()
	sessions := auth.NewSessions([32]byte{3: 9})
	cookie := signedIn(t, sessions, "hash-1")
	(&Handler{Repo: repo, Sessions: sessions, HTTP: &http.Client{}}).Register(mux)
	probe := httptest.NewServer(mux)
	defer probe.Close()

	status, body := call(t, probe, cookie, http.MethodPost, "/api/settings/ai/test", nil)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if reachable, _ := body["reachable"].(bool); !reachable {
		t.Fatalf("reachable = false, want true (%v)", body)
	}
	models, _ := body["models"].([]any)
	if len(models) != 2 || models[0] != "llama3.1:8b" {
		t.Errorf("models = %v, want the Ollama host's own sorted list", models)
	}
	if fake.calls.Load() != 1 {
		t.Errorf("the host was asked %d times, want once: one Test button press, one request", fake.calls.Load())
	}
}
