package main

import (
	"context"
	"encoding/json"
	"html"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/muava12/pl_mail/server/internal/render"
	"github.com/muava12/pl_mail/server/internal/store"
)

// The inbox view route: GET /api/mail/list?limit=…
//
// It exists for the reason handleMailSearch does: the browser holds no app
// password, so the JMAP surface cannot be its source (main.go:243-245). What
// this route adds is not a second list. It runs Mailbox/get for the Inbox id,
// Email/query for the page of ids, and Email/get for the rows, through the
// handler that answers those methods over JMAP, so the browser and a JMAP
// client cannot disagree about which messages exist.
//
// Email/query here carries no filter, and that is unchanged on purpose: this
// route already asks Mailbox/get for the Inbox id, so membership is decided
// from Email/get's mailboxIds. The store compiles inMailbox now (#187), which
// would make this one filtered query, and turning it into one is a change of
// its own. That is also why the query asks for a window wider than the page: a
// row that sits in another mailbox is dropped after the read, and the page
// still fills.

const (
	// inboxPageLimit is what the list draws before the reader scrolls.
	inboxPageLimit = 50
	// inboxQueryWindow is how many newest messages are read to fill one page.
	inboxQueryWindow = 200
	// inboxWindowCeiling is Email/get's practical ceiling for one request.
	inboxWindowCeiling = 500
)

// listRow is one row of the answer, already in the shape the row draws: the
// sender name and address apart, the preview as text, the moment as RFC 3339.
type listRow struct {
	ID            string   `json:"id"`
	ThreadID      string   `json:"threadId"`
	Sender        string   `json:"sender"`
	SenderAddress string   `json:"senderAddress"`
	Subject       string   `json:"subject"`
	Preview       string   `json:"preview"`
	ReceivedAt    string   `json:"receivedAt"`
	Unread        bool     `json:"unread"`
	HasAttachment bool     `json:"hasAttachment"`
	Labels        []string `json:"labels"`
}

// listMailbox is the box the rows came from, with the counters the row carries
// on the mailbox (MailboxGetMethod.php returns the stored counters).
type listMailbox struct {
	ID   string  `json:"id"`
	Name string  `json:"name"`
	Role *string `json:"role"`
	// Mailbox/get names the two counters totalEmails and unreadEmails
	// (handler.go, mailboxGet). They are read under those names and answered
	// under the list's own two, which is why both tags are here.
	Total  int `json:"totalEmails"`
	Unread int `json:"unreadEmails"`
}

// mailboxAnswer is one folder as the list answers it: the two counters under the
// short names the browser reads.
type mailboxAnswer struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	Role   *string `json:"role"`
	Total  int     `json:"total"`
	Unread int     `json:"unread"`
}

// listAnswer is the whole response. Total is the query's total, not the page
// length, so the empty state can say "no messages" without a second request.
type listAnswer struct {
	Mailbox mailboxAnswer `json:"mailbox"`
	Total   int           `json:"total"`
	Emails  []listRow     `json:"emails"`
}

// folderReader is the one read this route needs beside the JMAP methods: which
// mailboxes a page of messages sits in. Email/get answers that from
// message_label/label_binding, and an IMAP import writes neither, so the view
// reads the tables the mailbox counters read
// (internal/store/folder_membership.go).
type folderReader interface {
	MailboxIDsForMessages(ctx context.Context, accountID int32, ids []int32) (map[int32][]string, error)
}

func handleMailList(mail methodCaller, folders folderReader, accountID int32) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		limit := inboxPageLimit
		if raw := r.URL.Query().Get("limit"); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 100 {
				limit = n
			}
		}

		// ?mailbox= names one folder of this account: the folder tree links to
		// the list of each of them (#88). Without it the view reads the Inbox,
		// which is the route the shell's root draws.
		mailboxID := strings.TrimSpace(r.URL.Query().Get("mailbox"))

		// ?starred=1 is the sidebar's Starred row (#165). No folder holds that
		// pile: the flag is on the message, and the reference's starred list
		// crosses every folder the person has (MailController::starred).
		starred := r.URL.Query().Get("starred") == "1"

		answer, err := runList(r.Context(), mail, folders, accountID, mailboxID, starred, limit)
		if err != nil {
			writeJSON(w, statusForSearchError(err), map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, answer)
	}
}

