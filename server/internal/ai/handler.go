package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"

	"github.com/muava12/pl_mail/server/internal/admin"
	"github.com/muava12/pl_mail/server/internal/auth"
)

// Repo is everything the routes need from storage, so a test can drive every
// answer without a database and the pgx store is the only implementation.
type Repo interface {
	Load(ctx context.Context) (Config, error)
	Save(ctx context.Context, cfg Config, apiKey *string) error
	Prefs(ctx context.Context, userID int32) (AiPrefs, error)
	SavePrefs(ctx context.Context, userID int32, p AiPrefs) error
	Thread(ctx context.Context, userID, threadID int32) ([]Turn, error)
	Vectors(ctx context.Context, userID int32, model string, dimensions int) ([]Stored, error)
	Credential(ctx context.Context, userID int32) (bool, string, error)
}

// Handler serves Settings → AI and the two features it switches on.
//
// The address, model and token are the server's, so writing them is the
// operator's job and the route refuses 403 to everybody else. The two feature
// switches are the person's own, and every signed-in person may set those for
// themselves.
//
// NOTHING HERE PRINTS A TOKEN. It goes in, sealed, and comes back as HasKey.
type Handler struct {
	Repo Repo
	// Sessions opens the browser cookie. Nil answers 401 to everything, which is
	// the safe default for a route that can spend somebody's GPU time.
	Sessions *auth.Sessions
	// HTTP is the client the endpoint is reached with. Tests point it at their
	// own server; nil is the package default, which follows no redirect.
	HTTP *http.Client
}

// Register puts the routes on the server's mux. They sit under /api/ so the
// shell's catch-all never answers them with HTML.
func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/settings/ai", h.read)
	mux.HandleFunc("PUT /api/settings/ai", h.write)
	mux.HandleFunc("PUT /api/settings/ai/prefs", h.writePrefs)
	mux.HandleFunc("POST /api/settings/ai/test", h.probe)
	mux.HandleFunc("POST /api/ai/summary", h.summarise)
	mux.HandleFunc("GET /api/ai/search", h.search)
}

// providerAnswer is one dialect, as the select draws it.
type providerAnswer struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// configAnswer is the server's configuration as the screen reads it.
type configAnswer struct {
	Enabled  bool   `json:"enabled"`
	Provider string `json:"provider"`
	// Providers is every dialect this server speaks, so the select is drawn from
	// the server's own list: a screen with its own copy would offer a dialect a
	// release behind it, or one nothing implements.
	Providers        []providerAnswer `json:"providers"`
	BaseURL          string           `json:"baseUrl"`
	HasKey           bool             `json:"hasKey"`
	ChatModel        string           `json:"chatModel"`
	EmbeddingModel   string           `json:"embeddingModel"`
	SearchEnabled    bool             `json:"searchEnabled"`
	SummaryEnabled   bool             `json:"summaryEnabled"`
	MinSimilarity    float64          `json:"minSimilarity"`
	QueryInstruction string           `json:"queryInstruction"`
	Missing          []string         `json:"missing"`
}

// featureAnswer is one feature, its two switches, and why it cannot run.
type featureAnswer struct {
	Feature  string `json:"feature"`
	Label    string `json:"label"`
	Server   bool   `json:"server"`
	Personal bool   `json:"personal"`
	Usable   bool   `json:"usable"`
	Problem  string `json:"problem,omitempty"`
	Sentence string `json:"sentence,omitempty"`
}

type screenAnswer struct {
	Config   configAnswer    `json:"config"`
	Features []featureAnswer `json:"features"`
	// Operator is whether this person may change the endpoint. The screen draws
	// the form and the Test button only for them, because the write route refuses
	// everybody else and a form that can only answer 403 is a form that lies.
	Operator bool `json:"operator"`
}

// configRequest is what a write accepts. APIKey is write-only: an empty field
// keeps the stored token, which is what a screen showing a mask needs.
type configRequest struct {
	Enabled          bool    `json:"enabled"`
	Provider         string  `json:"provider"`
	BaseURL          string  `json:"baseUrl"`
	APIKey           string  `json:"apiKey"`
	ChatModel        string  `json:"chatModel"`
	EmbeddingModel   string  `json:"embeddingModel"`
	SearchEnabled    bool    `json:"searchEnabled"`
	SummaryEnabled   bool    `json:"summaryEnabled"`
	MinSimilarity    float64 `json:"minSimilarity"`
	QueryInstruction string  `json:"queryInstruction"`
}

type prefsRequest struct {
	Search  bool `json:"search"`
	Summary bool `json:"summary"`
}

