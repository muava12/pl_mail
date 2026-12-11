package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	mailjmap "github.com/muava12/pl_mail/server/internal/jmap/mail"
)

// The search view route: GET /api/mail/search?q=…&limit=…
//
// It exists for the same reason handleCalendarMonth does. The browser holds no
// app password, so the JMAP surface cannot be its source (main.go:243-245). What
// this route adds is not a second search: it runs the two methods the ticket
// names, Email/query and then SearchSnippet/get, through the handler that
// answers them over JMAP, so the browser and a JMAP client cannot disagree about
// what matched.
//
// The answer is the snippets themselves. The reference marks matches with the
// sentinels \x02 and \x03 rather than with markup (SearchHighlighter.php:60-82),
// and the client turns them into <mark>; that conversion is
// web/src/ui/snippet.ts.

// searchPageLimit is one page of results. The reference caps a snippet request
// at maxObjectsInGet; 25 is what the inbox list shows before scrolling.
const searchPageLimit = 25

// methodCaller is the one thing this route needs from the mail handler, so a
// test can answer the two methods without a database.
type methodCaller interface {
	Handle(method string, args json.RawMessage) (any, error)
}

// searchSnippet is one result row: the marks are inside these two strings.
type searchSnippet struct {
	EmailID string `json:"emailId"`
	Subject string `json:"subject"`
	Preview string `json:"preview"`
}

// searchAnswer is the whole response. Total is the query's total, not the page
// length, so the empty state can say "no messages" and a full page can say how
// many matched.
type searchAnswer struct {
	Query    string          `json:"query"`
	Total    int             `json:"total"`
	Emails   []searchSnippet `json:"emails"`
	NotFound []string        `json:"notFound"`
}

func handleMailSearch(mail methodCaller, accountID int32) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		query := strings.TrimSpace(r.URL.Query().Get("q"))
		account := strconv.Itoa(int(accountID))

		limit := searchPageLimit
		if raw := r.URL.Query().Get("limit"); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 100 {
				limit = n
			}
		}

		answer, err := runSearch(mail, account, query, limit)
		if err != nil {
			writeJSON(w, statusForSearchError(err), map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, answer)
	}
}

// runSearch is Email/query then SearchSnippet/get, in that order. An empty query
// and a query with no hits both answer with no rows and never call
// SearchSnippet/get: the method refuses an empty emailIds list
// (mail/handler.go:453-455), and there would be nothing to headline.
func runSearch(c methodCaller, account, query string, limit int) (searchAnswer, error) {
	query = strings.TrimSpace(query)
	answer := searchAnswer{Query: query, Emails: []searchSnippet{}, NotFound: []string{}}
	if query == "" || account == "" || account == "0" {
		return answer, nil
	}

	ids, total, err := runEmailQuery(c, account, query, limit)
	if err != nil {
		return answer, err
	}
	answer.Total = total
	if len(ids) == 0 {
		return answer, nil
	}

	snippets, notFound, err := runSnippetGet(c, account, ids, query)
	if err != nil {
		return answer, err
	}
	answer.Emails = snippets
	answer.NotFound = notFound
	return answer, nil
}

func runEmailQuery(c methodCaller, account, query string, limit int) ([]string, int, error) {
	args, err := json.Marshal(map[string]any{
		"accountId":      account,
		"filter":         map[string]any{"text": query},
		"limit":          limit,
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

func runSnippetGet(c methodCaller, account string, ids []string, query string) ([]searchSnippet, []string, error) {
	args, err := json.Marshal(map[string]any{
		"accountId": account,
		"emailIds":  ids,
		"filter":    map[string]any{"text": query},
	})
	if err != nil {
		return nil, nil, err
	}
	result, err := c.Handle("SearchSnippet/get", args)
	if err != nil {
		return nil, nil, err
	}
	var answer struct {
		List     []searchSnippet `json:"list"`
		NotFound []string        `json:"notFound"`
	}
	if err := remarshal(result, &answer); err != nil {
		return nil, nil, err
	}
	if answer.List == nil {
		answer.List = []searchSnippet{}
	}
	if answer.NotFound == nil {
		answer.NotFound = []string{}
	}
	return answer.List, answer.NotFound, nil
}

// remarshal turns one method's answer into the shape this route reads. The
// handler returns maps for the wire, so this is that same wire, decoded once.
func remarshal(from any, into any) error {
	raw, err := json.Marshal(from)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, into)
}

// statusForSearchError keeps the method's own fault visible as a status: a
// malformed request is the caller's, anything else is this server's.
func statusForSearchError(err error) int {
	var methodErr *mailjmap.MethodError
	if errors.As(err, &methodErr) {
		switch methodErr.Type {
		case mailjmap.CodeInvalidArguments, mailjmap.CodeUnsupportedFilter, mailjmap.CodeUnsupportedSort:
			return http.StatusBadRequest
		case mailjmap.CodeAccountNotFound:
			return http.StatusNotFound
		}
	}
	return http.StatusInternalServerError
}