// runInbox is the list of the account's Inbox.
func runInbox(ctx context.Context, c methodCaller, folders folderReader, accountID int32, limit int) (listAnswer, error) {
	return runMailbox(ctx, c, folders, accountID, "", limit)
}

// runMailbox is Mailbox/get, then Email/query, then Email/get, in that order, for
// the folder named by mailboxID or for the Inbox when it is empty. An account
// with no Inbox mailbox, one whose folder holds nothing, and an id that names no
// folder of this account all answer with no rows: the list draws its empty
// state, never a sample row.
func runMailbox(ctx context.Context, c methodCaller, folders folderReader, accountID int32, mailboxID string, limit int) (listAnswer, error) {
	return runList(ctx, c, folders, accountID, mailboxID, false, limit)
}

// starredHeading is the name the starred answer carries. There is no folder row
// behind it, so the name is the screen's, and the counters are the rows kept.
const starredHeading = "Starred"

// runList is Mailbox/get, then Email/query, then Email/get, in that order, for
// one folder or — with starred — for every flagged message of the account. The
// starred list is Mailbox/get, then the same query and get, because a starred
// row is one the account already holds: nothing about it is a second read.
func runList(ctx context.Context, c methodCaller, folders folderReader, accountID int32, mailboxID string, starred bool, limit int) (listAnswer, error) {
	account := strconv.Itoa(int(accountID))
	answer := listAnswer{Emails: []listRow{}}
	if accountID == 0 {
		return answer, nil
	}

	boxes, err := runMailboxGet(c, account)
	if err != nil {
		return answer, err
	}
	// The box the rows are chosen by. The starred pile has none: its answer names
	// the screen and leaves the id empty, so nothing here can read as a folder.
	box := listMailbox{Name: starredHeading}
	var ok bool
	if starred {
		ok = true
	} else if mailboxID == "" {
		box, ok = inboxOf(boxes)
	} else {
		box, ok = mailboxOf(boxes, mailboxID)
	}
	if !ok {
		return answer, nil
	}
	answer.Mailbox = mailboxAnswer{ID: box.ID, Name: box.Name, Total: box.Total, Unread: box.Unread}

	window := limit * 4
	if window < inboxQueryWindow {
		window = inboxQueryWindow
	}
	if window > inboxWindowCeiling {
		window = inboxWindowCeiling
	}

	ids, total, err := runEmailWindow(c, account, window)
	if err != nil {
		return answer, err
	}
	answer.Total = total
	if len(ids) == 0 {
		return answer, nil
	}

	messages, err := runEmailGet(c, account, ids)
	if err != nil {
		return answer, err
	}

	// Email/get answers in id order (internal/store/message_read.go:38-46), so
	// the query's order is put back here: newest first, the order the list draws.
	order := make(map[string]int, len(ids))
	for index, id := range ids {
		order[id] = index
	}
	sort.SliceStable(messages, func(i, j int) bool { return order[messages[i].ID] < order[messages[j].ID] })

	names := make(map[string]string, len(boxes))
	for _, box := range boxes {
		names[box.ID] = box.Name
	}

	// The page's numeric ids, so one read answers membership for all of them.
	numeric := make([]int32, 0, len(messages))
	for _, message := range messages {
		if value, err := strconv.ParseInt(message.ID, 10, 32); err == nil {
			numeric = append(numeric, int32(value))
		}
	}
	membership, err := folders.MailboxIDsForMessages(ctx, accountID, numeric)
	if err != nil {
		return answer, err
	}

	rows := make([]listRow, 0, limit)
	unread := 0
	for _, message := range messages {
		boxesOf := membershipOf(message, membership)
		// A starred row is chosen by its own keyword, wherever it is filed. Any
		// other list is the folder's, so membership decides.
		if starred {
			if !message.Keywords["$flagged"] {
				continue
			}
		} else if !boxesOf[box.ID] {
			continue
		}
		row := listRow{
			ID:            message.ID,
			ThreadID:      derefOr(message.ThreadID, ""),
			Sender:        message.Sender,
			SenderAddress: message.SenderAddress,
			Subject:       derefOr(message.Subject, ""),
			Preview:       message.Preview,
			ReceivedAt:    message.ReceivedAt,
			Unread:        !message.Keywords["$seen"],
			HasAttachment: message.HasAttachment,
			Labels:        labelsOf(boxesOf, names, box.ID),
		}
		if row.Unread {
			unread++
		}
		rows = append(rows, row)
		if len(rows) == limit {
			break
		}
	}

	answer.Emails = rows
	if starred {
		// The query's total counts every message of the account, so it would
		// overstate this list. The rows kept are what the screen can count.
		answer.Total = len(rows)
		answer.Mailbox.Total = len(rows)
		answer.Mailbox.Unread = unread
	}
	return answer, nil
}