type summaryRequest struct {
	ThreadID int32 `json:"threadId"`
}

type summaryAnswer struct {
	Summary     string `json:"summary"`
	Partial     bool   `json:"partial"`
	Omitted     int    `json:"omitted"`
	Fingerprint string `json:"fingerprint"`
}

type probeAnswer struct {
	Reachable bool     `json:"reachable"`
	Models    []string `json:"models"`
	Message   string   `json:"message"`
}

// read answers the whole screen: the configuration, both features and the
// person's own switches.
func (h *Handler) read(w http.ResponseWriter, r *http.Request) {
	sess, operator, ok := h.signIn(w, r)
	if !ok {
		return
	}

	answer, err := h.answer(r.Context(), sess.UserID, operator)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "The server could not read the AI settings.")
		return
	}

	writeJSON(w, http.StatusOK, answer)
}

// answer is the screen's body, read once so a save can answer with the row it
// wrote instead of a second round of questions.
func (h *Handler) answer(ctx context.Context, userID int32, operator bool) (screenAnswer, error) {
	cfg, err := h.Repo.Load(ctx)
	if err != nil {
		return screenAnswer{}, err
	}
	prefs, err := h.Repo.Prefs(ctx, userID)
	if err != nil {
		return screenAnswer{}, err
	}

	answer := screenAnswer{
		Operator: operator,
		Config: configAnswer{
			Enabled:          cfg.Enabled,
			Provider:         string(cfg.Provider.orDefault()),
			Providers:        providerChoices(),
			BaseURL:          cfg.BaseURL,
			HasKey:           cfg.HasKey,
			ChatModel:        cfg.ChatModel,
			EmbeddingModel:   cfg.EmbeddingModel,
			SearchEnabled:    cfg.SearchEnabled,
			SummaryEnabled:   cfg.SummaryEnabled,
			MinSimilarity:    cfg.MinSimilarity,
			QueryInstruction: cfg.QueryInstruction,
		},
		Features: make([]featureAnswer, 0, len(Features)),
	}
	for _, f := range Features {
		answer.Config.Missing = append(answer.Config.Missing, cfg.Missing(f)...)
		a := cfg.Availability(f, prefs)
		answer.Features = append(answer.Features, featureAnswer{
			Feature:  string(f),
			Label:    f.Label(),
			Server:   a.Server,
			Personal: a.Personal,
			Usable:   a.Usable(),
			Problem:  string(a.Problem),
			Sentence: a.Problem.Sentence(f),
		})
	}
	answer.Config.Missing = unique(answer.Config.Missing)

	return answer, nil
}

// write saves the server's configuration. Operator only.
func (h *Handler) write(w http.ResponseWriter, r *http.Request) {
	sess, operator, ok := h.signIn(w, r)
	if !ok {
		return
	}
	if !operator {
		writeError(w, http.StatusForbidden, "Only the server's operator can change the AI endpoint.")
		return
	}

	var body configRequest
	if err := decodeJSON(w, r, &body, 8<<10); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(body.BaseURL) > 255 {
		writeError(w, http.StatusBadRequest, "That address is longer than 255 characters.")
		return
	}
	if len(body.ChatModel) > 128 || len(body.EmbeddingModel) > 128 {
		writeError(w, http.StatusBadRequest, "A model name is longer than 128 characters.")
		return
	}

	// The dialect decides which paths every request gets, so a value nothing
	// implements is refused here rather than stored and discovered by the next
	// summary as a 404 the screen would blame on the model name.
	provider := Provider(strings.TrimSpace(body.Provider)).orDefault()
	if !provider.Known() {
		writeError(w, http.StatusBadRequest, "That is not a dialect this server speaks: choose OpenAI-compatible or Ollama.")
		return
	}

	cfg := Config{
		Enabled:          body.Enabled,
		Provider:         provider,
		BaseURL:          strings.TrimSpace(body.BaseURL),
		ChatModel:        strings.TrimSpace(body.ChatModel),
		EmbeddingModel:   strings.TrimSpace(body.EmbeddingModel),
		SearchEnabled:    body.SearchEnabled,
		SummaryEnabled:   body.SummaryEnabled,
		MinSimilarity:    body.MinSimilarity,
		QueryInstruction: body.QueryInstruction,
	}

	var key *string
	if strings.TrimSpace(body.APIKey) != "" {
		key = &body.APIKey
	}

	if err := h.Repo.Save(r.Context(), cfg, key); err != nil {
		// A refused address is the person's typo, not a server fault.
		if errors.Is(err, ErrBadAddress) {
			writeError(w, http.StatusBadRequest, "The address must start with http:// or https://.")
			return
		}
		if errors.Is(err, ErrNoSealingKey) {
			writeError(w, http.StatusServiceUnavailable,
				"This server has no encryption key, so it cannot keep a token. Set APP_ENCRYPTION_KEY and try again.")
			return
		}
		log.Printf("ai: save settings: %v", err)
		writeError(w, http.StatusInternalServerError, "The server could not save those settings.")
		return
	}

	h.respond(w, r.Context(), sess.UserID, operator)
}

