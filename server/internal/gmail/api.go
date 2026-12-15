// The Gmail REST surface the write-back speaks (#225).
//
// One call is enough for everything the pass carries. Gmail addresses a message
// by an id that survives a move, so there is no folder to select and no UID; what
// a message is, where it sits and whether it is read are all the same thing, its
// label set. `messages.modify` asserts that set — add these labels, remove those
// — which is why this file has one verb where the IMAP connection had three.
//
// The labels are the protocol's own names: INBOX, UNREAD, STARRED, TRASH. They are
// not translated here for the same reason the IMAP pass stores \Seen and
// \Flagged as they are: the database already keeps the provider's words.
package gmail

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

// defaultBaseURL is Gmail's own origin. It is a constant rather than a parameter
// in the wire-up so that no install can be pointed at a different mailbox provider
// by an environment variable.
const defaultBaseURL = "https://gmail.googleapis.com"

// Gmail's label names, in the five roles the pass speaks plus the one that makes a
// message unread.
const (
	LabelInbox   = "INBOX"
	LabelUnread  = "UNREAD"
	LabelStarred = "STARRED"
	LabelTrash   = "TRASH"
)

// Client is one authenticated Gmail API connection.
type Client struct {
	// Base is the API's origin. "" is defaultBaseURL; a test points it at a fake
	// server that speaks the same request.
	Base string
	// Token is the OAuth2 access token the call carries.
	Token string
	// HTTP is the client the call goes out on. nil is http.DefaultClient.
	HTTP *http.Client
}

// Refused is Gmail's own answer about one message: a 400, 403 or 404 it made a
// decision with, carrying the sentence it wrote. It is a type so the pass can tell
// "this message cannot be changed" from "this account cannot be reached", which
// are the two states the markers and the screen treat differently.
type Refused struct{ Sentence string }

func (r Refused) Error() string { return r.Sentence }

// modifyRequest is the body of the one call. An empty slice is left out of the
// JSON by omitempty, because Gmail reads a present empty array as "no change" for
// that half and rejects the pair when it is told to add what it must remove.
type modifyRequest struct {
	AddLabelIDs    []string `json:"addLabelIds,omitempty"`
	RemoveLabelIDs []string `json:"removeLabelIds,omitempty"`
}

// Modify asserts the labels one message must carry: add is what it must have,
// remove is what it must not.
//
// It asserts rather than toggles, which is what makes a repeated pass harmless:
// adding a label the message already carries is a no-op for Gmail, and the same is
// true of removing one it does not.
func (c *Client) Modify(ctx context.Context, messageID string, add, remove []string) error {
	if len(add) == 0 && len(remove) == 0 {
		return nil
	}
	body, err := json.Marshal(modifyRequest{AddLabelIDs: add, RemoveLabelIDs: remove})
	if err != nil {
		return fmt.Errorf("build the Gmail modify request: %w", err)
	}
	address := strings.TrimSuffix(c.base(), "/") + "/gmail/v1/users/me/messages/" +
		url.PathEscape(messageID) + "/modify"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, strings.NewReader(string(body)))
	if err != nil {
		return fmt.Errorf("build the Gmail modify request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient().Do(req)
	if err != nil {
		// A transport failure says nothing about this message, so the pass stops
		// and every marker stays. "Gmail could not be reached" is the sentence
		// because it is the one a person reading the log can act on.
		return fmt.Errorf("Gmail could not be reached: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	return c.refusalOf(resp)
}

// refusalOf turns a non-success answer into the state it means.
//
// Only a 4xx other than 401 and 429 is a decision about this message: it names a
// message that is gone, a label the account may not set, or a request Gmail will
// never accept.
// A 401 is this server's token, a 429 is this server's rate, and a 5xx is Gmail's
// own trouble — none of them is about the message, so they end the pass and the
// next tick tries again with the markers untouched. A 403 is the one status that is
// both, and the answer's own sentence says which; treating it as a refusal is the
// safe side, because the marker then stays and the person is told.
func (c *Client) refusalOf(resp *http.Response) error {
	var answer struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	_ = json.Unmarshal(raw, &answer)

	sentence := strings.TrimSpace(answer.Error.Message)
	if sentence == "" {
		// The status alone is a log word, so this is what a provider answer with no
		// body leaves; it names the failure without inventing a reason for it.
		sentence = fmt.Sprintf("Gmail answered %d and gave no reason", resp.StatusCode)
	}
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusTooManyRequests:
		return fmt.Errorf("Gmail: %s", sentence)
	}
	if resp.StatusCode >= 500 {
		return fmt.Errorf("Gmail: %s", sentence)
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

// asRefused answers Gmail's refusal of one message, and false for a failure that
// says nothing about the message itself.
func asRefused(err error) (Refused, bool) {
	var refused Refused
	if errors.As(err, &refused) {
		return refused, true
	}
	return Refused{}, false
}
