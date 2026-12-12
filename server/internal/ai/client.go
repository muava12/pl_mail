package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// The three timeouts, each priced against what it waits for.
const (
	// EmbedTimeout covers a server that has to load the model first, which is
	// the whole of why an embedding is not instantaneous.
	embedTimeout = 60 * time.Second

	// ChatTimeout is the reference's GENERATE_TIMEOUT (OllamaClient.php:83): a
	// summary of a long thread is a long answer on a small box.
	chatTimeout = 120 * time.Second

	// probeTimeout keeps a health check from hanging a screen. A check that says
	// no is worth more than one that never answers.
	probeTimeout = 5 * time.Second
)

// Message is one turn of a chat request.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Answer is one completion and what it cost.
type Answer struct {
	Text             string
	PromptTokens     int
	CompletionTokens int
}

// Client talks to one endpoint that speaks the OpenAI request format.
//
// The address is used as typed, with the path appended, because it already
// carries its version segment: not every server calls it /v1, and guessing one
// on would break the ones that do not.
type Client struct {
	// HTTP is the client to use. Nil means one that never follows a redirect:
	// every request here carries somebody's mail, and a 301 names an address it
	// was not meant for. The redirect comes back as the status it is.
	HTTP *http.Client

	BaseURL string
	Key     string
}

// Kind is which of the five things went wrong. They are separate because each
// one has a different next step for the person reading it.
type Kind string

const (
	// KindUnreachable is no connection: a wrong address, a box that is off.
	KindUnreachable Kind = "unreachable"
	// KindTimeout is a connection that opened and then said nothing in time.
	KindTimeout Kind = "timeout"
	// KindRefused is an answer with a status that is not 200: a wrong key, a
	// model that is not installed, a body the server rejects.
	KindRefused Kind = "refused"
	// KindNoModelList is a 404 on /models from a server that has no list. Chat
	// may still work, so it is its own answer rather than "unreachable".
	KindNoModelList Kind = "no_model_list"
	// KindBadResponse is a 200 holding something that is not the format.
	KindBadResponse Kind = "bad_response"
	// KindNotAnAPI is a 200 that is not JSON at all: a login page, a proxy.
	KindNotAnAPI Kind = "not_an_api"
)

// Error is a failure with a sentence a person can act on.
//
// It exists instead of returning a bare error so that no caller has to invent
// the words, and so that no caller can print "no results" where the honest
// answer is "the endpoint refused the request".
type Error struct {
	Kind   Kind
	Status int
	// Detail is the endpoint's own message, clipped. It is quoted because a
	// provider's "model not found" names the model, and that is the fix.
	Detail string
	// Err is what the transport said, if anything.
	Err error
}

func (e *Error) Error() string {
	switch e.Kind {
	case KindUnreachable:
		return "The AI endpoint could not be reached. Check the address in Settings → AI, and that the server is running."
	case KindTimeout:
		return "The AI endpoint did not answer in time. A large thread or a cold model can take a while; try again, or use a smaller model."
	case KindRefused:
		detail := strings.TrimSpace(e.Detail)
		if detail == "" {
			return fmt.Sprintf("The AI endpoint refused the request (HTTP %d). Check the key and the model name in Settings → AI.", e.Status)
		}
		return fmt.Sprintf("The AI endpoint refused the request (HTTP %d): %s", e.Status, detail)
	case KindNoModelList:
		return "That address answered but lists no models. It may be missing its version segment (usually /v1), or this server simply has no list; chat can still work, so try a summary."
	case KindBadResponse:
		return "The AI endpoint answered something this server cannot read. Check that the address is the API's own address, not its web page."
	case KindNotAnAPI:
		return "That address answered with something that is not JSON, so nothing behind it speaks this format. Check the address in Settings → AI."
	}
	return "The AI endpoint failed."
}

func (e *Error) Unwrap() error { return e.Err }

// client returns the HTTP client to use, and a fresh one is not built per call.
func (c *Client) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return defaultHTTP
}

// defaultHTTP never follows a redirect, for the reason Client.HTTP gives.
var defaultHTTP = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// endpoint is the address as typed, with the path on the end.
func (c *Client) endpoint(path string) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	if base == "" {
		return "", fmt.Errorf("%w: no address is configured", ErrNotConfigured)
	}
	return base + path, nil
}