// respond answers with the screen after a save, so the browser holds the row
// the server actually wrote and not what it meant to write.
func (h *Handler) respond(w http.ResponseWriter, ctx context.Context, userID int32, operator bool) {
	answer, err := h.answer(ctx, userID, operator)
	if err != nil {
		log.Printf("ai: read back settings: %v", err)
		writeError(w, http.StatusInternalServerError, "The settings were saved, but reading them back failed.")
		return
	}
	writeJSON(w, http.StatusOK, answer)
}

// writePrefs saves the signed-in person's own two switches.
func (h *Handler) writePrefs(w http.ResponseWriter, r *http.Request) {
	sess, operator, ok := h.signIn(w, r)
	if !ok {
		return
	}

	var body prefsRequest
	if err := decodeJSON(w, r, &body, 1<<10); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	prefs := AiPrefs{}
	prefs = prefs.Set(FeatureSearch, body.Search)
	prefs = prefs.Set(FeatureSummary, body.Summary)

	if err := h.Repo.SavePrefs(r.Context(), sess.UserID, prefs); err != nil {
		if errors.Is(err, admin.ErrNoUser) {
			writeError(w, http.StatusUnauthorized, "Sign in first.")
			return
		}
		log.Printf("ai: save preferences: %v", err)
		writeError(w, http.StatusInternalServerError, "The server could not save that.")
		return
	}

	h.respond(w, r.Context(), sess.UserID, operator)
}

// probe asks the endpoint which models it offers, which is the Test button.
//
// It answers 200 with reachable false rather than a 5xx: the screen has a place
// to print the reason, and a screen that shows a transport error for "the box is
// unplugged" looks broken instead of informative.
func (h *Handler) probe(w http.ResponseWriter, r *http.Request) {
	_, operator, ok := h.signIn(w, r)
	if !ok {
		return
	}
	if !operator {
		writeError(w, http.StatusForbidden, "Only the server's operator can test the AI endpoint.")
		return
	}

	cfg, err := h.Repo.Load(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "The server could not read its AI settings.")
		return
	}
	client, err := h.clientFor(cfg)
	if err != nil {
		writeJSON(w, http.StatusOK, probeAnswer{
			Reachable: false,
			Models:    []string{},
			Message:   "No address is saved yet. Fill in the endpoint address first.",
		})
		return
	}

	models, err := client.Models(r.Context())
	if err != nil {
		message := "The endpoint could not be reached."
		var endpointErr *Error
		if errors.As(err, &endpointErr) {
			message = endpointErr.Error()
		}
		writeJSON(w, http.StatusOK, probeAnswer{Reachable: false, Models: []string{}, Message: message})
		return
	}

	writeJSON(w, http.StatusOK, probeAnswer{
		Reachable: true,
		Models:    models,
		Message:   fmt.Sprintf("The endpoint answered and offers %d models.", len(models)),
	})
}

// summarise answers one conversation in at most three lines.
func (h *Handler) summarise(w http.ResponseWriter, r *http.Request) {
	sess, _, ok := h.signIn(w, r)
	if !ok {
		return
	}

	var body summaryRequest
	if err := decodeJSON(w, r, &body, 1<<10); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.ThreadID <= 0 {
		writeError(w, http.StatusBadRequest, "Name the conversation to summarise.")
		return
	}

	cfg, err := h.Repo.Load(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "The server could not read its AI settings.")
		return
	}
	prefs, err := h.Repo.Prefs(r.Context(), sess.UserID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "The server could not read your AI settings.")
		return
	}

	// Asked before the conversation is read, so a switched-off feature costs no
	// query and cannot leak whether a thread exists.
	availability := cfg.Availability(FeatureSummary, prefs)
	if !availability.Usable() {
		writeError(w, http.StatusConflict, availability.Problem.Sentence(FeatureSummary))
		return
	}

	turns, err := h.Repo.Thread(r.Context(), sess.UserID, body.ThreadID)
	if err != nil {
		if errors.Is(err, ErrNoThread) {
			writeError(w, http.StatusNotFound, "There is nothing in this conversation to summarise.")
			return
		}
		log.Printf("ai: read conversation: %v", err)
		writeError(w, http.StatusInternalServerError, "The server could not read that conversation.")
		return
	}

	result, err := Summariser{Config: cfg, Prefs: prefs}.Summarise(r.Context(), turns)
	if err != nil {
		writeEndpointFailure(w, err)
		return
	}

	writeJSON(w, http.StatusOK, summaryAnswer{
		Summary:     result.Text,
		Partial:     result.Partial,
		Omitted:     result.Omitted,
		Fingerprint: result.Fingerprint,
	})
}

