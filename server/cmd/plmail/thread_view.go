package main

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/muava12/pl_mail/server/internal/store"
)

// The thread view route: GET /api/mail/thread?threadId=…
//
// The same reason as the list: the browser cannot read the JMAP surface. It runs
// Thread/get for the thread's email ids and Email/get for their headers, then
// reads the body the reader has to see — the two columns the importer filled,
// cut into the new text and the folded reply history — and the parts the message
// carries, from the store.
//
// The body is read from the store rather than through Email/get because the
// protocol surface publishes no body yet: internal/jmap/mail/email.go:302-317
// fills neither htmlBody nor bodyValues, so an Email/get answer would still be
// headers only. A reader opening a message must not land on an empty page, and
// the sanitised column (body_html_safe) is the one the importer wrote after
// stripping scripts and rewriting every cid image to /mail/attachment/{id}.
//
// The signature verdict rides along, because the browser has no keys: crypto,
// signatureState and signer are what ingest recorded when it checked the message
// (internal/mailcrypto), and null means plain, unsigned, or not checked yet.

type threadMessage struct {
	ID            string `json:"id"`
	Sender        string `json:"sender"`
	SenderAddress string `json:"senderAddress"`
	To            string `json:"to"`
	ReceivedAt    string `json:"receivedAt"`
	Unread        bool   `json:"unread"`
	Subject       string `json:"subject"`
	// BodyHTML is what the message says, with the reply history cut off.
	// QuoteHTML is that history, drawn only when the reader opens it. Both are
	// the sanitised body: nothing the sender wrote reaches the page unparsed.
	BodyHTML  string `json:"bodyHtml"`
	QuoteHTML string `json:"quoteHtml"`
	// Attachments are the parts a reader can open, in part order.
	Attachments []threadAttachment `json:"attachments"`
	// The signature verdict the server recorded at ingest, so the thread can say
	// "signed by" rather than making the browser check a PGP signature it has no
	// key for. Null means plain, unsigned, or not checked yet.
	Crypto         *string `json:"crypto"`
	SignatureState *string `json:"signatureState"`
	Signer         *string `json:"signer"`
}

// threadAttachment is one part of a message as the view links it. The url is the
// path a sanitised body already names, so an attachment and the same file inline
// in the body are one route and one check.
type threadAttachment struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	ContentType string `json:"contentType"`
	Size        int64  `json:"size"`
	Inline      bool   `json:"inline"`
	URL         string `json:"url"`
}

type threadAnswer struct {
	ThreadID string          `json:"threadId"`
	Subject  string          `json:"subject"`
	Messages []threadMessage `json:"messages"`
}

// bodyReader is the store half of the thread route: the body and the parts of
// the messages in one thread. An interface so a test can answer without a
// database, and so the route cannot reach past these two reads.
type bodyReader interface {
	MessageBodies(ctx context.Context, accountID int32, ids []int32) (map[int32]store.MessageBody, error)
	MessageAttachments(ctx context.Context, accountID int32, ids []int32) (map[int32][]store.MessageAttachment, error)
}

func handleMailThread(mail methodCaller, bodies bodyReader, accountID int32) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		threadID := strings.TrimSpace(r.URL.Query().Get("threadId"))
		if threadID == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "threadId is required"})
			return
		}

		answer, found, err := runThread(r.Context(), mail, bodies, accountID, threadID)
		if err != nil {
			writeJSON(w, statusForSearchError(err), map[string]string{"error": err.Error()})
			return
		}
		if !found {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "no such thread"})
			return
		}
		writeJSON(w, http.StatusOK, answer)
	}
}

