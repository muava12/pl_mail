package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

// The four timeouts, each priced against what it waits for.
//
// Variables rather than constants for one reason: a test that waits for a
// timeout has to be able to shorten it, and a test that waits two minutes does
// not run. Nothing but a test assigns them.
var (
	// EmbedTimeout covers a server that has to load the model first, which is
	// the whole of why an embedding is not instantaneous.
	embedTimeout = 60 * time.Second

	// ChatTimeout is the reference's GENERATE_TIMEOUT (OllamaClient.php:83): a
	// summary of a long thread is a long answer on a small box.
	chatTimeout = 120 * time.Second

	// ModelsTimeout is the model list, and it is longer than probeTimeout for a
	// measured reason: the deployment's own host answers /v1/models with 3 MiB
	// of JSON in three to five seconds, because a router in front of 28
	// upstreams describes every model each of them offers. Five seconds was the
	// whole of why the Test button said "could not be reached" against a healthy
	// endpoint (#143).
	//
	// Still shorter than a chat, deliberately. The Test button is a screen
	// somebody is watching, and a list of models is a few megabytes of metadata:
	// thirty seconds is six times the worst measurement, and a probe that hangs
	// as long as a completion is a worse answer than one that says it timed out.
	modelsTimeout = 30 * time.Second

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

// Client talks to one endpoint, in whichever of the two dialects that endpoint
// speaks.
//
// The address is used as typed, with the path appended, because it already
// carries its version segment: not every server calls it /v1, and guessing one
// on would break the ones that do not. An Ollama's own API is at the root, and
// the dialect is what decides which paths a request gets.
type Client struct {
	// HTTP is the client to use. Nil means one that never follows a redirect:
	// every request here carries somebody's mail, and a 301 names an address it
	// was not meant for. The redirect comes back as the status it is.
	HTTP *http.Client

	BaseURL string
	Key     string

	// Provider is which wire format to speak. Empty means ProviderOpenAI, which
	// is what this port shipped before there were two dialects; see Config.Endpoint.
	Provider Provider
}

// Wire is where one request goes and what it carries at the door.
//
// A value, and not the client, so a dialect can only build a request: it cannot
// keep a connection, hold the address, or decide whether a redirect is followed.
// Those three are one rule each, and they stay here where every dialect gets
// them the same.
type Wire struct {
	BaseURL string
	Key     string
	HTTP    *http.Client
}

// Dialect is one wire format, as the two servers this port talks to spell it.
//
// The methods are this port's own vocabulary — a chat, a streamed chat, one
// vector, a model list — and every dialect answers all four, because those four
// are what the port asks for. So Searcher, Summariser and the Test button hold
// *Client and never learn which of the two is underneath: a summary that timed
// out is a summary that timed out, and both report it as one *Error with the
// same sentence.
//
// A dialect translates shapes and nothing else. It does not own the key, the
// redirect rule, the timeouts or the six error categories; it is handed those
// through Wire and the client's methods.
type Dialect interface {
	Chat(ctx context.Context, w Wire, model string, messages []Message) (Answer, error)
	ChatStream(ctx context.Context, w Wire, model string, messages []Message, onToken func(string)) (Answer, error)
	Embed(ctx context.Context, w Wire, model, text string) ([]float32, error)
	Models(ctx context.Context, w Wire) ([]string, error)
}

// dialect is the one this client was configured with.
func (c *Client) dialect() Dialect { return c.Provider.Dialect() }

// wire is this client's address, key and HTTP client, for one request.
func (c *Client) wire() Wire {
	return Wire{BaseURL: c.BaseURL, Key: c.Key, HTTP: c.HTTP}
}

// Chat asks for one completion, whole and not streamed.
func (c *Client) Chat(ctx context.Context, model string, messages []Message) (Answer, error) {
	return c.dialect().Chat(ctx, c.wire(), model, messages)
}

// ChatStream asks for the same completion token by token: onToken is called with
// each piece as it arrives, and the whole answer comes back when the stream ends.
//
// It exists for the long answers. A POST that says nothing for a hundred seconds
// is what a proxy in front of the model cuts off, and bytes that keep arriving
// are what keeps it open; the caller gets the same Answer either way, so nothing
// above this has to care which of the two it asked for.
func (c *Client) ChatStream(ctx context.Context, model string, messages []Message, onToken func(string)) (Answer, error) {
	return c.dialect().ChatStream(ctx, c.wire(), model, messages, onToken)
}

// Embed turns one piece of text into one vector.
func (c *Client) Embed(ctx context.Context, model, text string) ([]float32, error) {
	return c.dialect().Embed(ctx, c.wire(), model, text)
}

// Models asks the endpoint which models it offers, which is what the Test button
// does.
func (c *Client) Models(ctx context.Context) ([]string, error) {
	return c.dialect().Models(ctx, c.wire())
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
		// The detail, when there is one, is the specific reason ("the model list
		// is larger than the 32 MiB this server will read") and is worth more
		// than the general sentence over it.
		if detail := strings.TrimSpace(e.Detail); detail != "" {
			return fmt.Sprintf("The AI endpoint answered something this server cannot read: %s.", detail)
		}
		return "The AI endpoint answered something this server cannot read. Check that the address is the API's own address, not its web page."
	case KindNotAnAPI:
		return "That address answered with something that is not JSON, so nothing behind it speaks this format. Check the address in Settings → AI."
	}
	return "The AI endpoint failed."
}

func (e *Error) Unwrap() error { return e.Err }

// client returns the HTTP client to use, and a fresh one is not built per call.
func (w Wire) client() *http.Client {
	if w.HTTP != nil {
		return w.HTTP
	}
	return defaultHTTP
}

// defaultHTTP never follows a redirect, for the reason Client.HTTP gives.
var defaultHTTP = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// endpoint is the address as typed, with the path on the end.
func (w Wire) endpoint(path string) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(w.BaseURL), "/")
	if base == "" {
		return "", fmt.Errorf("%w: no address is configured", ErrNotConfigured)
	}
	return base + path, nil
}

// post sends one JSON body and translates the transport's failure into a
// sentence. A status is not judged here; each caller reads its own.
//
// Both dialects send through this, which is what keeps the token, the two Accept
// and Content-Type headers and the no-redirect rule in one place: a second
// spelling of them in the other dialect is how one of them quietly stops sending
// the key.
func (w Wire) post(ctx context.Context, url string, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("ai: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if w.Key != "" {
		req.Header.Set("Authorization", "Bearer "+w.Key)
	}

	resp, err := w.client().Do(req)
	if err != nil {
		return nil, transportError(ctx, err)
	}
	return resp, nil
}

// get is the same, for the two model lists, which are the only reads.
func (w Wire) get(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("ai: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if w.Key != "" {
		req.Header.Set("Authorization", "Bearer "+w.Key)
	}

	resp, err := w.client().Do(req)
	if err != nil {
		return nil, transportError(ctx, err)
	}
	return resp, nil
}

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