// search answers the matches by meaning, labelled as such.
//
// It answers 200 with a skips and a sentence for every reason the pass did not
// run, so the screen can put the reason under the search box instead of showing
// an empty list that reads as "no matches".
func (h *Handler) search(w http.ResponseWriter, r *http.Request) {
	sess, _, ok := h.signIn(w, r)
	if !ok {
		return
	}

	cfg, err := h.Repo.Load(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "The server could not read its AI settings.")
		return
	}
	prefs, err := h.Repo.Prefs(r.Context(), sess.UserID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "The server could not read your AI settings.")
		return
	}

	searcher := Searcher{Config: cfg, Prefs: prefs, Vectors: h.Repo}
	result, err := searcher.Search(r.Context(), sess.UserID, r.URL.Query().Get("q"))
	if err != nil {
		writeEndpointFailure(w, err)
		return
	}

	writeJSON(w, http.StatusOK, result)
}

// clientFor builds the endpoint client from the stored configuration.
func (h *Handler) clientFor(cfg Config) (*Client, error) {
	client, err := cfg.Endpoint()
	if err != nil {
		return nil, err
	}
	client.HTTP = h.HTTP
	return client, nil
}

// writeEndpointFailure separates the failures a person can fix from the ones
// only this server can.
func writeEndpointFailure(w http.ResponseWriter, err error) {
	var refused *Refused
	if errors.As(err, &refused) {
		writeError(w, http.StatusConflict, refused.Error())
		return
	}
	var endpointErr *Error
	if errors.As(err, &endpointErr) {
		writeError(w, http.StatusBadGateway, endpointErr.Error())
		return
	}
	if errors.Is(err, ErrNotConfigured) {
		writeError(w, http.StatusConflict,
			"This server has switched the feature on but not finished setting it up. Fill it in at Settings → AI.")
		return
	}
	if errors.Is(err, ErrNoThread) {
		writeError(w, http.StatusNotFound, "There is nothing in this conversation to summarise.")
		return
	}
	log.Printf("ai: %v", err)
	writeError(w, http.StatusInternalServerError, "The AI feature failed. The server log says why.")
}

// signIn resolves the cookie, checks it is still current for that row, and
// reports whether the person is the operator.
//
// The password check is the same one every other route makes: a cookie minted
// before the password was reset is no session, and it says so before the role is
// judged.
func (h *Handler) signIn(w http.ResponseWriter, r *http.Request) (auth.Session, bool, bool) {
	if h.Sessions == nil || h.Repo == nil {
		writeError(w, http.StatusServiceUnavailable, "This server has no AI settings yet.")
		return auth.Session{}, false, false
	}
	cookie, err := r.Cookie(auth.CookieName)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "Sign in first.")
		return auth.Session{}, false, false
	}
	sess, err := h.Sessions.Open(cookie.Value)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "Sign in first.")
		return auth.Session{}, false, false
	}

	operator, hash, err := h.Repo.Credential(r.Context(), sess.UserID)
	if errors.Is(err, admin.ErrNoUser) {
		writeError(w, http.StatusUnauthorized, "Sign in first.")
		return auth.Session{}, false, false
	}
	if err != nil {
		log.Printf("ai: role check: %v", err)
		writeError(w, http.StatusInternalServerError, "The server could not read the roles.")
		return auth.Session{}, false, false
	}
	if !h.Sessions.Match(sess, hash) {
		writeError(w, http.StatusUnauthorized, "Sign in first.")
		return auth.Session{}, false, false
	}
	return sess, operator, true
}

// decodeJSON reads a JSON body of at most limit bytes.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any, limit int64) error {
	if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		return errors.New("Send application/json.")
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		return errors.New("That request is too large.")
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return errors.New("That request is not JSON this server reads.")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

// providerChoices is the dialects as the select draws them.
func providerChoices() []providerAnswer {
	out := make([]providerAnswer, 0, len(Providers))
	for _, p := range Providers {
		out = append(out, providerAnswer{Value: string(p), Label: p.Label()})
	}
	return out
}

// unique keeps the missing-field list free of a name both features share.
func unique(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}
