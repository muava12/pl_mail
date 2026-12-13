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

// openAIDialect is the request shape OpenAI published, which nearly everything
// else has since copied: llama.cpp's server, vLLM, LM Studio, LiteLLM, the
// hosted providers, and Ollama itself under /v1.
//
// Three requests and no more: /chat/completions, /embeddings, and /models for
// the Test button. That is the part of the format everything implements, and a
// dialect that reached past it would work against one server and be reported as
// broken by the rest.
//
// Nothing the format does not define is sent: no keep_alive, no num_ctx, no
// stream_options. Several servers validate the body strictly and answer 400 or
// 422 to a field they do not know, and a feature that works on four endpoints
// and fails on the fifth with "Extra inputs are not permitted" is not worth a
// token count.
type openAIDialect struct{}

// Chat asks for one completion, whole and not streamed.
func (openAIDialect) Chat(ctx context.Context, w Wire, model string, messages []Message) (Answer, error) {
	if strings.TrimSpace(model) == "" {
		return Answer{}, fmt.Errorf("%w: no chat model is configured", ErrNotConfigured)
	}
	url, err := w.endpoint("/chat/completions")
	if err != nil {
		return Answer{}, err
	}

	payload := map[string]any{
		"model":       model,
		"messages":    scrubbed(messages),
		"stream":      false,
		"temperature": 0,
	}
	body, err := json.Marshal(payload)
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
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage usage
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return Answer{}, &Error{Kind: KindNotAnAPI, Err: err}
	}
	if len(decoded.Choices) == 0 || strings.TrimSpace(decoded.Choices[0].Message.Content) == "" {
		return Answer{}, &Error{Kind: KindBadResponse, Detail: "the answer carried no text"}
	}

	return Answer{
		Text:             strings.TrimSpace(decoded.Choices[0].Message.Content),
		PromptTokens:     decoded.Usage.PromptTokens,
		CompletionTokens: decoded.Usage.CompletionTokens,
	}, nil
}

// ChatStream is the same completion, token by token.
//
// Each piece arrives as an SSE line, `data: {"choices":[{"delta":{"content":…}}]}`,
// and the stream ends with `data: [DONE]`. A read off the wire is not a line — it
// can hold half an event or three — so the tail is held back until its newline
// arrives.
//
// [DONE] IS NOT REQUIRED. A stream that ends with text and no terminator is
// judged by its text: requiring the terminator would discard a whole answer for
// want of one line that a handful of servers leave out.
//
// AN ERROR CAN ARRIVE INSIDE A 200. A provider that fails mid-answer has already
// sent its headers, so the failure comes as an event with an `error` object in
// it. Returned as a failure, because the alternative is recording half a
// sentence as a finished summary.
func (openAIDialect) ChatStream(ctx context.Context, w Wire, model string, messages []Message, onToken func(string)) (Answer, error) {
	if strings.TrimSpace(model) == "" {
		return Answer{}, fmt.Errorf("%w: no chat model is configured", ErrNotConfigured)
	}
	url, err := w.endpoint("/chat/completions")
	if err != nil {
		return Answer{}, err
	}

	body, err := json.Marshal(map[string]any{
		"model":       model,
		"messages":    scrubbed(messages),
		"stream":      true,
		"temperature": 0,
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

	// A line of SSE can be long: one event carries a whole delta, and a model
	// that emits markup emits it in one piece.
	lines := bufio.NewScanner(resp.Body)
	lines.Buffer(make([]byte, 0, 16<<10), 1<<20)

	for lines.Scan() {
		line := strings.TrimSpace(lines.Text())
		if !strings.HasPrefix(line, "data:") {
			// Comments and blank separators. The format allows them, and at
			// least one widely used router sends them as keep-alives while it
			// looks for a model: refusing them would fail exactly the requests
			// that were merely slow to start.
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			break
		}

		var event struct {
			Error   *json.RawMessage `json:"error"`
			Usage   *usage           `json:"usage"`
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(data), &event); err != nil {
			continue
		}
		if event.Error != nil {
			return Answer{}, &Error{Kind: KindRefused, Detail: refusal([]byte(data))}
		}
		if event.Usage != nil {
			spent = *event.Usage
		}

		if len(event.Choices) == 0 {
			continue
		}
		if token := event.Choices[0].Delta.Content; token != "" {
			whole.WriteString(token)
			if onToken != nil {
				onToken(token)
			}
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
// One input, one vector, and a server that answers anything other than exactly
// one entry for one input has not done what was asked: taking the first of
// several would store a vector against a piece of text it may not belong to.
func (openAIDialect) Embed(ctx context.Context, w Wire, model, text string) ([]float32, error) {
	if strings.TrimSpace(model) == "" {
		return nil, fmt.Errorf("%w: no embedding model is configured", ErrNotConfigured)
	}
	url, err := w.endpoint("/embeddings")
	if err != nil {
		return nil, err
	}

	body, err := json.Marshal(map[string]any{"model": model, "input": scrub(text)})
	if err != nil {
		return nil, fmt.Errorf("ai: encode embedding request: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, embedTimeout)
	defer cancel()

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
		Data []struct {
			Embedding []float64 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, &Error{Kind: KindNotAnAPI, Err: err}
	}
	if len(decoded.Data) != 1 || len(decoded.Data[0].Embedding) == 0 {
		return nil, &Error{Kind: KindBadResponse, Detail: "the answer carried no single vector"}
	}

	return narrow(decoded.Data[0].Embedding), nil
}

// Models asks the endpoint which models it offers, which is what the Test
// button does.
//
// A 404 is its own answer rather than a failure: not every server implements the
// list, and one that does not can still write perfectly well.
func (openAIDialect) Models(ctx context.Context, w Wire) ([]string, error) {
	url, err := w.endpoint("/models")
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

	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, &Error{Kind: KindNoModelList, Status: resp.StatusCode}
	default:
		return nil, &Error{Kind: KindRefused, Status: resp.StatusCode, Detail: refusal(raw)}
	}

	var decoded struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, &Error{Kind: KindNotAnAPI, Err: err}
	}

	names := make([]string, 0, len(decoded.Data))
	for _, entry := range decoded.Data {
		if name := strings.TrimSpace(entry.ID); name != "" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names, nil
}

// usage is the token count both dialects put in their answer, where they put one
// at all: the format's own spelling, and Ollama's on the last object of a stream.
type usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
}