// Chat asks for one completion, whole and not streamed.
func (c *Client) Chat(ctx context.Context, model string, messages []Message) (Answer, error) {
	if strings.TrimSpace(model) == "" {
		return Answer{}, fmt.Errorf("%w: no chat model is configured", ErrNotConfigured)
	}
	url, err := c.endpoint("/chat/completions")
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

	resp, err := c.post(ctx, url, body)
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
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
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

// Embed turns one piece of text into one vector.
//
// One input, one vector, and a server that answers anything other than exactly
// one entry for one input has not done what was asked: taking the first of
// several would store a vector against a piece of text it may not belong to.
func (c *Client) Embed(ctx context.Context, model, text string) ([]float32, error) {
	if strings.TrimSpace(model) == "" {
		return nil, fmt.Errorf("%w: no embedding model is configured", ErrNotConfigured)
	}
	url, err := c.endpoint("/embeddings")
	if err != nil {
		return nil, err
	}

	body, err := json.Marshal(map[string]any{"model": model, "input": scrub(text)})
	if err != nil {
		return nil, fmt.Errorf("ai: encode embedding request: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, embedTimeout)
	defer cancel()

	resp, err := c.post(ctx, url, body)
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

	vector := make([]float32, len(decoded.Data[0].Embedding))
	for i, component := range decoded.Data[0].Embedding {
		vector[i] = float32(component)
	}
	return vector, nil
}

// Models asks the endpoint which models it offers, which is what the Test
// button does.
//
// A 404 is its own answer rather than a failure: not every server implements
// the list, and one that does not can still write perfectly well.
func (c *Client) Models(ctx context.Context) ([]string, error) {
	url, err := c.endpoint("/models")
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("ai: build model list request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if c.Key != "" {
		req.Header.Set("Authorization", "Bearer "+c.Key)
	}

	resp, err := c.client().Do(req)
	if err != nil {
		return nil, transportError(ctx, err)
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

// post sends one JSON body and translates the transport's failure into a
// sentence. A status is not judged here; each caller reads its own.
func (c *Client) post(ctx context.Context, url string, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("ai: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if c.Key != "" {
		req.Header.Set("Authorization", "Bearer "+c.Key)
	}

	resp, err := c.client().Do(req)
	if err != nil {
		return nil, transportError(ctx, err)
	}
	return resp, nil
}

// transportError is the reason a request never got an answer, in the two shapes
// a person acts on differently.
func transportError(ctx context.Context, err error) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return &Error{Kind: KindTimeout, Err: err}
	}
	var netErr interface{ Timeout() bool }
	if errors.As(err, &netErr) && netErr.Timeout() {
		return &Error{Kind: KindTimeout, Err: err}
	}
	return &Error{Kind: KindUnreachable, Err: err}
}

// refusal is what the endpoint said, short enough to print.
//
// The format's errors are {"error": {"message": "…"}}; a few servers send the
// bare string instead, and a proxy answering its own HTML is the fallback,
// clipped because that can be a whole page.
func refusal(body []byte) string {
	var decoded struct {
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(body, &decoded); err == nil && len(decoded.Error) > 0 {
		var obj struct {
			Message string `json:"message"`
		}
		if err := json.Unmarshal(decoded.Error, &obj); err == nil && obj.Message != "" {
			return clip(obj.Message)
		}
		var text string
		if err := json.Unmarshal(decoded.Error, &text); err == nil && text != "" {
			return clip(text)
		}
	}
	return clip(strings.TrimSpace(string(body)))
}

func clip(s string) string {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) <= 200 {
		return string(runes)
	}
	return string(runes[:200]) + "…"
}

// scrubbed repairs malformed UTF-8 before the request is encoded.
//
// Mail is full of stray bytes, and encoding/json refuses an invalid string
// before the request is made: one byte from one broken header would fail a
// summary of a healthy thread.
func scrubbed(messages []Message) []Message {
	out := make([]Message, len(messages))
	for i, m := range messages {
		out[i] = Message{Role: m.Role, Content: scrub(m.Content)}
	}
	return out
}

func scrub(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	return strings.ToValidUTF8(s, "\uFFFD")
}
