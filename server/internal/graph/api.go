// The Microsoft Graph surface the write-back speaks (#233).
//
// Two calls. A message's read and followed state is a PATCH on the message, and a
// move is a POST that names the destination folder — Graph has no label set, so a
// move really moves the copy rather than rewriting which labels it carries.
//
// The star is `flag.flagStatus`, not a category. Exchange models "I care about
// this" as a follow-up flag with two states, and the reference reads and writes
// exactly that (src/Service/Graph/GraphApiSyncer.php flagStateOf,
// src/Infrastructure/Messaging/Handler/ApplyGraphChangesHandler.php pushState). A
// category would be a label, and this port holds no label set of its own to
// assert — sending one would have to invent a name, and sending an empty array
// would take off every category the person put on in Outlook.
//
// Categories are therefore not sent at all. A PATCH that omits a property leaves
// it alone, which is the only honest thing this port can say about a set it does
// not track.
package graph

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// defaultBaseURL is Graph's own origin. It is a constant rather than a parameter
// in the wire-up so that no install can be pointed at a different mailbox provider
// by an environment variable.
const defaultBaseURL = "https://graph.microsoft.com"

// Client is one authenticated Graph connection.
type Client struct {
	// Base is the API's origin. "" is defaultBaseURL; a test points it at a fake
	// server that speaks the same request.
	Base string
	// Token is the OAuth2 access token the call carries.
	Token string
	// HTTP is the client the call goes out on. nil is http.DefaultClient.
	HTTP *http.Client
}

// Refused is Graph's own answer about one message: a 400, 403, 404, 409 or 422 it
// made a decision with, carrying the sentence it wrote. It is a type so the pass
// can tell "this message cannot be changed" from "this account cannot be reached",
// which are the two states the markers and the screen treat differently.
type Refused struct{ Sentence string }

func (r Refused) Error() string { return r.Sentence }

// stateRequest is the body of the PATCH. Both properties are always sent, which is
// what makes a repeated pass harmless: asserting a value the message already has is
// a no-op for Exchange, and the pass converges whichever way the mailbox was.
type stateRequest struct {
	IsRead bool `json:"isRead"`
	Flag   struct {
		FlagStatus string `json:"flagStatus"`
	} `json:"flag"`
}

// moveRequest is the body of the move: the destination folder, by the id the
// account's own folder sync bound or by one of Exchange's well-known names.
type moveRequest struct {
	DestinationID string `json:"destinationId"`
}

// SetState asserts one message's read state and whether it carries a follow-up
// flag.
func (c *Client) SetState(ctx context.Context, messageID string, read, starred bool) error {
	var body stateRequest
	body.IsRead = read
	body.Flag.FlagStatus = flagStatus(starred)

	raw, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("build the Graph message request: %w", err)
	}
	_, err = c.do(ctx, http.MethodPatch, "/v1.0/me/messages/"+url.PathEscape(messageID), raw)
	return err
}

// Move carries one message into destinationID and answers the id it has after the
// move.
//
// A mailbox without immutable-id support mints a new id on every move, so the
// answer is read rather than assumed; an answer that names no id leaves the old
// one, because that is what the mailbox just said about it.
func (c *Client) Move(ctx context.Context, messageID, destinationID string) (string, error) {
	raw, err := json.Marshal(moveRequest{DestinationID: destinationID})
	if err != nil {
		return "", fmt.Errorf("build the Graph move request: %w", err)
	}
	answer, err := c.do(ctx, http.MethodPost, "/v1.0/me/messages/"+url.PathEscape(messageID)+"/move", raw)
	if err != nil {
		return "", err
	}
	var moved struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(answer, &moved); err != nil || moved.ID == "" {
		return messageID, nil
	}
	return moved.ID, nil
}

// flagStatus is the one property Exchange answers "starred" with.
func flagStatus(starred bool) string {
	if starred {
		return "flagged"
	}
	return "notFlagged"
}

// do sends one request and answers the body of a success.
func (c *Client) do(ctx context.Context, method, path string, body []byte) ([]byte, error) {
	address := strings.TrimSuffix(c.base(), "/") + path
	req, err := http.NewRequestWithContext(ctx, method, address, strings.NewReader(string(body)))
	if err != nil {
		return nil, fmt.Errorf("build the Graph request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient().Do(req)
	if err != nil {
		// A transport failure says nothing about this message, so the pass stops
		// and every marker stays. "Microsoft Graph could not be reached" is the
		// sentence because it is the one a person reading the log can act on.
		return nil, fmt.Errorf("Microsoft Graph could not be reached: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return raw, nil
	}
	return nil, c.refusalOf(resp.StatusCode, raw)
}

// refusalOf turns a non-success answer into the state it means.
//
// Only a 4xx other than 401 and 429 is a decision about this message: it names a
// message that is gone, a property the account may not set, or a request Graph
// will never accept. A 401 is this server's token, a 429 is this server's rate, and
// a 5xx is Graph's own trouble — none of them is about the message, so they end the
// pass and the next tick tries again with the markers untouched.
func (c *Client) refusalOf(status int, raw []byte) error {
	var answer struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &answer)

	// The code and the message together are what Graph said: the code alone is a
	// word nobody can act on, and the message alone is a sentence about the wrong
	// part of the request when the code disagrees with it.
	sentence := strings.TrimSpace(answer.Error.Code)
	switch message := strings.TrimSpace(answer.Error.Message); {
	case sentence != "" && message != "":
		sentence += ": " + message
	case sentence == "":
		sentence = message
	}
	if sentence == "" {
		// The status alone is a log word, so this is what an answer with no body
		// leaves; it names the failure without inventing a reason for it.
		sentence = fmt.Sprintf("Microsoft Graph answered %d and gave no reason", status)
	}
	if status == http.StatusUnauthorized || status == http.StatusTooManyRequests || status >= 500 {
		return fmt.Errorf("Microsoft Graph: %s", sentence)
	}
	return Refused{Sentence: sentence}
}

// base is the API's origin.
func (c *Client) base() string {
	if c.Base == "" {
		return defaultBaseURL
	}
	return c.Base
}

// httpClient is the client the call goes out on.
func (c *Client) httpClient() *http.Client {
	if c.HTTP == nil {
		return http.DefaultClient
	}
	return c.HTTP
}

// asRefused answers Graph's refusal of one message, and false for a failure that
// says nothing about the message itself.
func asRefused(err error) (Refused, bool) {
	var refused Refused
	if errors.As(err, &refused) {
		return refused, true
	}
	return Refused{}, false
}
