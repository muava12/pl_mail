package ai

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
)

// ollamaDialect is Ollama's own request shape, which is not the OpenAI one.
//
// Two dialects rather than one, because the two servers disagree about the three
// requests this port makes. Ollama answers /api/chat with a message object,
// /api/embed with a list of vectors, and /api/tags with its own model list;
// asking it for /chat/completions is what Ollama itself serves under /v1, which
// is a compatibility layer over this and not the API it documents. So an
// operator who points this at :11434 gets the API that answers there, and one who
// points it at :11434/v1 gets the other dialect.
//
// WHAT THIS DIALECT DOES NOT DO. The reference's Ollama client also asks what is
// in memory, holds a model with keep_alive and sizes a context window per
// request. None of that is here, because no screen in this port asks for it yet:
// keep-alive fields with no panel to read them would be a setting that switches
// nothing.
type ollamaDialect struct{}

// Chat asks for one completion, whole and not streamed.
func (ollamaDialect) Chat(ctx context.Context, w Wire, model string, messages []Message) (Answer, error) {
	if strings.TrimSpace(model) == "" {
		return Answer{}, fmt.Errorf("%w: no chat model is configured", ErrNotConfigured)
	}
	url, err := w.endpoint("/api/chat")
	if err != nil {
		return Answer{}, err
	}

	body, err := json.Marshal(map[string]any{
		"model":    model,
		"messages": scrubbed(messages),
		"stream":   false,
		"options":  map[string]any{"temperature": 0},
	})
	if err != nil {
		return Answer{}, fmt.Errorf("ai: encode chat request: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, chatTimeout)
	defer cancel()

	resp, err := w.post(ctx, url, body)
	if err != nil {
		return Answer{}, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return Answer{}, &Error{Kind: KindUnreachable, Err: err}
	}
	if resp.StatusCode != http.StatusOK {
		return Answer{}, &Error{Kind: KindRefused, Status: resp.StatusCode, Detail: refusal(raw)}
	}

	var decoded struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		PromptEvalCount int `json:"prompt_eval_count"`
		EvalCount       int `json:"eval_count"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return Answer{}, &Error{Kind: KindNotAnAPI, Err: err}
	}
	if strings.TrimSpace(decoded.Message.Content) == "" {
		return Answer{}, &Error{Kind: KindBadResponse, Detail: "the answer carried no text"}
	}

	return Answer{
		Text:             strings.TrimSpace(decoded.Message.Content),
		PromptTokens:     decoded.PromptEvalCount,
		CompletionTokens: decoded.EvalCount,
	}, nil
}

// ChatStream is the same completion, token by token.
//
// Ollama streams newline-delimited JSON, not server-sent events: one object per
// line, each with a piece of the message, and a last object whose "done" is
// true. So the only prefix to strip is the newline, and the terminator is a
// field rather than the [DONE] line the other dialect sends.
//
// The final object is also where the token counts are, which is why there is no
// separate "did the stream end properly" check: a stream that stops after text
// and no final object still carries its text, and half an answer reported is
// better than a whole draft thrown away.
func (ollamaDialect) ChatStream(ctx context.Context, w Wire, model string, messages []Message, onToken func(string)) (Answer, error) {
	if strings.TrimSpace(model) == "" {
		return Answer{}, fmt.Errorf("%w: no chat model is configured", ErrNotConfigured)
	}
	url, err := w.endpoint("/api/chat")
	if err != nil {
		return Answer{}, err
	}

	body, err := json.Marshal(map[string]any{
		"model":    model,
		"messages": scrubbed(messages),
		"stream":   true,
		"options":  map[string]any{"temperature": 0},
	})
	if err != nil {
		return Answer{}, fmt.Errorf("ai: encode chat request: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, chatTimeout)
	defer cancel()

	resp, err := w.post(ctx, url, body)
	if err != nil {
		return Answer{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
		return Answer{}, &Error{Kind: KindRefused, Status: resp.StatusCode, Detail: refusal(raw)}
	}

	var (
		whole strings.Builder
		spent usage
	)

	lines := bufio.NewScanner(resp.Body)
	lines.Buffer(make([]byte, 0, 16<<10), 1<<20)

	for lines.Scan() {
		line := strings.TrimSpace(lines.Text())
		if line == "" {
			continue
		}

		var event struct {
			Error   *json.RawMessage `json:"error"`
			Done    bool             `json:"done"`
			Prompt  int              `json:"prompt_eval_count"`
			Eval    int              `json:"eval_count"`
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		}
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			// A line this server did not mean as an event. Skipped rather than
			// refused, for the reason the other dialect skips its comments: a
			// keep-alive is not a broken answer.
			continue
		}
		if event.Error != nil {
			return Answer{}, &Error{Kind: KindRefused, Detail: refusal([]byte(line))}
		}
		if event.Message.Content != "" {
			whole.WriteString(event.Message.Content)
			if onToken != nil {
				onToken(event.Message.Content)
			}
		}
		if event.Done {
			spent = usage{PromptTokens: event.Prompt, CompletionTokens: event.Eval}
			break
		}
	}
	if err := lines.Err(); err != nil {
		return Answer{}, &Error{Kind: KindUnreachable, Err: err}
	}

	text := strings.TrimSpace(whole.String())
	if text == "" {
		return Answer{}, &Error{Kind: KindBadResponse, Detail: "the stream carried no text"}
	}

	return Answer{Text: text, PromptTokens: spent.PromptTokens, CompletionTokens: spent.CompletionTokens}, nil
}

// Embed turns one piece of text into one vector.
//
// /api/embed is the current endpoint and /api/embeddings the one older hosts
// have; the second takes a different field ("prompt" rather than "input") and
// answers a bare vector rather than a list of them. Tried in that order, and a
// 404 falls through to the older one, because "this host predates the rename"
// and "this host has no embeddings at all" are the same status and only one of
// them is worth retrying.
//
// One input, one vector. A host that answers more has not done what was asked,
// and taking the first would store a vector against text it may not belong to.
func (ollamaDialect) Embed(ctx context.Context, w Wire, model, text string) ([]float32, error) {
	if strings.TrimSpace(model) == "" {
		return nil, fmt.Errorf("%w: no embedding model is configured", ErrNotConfigured)
	}

	ctx, cancel := context.WithTimeout(ctx, embedTimeout)
	defer cancel()

	url, err := w.endpoint("/api/embed")
	if err != nil {
		return nil, err
	}

	body, err := json.Marshal(map[string]any{"model": model, "input": scrub(text)})
	if err != nil {
		return nil, fmt.Errorf("ai: encode embedding request: %w", err)
	}

	resp, err := w.post(ctx, url, body)
	if err != nil {
		return nil, err
	}
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	resp.Body.Close()
	if readErr != nil {
		return nil, &Error{Kind: KindUnreachable, Err: readErr}
	}

	if resp.StatusCode == http.StatusNotFound {
		return embedLegacy(ctx, w, model, text)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &Error{Kind: KindRefused, Status: resp.StatusCode, Detail: refusal(raw)}
	}

	var decoded struct {
		Embeddings [][]float64 `json:"embeddings"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, &Error{Kind: KindNotAnAPI, Err: err}
	}
	if len(decoded.Embeddings) != 1 || len(decoded.Embeddings[0]) == 0 {
		return nil, &Error{Kind: KindBadResponse, Detail: "the answer carried no single vector"}
	}

	return narrow(decoded.Embeddings[0]), nil
}

// embedLegacy is /api/embeddings, the endpoint a host older than the rename
// answers: one "prompt" in, one bare "embedding" out.
func embedLegacy(ctx context.Context, w Wire, model, text string) ([]float32, error) {
	url, err := w.endpoint("/api/embeddings")
	if err != nil {
		return nil, err
	}

	body, err := json.Marshal(map[string]any{"model": model, "prompt": scrub(text)})
	if err != nil {
		return nil, fmt.Errorf("ai: encode embedding request: %w", err)
	}

	resp, err := w.post(ctx, url, body)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, &Error{Kind: KindUnreachable, Err: err}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &Error{Kind: KindRefused, Status: resp.StatusCode, Detail: refusal(raw)}
	}

	var decoded struct {
		Embedding []float64 `json:"embedding"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, &Error{Kind: KindNotAnAPI, Err: err}
	}
	if len(decoded.Embedding) == 0 {
		return nil, &Error{Kind: KindBadResponse, Detail: "the answer carried no single vector"}
	}

	return narrow(decoded.Embedding), nil
}

// Models asks which models this host has pulled, for the Test button.
//
// /api/tags, and the name field is "name" rather than the other dialect's "id".
// A 404 here is not a separate answer the way it is for /models: /api/tags is
// part of Ollama's API, so an address that answers 404 for it is not an Ollama.
func (ollamaDialect) Models(ctx context.Context, w Wire) ([]string, error) {
	url, err := w.endpoint("/api/tags")
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()

	resp, err := w.get(ctx, url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, &Error{Kind: KindUnreachable, Err: err}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &Error{Kind: KindRefused, Status: resp.StatusCode, Detail: refusal(raw)}
	}

	var decoded struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, &Error{Kind: KindNotAnAPI, Err: err}
	}

	names := make([]string, 0, len(decoded.Models))
	for _, entry := range decoded.Models {
		if name := strings.TrimSpace(entry.Name); name != "" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names, nil
}

// narrow is the format's float64 vector as the float32 the index stores.
func narrow(vector []float64) []float32 {
	out := make([]float32, len(vector))
	for i, component := range vector {
		out[i] = float32(component)
	}
	return out
}
