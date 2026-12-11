package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	mailjmap "github.com/muava12/pl_mail/server/internal/jmap/mail"
)

// fakeMail answers the two methods the search route calls, records their order,
// and hands back what a real handler would: ids for Email/query, and the
// subjects and previews with the reference's sentinels for SearchSnippet/get.
type fakeMail struct {
	calls [2]string
	seen  int

	// The answer to each method, keyed by name.
	answers map[string]any
	err     error

	// The args each method received, so a test can check what was asked.
	args map[string]map[string]any

	// status is what handleMailSearch should answer with on err.
	status int
}

func (f *fakeMail) Handle(method string, args json.RawMessage) (any, error) {
	if f.seen < len(f.calls) {
		f.calls[f.seen] = method
	}
	f.seen++

	if f.answers == nil {
		f.answers = map[string]any{}
	}
	if f.args == nil {
		f.args = map[string]map[string]any{}
	}
	var decoded map[string]any
	_ = json.Unmarshal(args, &decoded)
	f.args[method] = decoded

	if f.err != nil {
		return nil, f.err
	}
	return f.answers[method], nil
}

// TestSearchRunsQueryThenSnippets is the ticket's first line: the box runs
// Email/query, then SearchSnippet/get for the ids it returned.
func TestSearchRunsQueryThenSnippets(t *testing.T) {
	mail := &fakeMail{answers: map[string]any{
		"Email/query":       map[string]any{"ids": []string{"7", "9"}, "total": 2},
		"SearchSnippet/get": map[string]any{"list": []map[string]string{{"emailId": "7", "subject": "Quarterly \x02numbers\x03", "preview": "the \x02quarterly\x03 report"}}, "notFound": []string{}},
	}}

	answer, err := runSearch(mail, "1", "quarterly", searchPageLimit)
	if err != nil {
		t.Fatalf("runSearch: %v", err)
	}

	if mail.calls[0] != "Email/query" || mail.calls[1] != "SearchSnippet/get" {
		t.Fatalf("calls = %v, want Email/query then SearchSnippet/get", mail.calls[:2])
	}
	if mail.seen != 2 {
		t.Fatalf("%d calls, want 2", mail.seen)
	}
	if got := mail.args["SearchSnippet/get"]["emailIds"]; got == nil {
		t.Fatalf("SearchSnippet/get got no emailIds: %v", mail.args["SearchSnippet/get"])
	}
	if len(answer.Emails) != 1 || answer.Emails[0].EmailID != "7" {
		t.Fatalf("emails = %+v", answer.Emails)
	}
	if answer.Total != 2 {
		t.Fatalf("total = %d, want 2", answer.Total)
	}

	// The sentinels must survive the trip: the client needs them to draw marks.
	if !strings.Contains(answer.Emails[0].Preview, "\x02quarterly\x03") {
		t.Fatalf("preview lost its sentinels: %q", answer.Emails[0].Preview)
	}
}

// TestSearchSkipsSnippetsWhenNothingMatched is the ticket's third line: no hits
// must answer with no rows, and must not call SearchSnippet/get with an empty
// id list, which that method refuses.
func TestSearchSkipsSnippetsWhenNothingMatched(t *testing.T) {
	mail := &fakeMail{answers: map[string]any{
		"Email/query": map[string]any{"ids": []string{}, "total": 0},
	}}

	answer, err := runSearch(mail, "1", "nothing matches this", searchPageLimit)
	if err != nil {
		t.Fatalf("runSearch: %v", err)
	}
	if mail.seen != 1 || mail.calls[0] != "Email/query" {
		t.Fatalf("calls = %v, want Email/query alone", mail.calls[:mail.seen])
	}
	if len(answer.Emails) != 0 || answer.Total != 0 {
		t.Fatalf("answer = %+v, want no rows", answer)
	}
}

// TestSearchWithEmptyQueryCallsNothing: clearing the box must not query the
// server with an empty search term.
func TestSearchWithEmptyQueryCallsNothing(t *testing.T) {
	mail := &fakeMail{}
	answer, err := runSearch(mail, "1", "   ", searchPageLimit)
	if err != nil {
		t.Fatalf("runSearch: %v", err)
	}
	if mail.seen != 0 {
		t.Fatalf("%d calls, want none", mail.seen)
	}
	if len(answer.Emails) != 0 {
		t.Fatalf("answer = %+v", answer)
	}
}

func TestSearchRouteAnswersJSON(t *testing.T) {
	mail := &fakeMail{answers: map[string]any{
		"Email/query":       map[string]any{"ids": []string{"3"}, "total": 1},
		"SearchSnippet/get": map[string]any{"list": []map[string]string{{"emailId": "3", "subject": "\x02Quarterly\x03 numbers", "preview": "planning for the next \x02quarter\x03"}}, "notFound": []string{}},
	}}

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/mail/search?q=quarterly", nil)
	handleMailSearch(mail, 1).ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
		t.Fatalf("content-type = %q", got)
	}
	var body searchAnswer
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Query != "quarterly" || len(body.Emails) != 1 {
		t.Fatalf("body = %+v", body)
	}
}

func TestSearchRouteMapsMethodFaultsToStatuses(t *testing.T) {
	cases := []struct {
		typ  string
		want int
	}{
		{mailjmap.CodeInvalidArguments, http.StatusBadRequest},
		{mailjmap.CodeUnsupportedFilter, http.StatusBadRequest},
		{mailjmap.CodeAccountNotFound, http.StatusNotFound},
		{mailjmap.CodeServerFail, http.StatusInternalServerError},
	}
	for _, tc := range cases {
		if got := statusForSearchError(&mailjmap.MethodError{Type: tc.typ}); got != tc.want {
			t.Errorf("%s -> %d, want %d", tc.typ, got, tc.want)
		}
	}
	if got := statusForSearchError(errors.New("boom")); got != http.StatusInternalServerError {
		t.Errorf("plain error -> %d", got)
	}
}
