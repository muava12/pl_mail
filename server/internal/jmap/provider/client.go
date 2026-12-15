// The JMAP surface the write-back speaks (#233).
//
// One method does the whole pass: `Email/set` with a patch per message, where
// `keywords/$seen` and `keywords/$flagged` are the two flags and `mailboxIds/<id>`
// is where the message sits. A patch and not the whole property, so a mailbox the
// server knows and this install does not — a shared folder, one another client made
// a moment ago — is never taken off a message by a change that was not about it
// (RFC 8620 §5.3, RFC 8621 §4.6).
//
// The session document is read once per pass, because it is where the API URL and
// the account id live and neither is in the frozen schema (RFC 8620 §2).
package provider

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// The two capabilities a call needs: core for the envelope, mail for the method.
const (
	capabilityCore = "urn:ietf:params:jmap:core"
	capabilityMail = "urn:ietf:params:jmap:mail"
)

// Client is one authenticated JMAP server connection.
//
// It is built from the account row on every pass: the session's API URL and the
// account id belong to the server, and holding them across passes would address a
// server the account may no longer point at.
type Client struct {
	// SessionURL is the session resource, as the account row and its settings
	// hold it.
	SessionURL string
	Username   string
	Password   string
	// TokenAuth sends the password as a bearer token rather than as the password
	// half of HTTP Basic.
	TokenAuth bool
	// HTTP is the client the calls go out on. nil is http.DefaultClient.
	HTTP *http.Client

	session *session
}

// session is what one pass needs out of the session document.
type session struct {
	apiURL    string
	accountID string
}

// Refused is the server's own answer about one message: a `notUpdated` entry
// naming why this Email could not be changed. It is a type so the pass can tell
// "this message cannot be changed" from "this account cannot be reached".
type Refused struct{ Sentence string }

func (r Refused) Error() string { return r.Sentence }

// SetPatch sends one patch for one Email and answers the server's refusal, when it
// has one.
func (c *Client) SetPatch(ctx context.Context, emailID string, patch map[string]any) error {
	s, err := c.open(ctx)
	if err != nil {
		return err
	}
	answer, err := c.call(ctx, s, "Email/set", map[string]any{
		"accountId": s.accountID,
		"update":    map[string]any{emailID: patch},
	})
	if err != nil {
		return err
	}

	var args struct {
		NotUpdated map[string]struct {
			Type        string `json:"type"`
			Description string `json:"description"`
		} `json:"notUpdated"`
	}
	if err := json.Unmarshal(answer, &args); err != nil {
		return fmt.Errorf("read the JMAP Email/set answer: %w", err)
	}
	refusal, refused := args.NotUpdated[emailID]
	if !refused {
		return nil
	}
	sentence := strings.TrimSpace(refusal.Description)
	switch {
	case refusal.Type != "" && sentence != "":
		sentence = refusal.Type + ": " + sentence
	case refusal.Type != "":
		sentence = refusal.Type
	case sentence == "":
		sentence = "the JMAP server refused the change and gave no reason"
	}
	return Refused{Sentence: sentence}
}

// open reads the session document, once per client.
func (c *Client) open(ctx context.Context) (*session, error) {
	if c.session != nil {
		return c.session, nil
	}
	raw, err := c.send(ctx, http.MethodGet, c.SessionURL, nil)
	if err != nil {
		return nil, err
	}
	var document struct {
		APIURL          string            `json:"apiUrl"`
		PrimaryAccounts map[string]string `json:"primaryAccounts"`
	}
	if err := json.Unmarshal(raw, &document); err != nil {
		return nil, fmt.Errorf("read the JMAP session: %w", err)
	}
	// The API URL may be relative to the session resource, and a server behind a
	// reverse proxy answers exactly that.
	apiURL := document.APIURL
	if base, err := url.Parse(c.SessionURL); err == nil {
		if relative, rerr := url.Parse(apiURL); rerr == nil {
			apiURL = base.ResolveReference(relative).String()
		}
	}
	accountID := document.PrimaryAccounts[capabilityMail]
	if apiURL == "" || accountID == "" {
		return nil, fmt.Errorf("the JMAP session at %s names no mail API URL or account", c.SessionURL)
	}
	c.session = &session{apiURL: apiURL, accountID: accountID}
	return c.session, nil
}

