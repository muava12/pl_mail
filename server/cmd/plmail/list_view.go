package main

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"strings"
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