// membershipOf is the mailboxes one message sits in: the folder read, and the
// answer Email/get carried, so neither source alone decides what the list shows.
func membershipOf(message listMessage, membership map[int32][]string) map[string]bool {
	boxesOf := make(map[string]bool, len(message.MailboxIDs)+1)
	for id, member := range message.MailboxIDs {
		if member {
			boxesOf[id] = true
		}
	}
	if value, err := strconv.ParseInt(message.ID, 10, 32); err == nil {
		for _, id := range membership[int32(value)] {
			boxesOf[id] = true
		}
	}
	return boxesOf
}

// derefOr reads a nullable string the row can print: a message with no subject
// draws an empty subject line, never the word null.
func derefOr(value *string, fallback string) string {
	if value == nil {
		return fallback
	}
	return *value
}

// labelsOf names the other mailboxes a message sits in, which is what the row's
// pills show: a label in the reference is a mailbox (_thread_labels.html.twig).
func labelsOf(mailboxIDs map[string]bool, names map[string]string, inboxID string) []string {
	labels := make([]string, 0, len(mailboxIDs))
	for id, member := range mailboxIDs {
		if !member || id == inboxID {
			continue
		}
		if name, ok := names[id]; ok && name != "" {
			labels = append(labels, name)
		}
	}
	sort.Strings(labels)
	return labels
}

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

// readableBody cuts one stored body at its reply history and answers the two
// halves the view draws: what the sender wrote now, and the history behind the
// toggle. One place decides where that seam is, so the page and the body it
// folded agree.
func readableBody(body store.MessageBody) (newText, history string) {
	if body.HTML != "" {
		return render.Split(body.HTML)
	}

	// A message with no HTML body still has to read as something. The plain text
	// is escaped here, never trusted: it is sender input like any other.
	return plainTextToHTML(body.Text), ""
}

// plainTextToHTML draws the plain-text body as one paragraph with its line
// breaks kept, which is the one shape a text-only message has.
func plainTextToHTML(text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ""
	}

	lines := strings.Split(strings.ReplaceAll(trimmed, "\r\n", "\n"), "\n")
	var out strings.Builder
	out.WriteString("<p>")
	for index, line := range lines {
		if index > 0 {
			out.WriteString("<br>")
		}
		out.WriteString(html.EscapeString(line))
	}
	out.WriteString("</p>")

	return out.String()
}

// threadAttachments is the downloadable half of a message's parts, in part
// order. An inline part is left out: it is drawn inside the body and is no
// separate download.
func threadAttachments(parts []store.MessageAttachment) []threadAttachment {
	attachments := make([]threadAttachment, 0, len(parts))
	for _, part := range parts {
		if part.Inline {
			continue
		}
		id := strconv.FormatInt(int64(part.ID), 10)
		attachments = append(attachments, threadAttachment{
			ID:          id,
			Name:        part.Name,
			ContentType: part.ContentType,
			Size:        part.Size,
			Inline:      part.Inline,
			URL:         "/mail/attachment/" + id,
		})
	}

	return attachments
}