// call sends one method call and answers its arguments.
func (c *Client) call(ctx context.Context, s *session, method string, args any) (json.RawMessage, error) {
	body, err := json.Marshal(map[string]any{
		"using":       []string{capabilityCore, capabilityMail},
		"methodCalls": []any{[]any{method, args, "s"}},
	})
	if err != nil {
		return nil, fmt.Errorf("build the JMAP request: %w", err)
	}
	raw, err := c.send(ctx, http.MethodPost, s.apiURL, body)
	if err != nil {
		return nil, err
	}

	var answer struct {
		MethodResponses []json.RawMessage `json:"methodResponses"`
	}
	if err := json.Unmarshal(raw, &answer); err != nil {
		return nil, fmt.Errorf("read the JMAP answer: %w", err)
	}
	for _, invocation := range answer.MethodResponses {
		var parts []json.RawMessage
		if err := json.Unmarshal(invocation, &parts); err != nil || len(parts) < 2 {
			continue
		}
		var name string
		if err := json.Unmarshal(parts[0], &name); err != nil {
			continue
		}
		if name != method && name != "error" {
			continue
		}
		if name == "error" {
			// A method-level error is about the call, not about one message: the
			// server refused to run Email/set at all. Nothing is settled and the
			// next tick asks again.
			return nil, fmt.Errorf("JMAP: %s", described(parts[1]))
		}
		return parts[1], nil
	}
	return nil, fmt.Errorf("the JMAP server answered no %s", method)
}

// described is the sentence of a JMAP "error" argument.
func described(raw json.RawMessage) string {
	var args struct {
		Type        string `json:"type"`
		Description string `json:"description"`
	}
	_ = json.Unmarshal(raw, &args)
	switch {
	case args.Type != "" && args.Description != "":
		return args.Type + ": " + args.Description
	case args.Type != "":
		return args.Type
	case args.Description != "":
		return args.Description
	}
	return "the JMAP server answered an error and gave no reason"
}

// send is one authenticated request, with a non-success turned into the state it
// means.
//
// Every 4xx ends the pass rather than becoming a refusal, because JMAP has a
// channel for a per-message refusal — `notUpdated` — and an answer that did not use
// it is about the request or the credentials, not about one Email.
func (c *Client) send(ctx context.Context, method, address string, body []byte) ([]byte, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, address, reader)
	if err != nil {
		return nil, fmt.Errorf("build the JMAP request: %w", err)
	}
	req.Header.Set("Authorization", c.authorization())
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("the JMAP server could not be reached: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return raw, nil
	}
	sentence := strings.TrimSpace(string(raw))
	if len(sentence) > 200 {
		sentence = sentence[:200]
	}
	if sentence == "" {
		sentence = fmt.Sprintf("it answered %d and gave no reason", resp.StatusCode)
	}
	return nil, fmt.Errorf("the JMAP server refused the request: %s", sentence)
}

// authorization is the header this account's credentials go in: a bearer token for
// an API token, HTTP Basic for a password.
func (c *Client) authorization() string {
	if c.TokenAuth {
		return "Bearer " + c.Password
	}
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(c.Username+":"+c.Password))
}

// httpClient is the client the calls go out on.
func (c *Client) httpClient() *http.Client {
	if c.HTTP == nil {
		return http.DefaultClient
	}
	return c.HTTP
}

// asRefused answers the server's refusal of one message, and false for a failure
// that says nothing about the message itself.
func asRefused(err error) (Refused, bool) {
	var refused Refused
	if errors.As(err, &refused) {
		return refused, true
	}
	return Refused{}, false
}