func runThread(ctx context.Context, c methodCaller, bodies bodyReader, accountID int32, threadID string) (threadAnswer, bool, error) {
	answer := threadAnswer{ThreadID: threadID, Messages: []threadMessage{}}
	if accountID == 0 || threadID == "" {
		return answer, false, nil
	}
	account := strconv.Itoa(int(accountID))

	args, err := json.Marshal(map[string]any{"accountId": account, "ids": []string{threadID}})
	if err != nil {
		return answer, false, err
	}
	result, err := c.Handle("Thread/get", args)
	if err != nil {
		return answer, false, err
	}
	var thread struct {
		List []struct {
			ID       string   `json:"id"`
			EmailIDs []string `json:"emailIds"`
		} `json:"list"`
	}
	if err := remarshal(result, &thread); err != nil {
		return answer, false, err
	}
	if len(thread.List) == 0 || len(thread.List[0].EmailIDs) == 0 {
		return answer, false, nil
	}

	emailArgs, err := json.Marshal(map[string]any{
		"accountId": account,
		"ids":       thread.List[0].EmailIDs,
		"properties": []string{"id", "subject", "from", "to", "receivedAt", "keywords",
			"cryptoType", "signatureState", "signer"},
	})
	if err != nil {
		return answer, false, err
	}
	emailResult, err := c.Handle("Email/get", emailArgs)
	if err != nil {
		return answer, false, err
	}
	var emails struct {
		List []struct {
			ID             string          `json:"id"`
			Subject        *string         `json:"subject"`
			From           []listAddress   `json:"from"`
			To             []listAddress   `json:"to"`
			ReceivedAt     string          `json:"receivedAt"`
			Keywords       map[string]bool `json:"keywords"`
			CryptoType     *string         `json:"cryptoType"`
			SignatureState *string         `json:"signatureState"`
			Signer         *string         `json:"signer"`
		} `json:"list"`
	}
	if err := remarshal(emailResult, &emails); err != nil {
		return answer, false, err
	}
	if len(emails.List) == 0 {
		return answer, false, nil
	}

	order := make(map[string]int, len(thread.List[0].EmailIDs))
	for index, id := range thread.List[0].EmailIDs {
		order[id] = index
	}
	sort.SliceStable(emails.List, func(i, j int) bool { return order[emails.List[i].ID] < order[emails.List[j].ID] })

	// The row's ids come back as strings because that is what JMAP answers. The
	// body and the parts live in the frozen tables, keyed by the integer.
	ids := make([]int32, 0, len(emails.List))
	for _, email := range emails.List {
		id, err := strconv.ParseInt(email.ID, 10, 32)
		if err != nil {
			continue
		}
		ids = append(ids, int32(id))
	}

	bodyOf, err := bodies.MessageBodies(ctx, accountID, ids)
	if err != nil {
		return answer, false, err
	}
	partsOf, err := bodies.MessageAttachments(ctx, accountID, ids)
	if err != nil {
		return answer, false, err
	}

	for _, email := range emails.List {
		message := threadMessage{ID: email.ID, ReceivedAt: email.ReceivedAt, Unread: !email.Keywords["$seen"],
			Crypto: email.CryptoType, SignatureState: email.SignatureState, Signer: email.Signer}
		if id, err := strconv.ParseInt(email.ID, 10, 32); err == nil {
			message.BodyHTML, message.QuoteHTML = readableBody(bodyOf[int32(id)])
			message.Attachments = threadAttachments(partsOf[int32(id)])
		}
		if email.Subject != nil {
			message.Subject = *email.Subject
			if answer.Subject == "" {
				answer.Subject = *email.Subject
			}
		}
		if len(email.From) > 0 {
			message.SenderAddress = email.From[0].Email
			if email.From[0].Name != nil {
				message.Sender = *email.From[0].Name
			}
			if message.Sender == "" {
				message.Sender = message.SenderAddress
			}
		}
		if len(email.To) > 0 {
			message.To = email.To[0].Email
			if email.To[0].Name != nil && *email.To[0].Name != "" {
				message.To = *email.To[0].Name
			}
		}
		answer.Messages = append(answer.Messages, message)
	}

	return answer, true, nil
}
