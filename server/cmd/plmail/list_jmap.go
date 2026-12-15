package main

import (
	"encoding/json"
	"strings"
)

// runMailboxGet asks Mailbox/get for the account's boxes.
func runMailboxGet(c methodCaller, account string) ([]listMailbox, error) {
	args, err := json.Marshal(map[string]any{"accountId": account})
	if err != nil {
		return nil, err
	}
	result, err := c.Handle("Mailbox/get", args)
	if err != nil {
		return nil, err
	}
	var answer struct {
		List []listMailbox `json:"list"`
	}
	if err := remarshal(result, &answer); err != nil {
		return nil, err
	}
	return answer.List, nil
}

// mailboxOf finds one folder of the account by id. An id that names no folder of
// this account answers none, so another account's folder cannot be read by
// naming it in the query string.
func mailboxOf(boxes []listMailbox, id string) (listMailbox, bool) {
	for _, box := range boxes {
		if box.ID == id {
			return box, true
		}
	}
	return listMailbox{}, false
}

// inboxOf picks the box a reader calls the Inbox: the one whose role says so,
// else the one named Inbox. A server that sets neither leaves the list empty,
// which is honest — the account has no Inbox to read.
func inboxOf(boxes []listMailbox) (listMailbox, bool) {
	for _, box := range boxes {
		if box.Role != nil && strings.EqualFold(*box.Role, "inbox") {
			return box, true
		}
	}
	for _, box := range boxes {
		if strings.EqualFold(box.Name, "inbox") {
			return box, true
		}
	}
	return listMailbox{}, false
}

// runEmailWindow is Email/query with no filter: the newest messages of the
// account, ids only.
func runEmailWindow(c methodCaller, account string, window int) ([]string, int, error) {
	args, err := json.Marshal(map[string]any{
		"accountId":      account,
		"limit":          window,
		"calculateTotal": true,
	})
	if err != nil {
		return nil, 0, err
	}
	result, err := c.Handle("Email/query", args)
	if err != nil {
		return nil, 0, err
	}
	var page struct {
		IDs   []string `json:"ids"`
		Total int      `json:"total"`
	}
	if err := remarshal(result, &page); err != nil {
		return nil, 0, err
	}
	return page.IDs, page.Total, nil
}

// listMessage is one Email/get entry, narrowed to the properties this route
// asks for. "from" is a list of {name,email} or null, and the first entry is the
// sender the row prints.
type listMessage struct {
	ID            string          `json:"id"`
	ThreadID      *string         `json:"threadId"`
	MailboxIDs    map[string]bool `json:"mailboxIds"`
	Keywords      map[string]bool `json:"keywords"`
	Subject       *string         `json:"subject"`
	From          []listAddress   `json:"from"`
	ReceivedAt    string          `json:"receivedAt"`
	Preview       string          `json:"preview"`
	HasAttachment bool            `json:"hasAttachment"`

	Sender        string `json:"-"`
	SenderAddress string `json:"-"`
}

type listAddress struct {
	Name  *string `json:"name"`
	Email string  `json:"email"`
}

// listProperties is what the row needs, and nothing else: no body, so the list
// costs one page of headers rather than a page of mail.
var listProperties = []string{
	"id", "threadId", "mailboxIds", "keywords", "subject", "from",
	"receivedAt", "preview", "hasAttachment",
}

func runEmailGet(c methodCaller, account string, ids []string) ([]listMessage, error) {
	args, err := json.Marshal(map[string]any{
		"accountId":  account,
		"ids":        ids,
		"properties": listProperties,
	})
	if err != nil {
		return nil, err
	}
	result, err := c.Handle("Email/get", args)
	if err != nil {
		return nil, err
	}
	var answer struct {
		List []listMessage `json:"list"`
	}
	if err := remarshal(result, &answer); err != nil {
		return nil, err
	}

	for index := range answer.List {
		message := &answer.List[index]
		if len(message.From) > 0 {
			message.SenderAddress = message.From[0].Email
			if message.From[0].Name != nil {
				message.Sender = *message.From[0].Name
			}
			if message.Sender == "" {
				message.Sender = message.SenderAddress
			}
		}
		if message.Sender == "" {
			message.Sender = "(no sender)"
		}
		if message.MailboxIDs == nil {
			message.MailboxIDs = map[string]bool{}
		}
		if message.Keywords == nil {
			message.Keywords = map[string]bool{}
		}
	}
	return answer.List, nil
}
