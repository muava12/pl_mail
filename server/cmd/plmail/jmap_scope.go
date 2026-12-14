package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strconv"

	"github.com/muava12/pl_mail/server/internal/auth"
	mailjmap "github.com/muava12/pl_mail/server/internal/jmap/mail"
)

// The account-scope guard on the method route: a call that names an account this
// credential does not own is refused here, before any handler sees the id.

// maxJMAPRequest caps the body the scoping check reads before the library reads
// the same bytes. It is the size the library advertises to a client
// (go-jmapserver@v0.1.4 server.go:203), so a request a client was allowed to send
// is never cut short by this check.
const maxJMAPRequest = 10_000_000

// jmapCall is one method call as a client sent it: the method's name, the account
// it names, and the id its response must carry.
type jmapCall struct {
	name      string
	accountID string
	callID    string
}

// refuseForeignCalls answers a request that names an account this credential
// does not own, and reports whether it wrote that answer.
//
// The route that answers the calls types its own method errors (jmap_api.go), so a
// handler could raise accountNotFound unaided. This check still runs before the
// body reaches any handler: a foreign id stays out of every package, the body is
// bounded before it is read whole, and a client gets one answer per call it sent.
func (j *jmapSurface) refuseForeignCalls(w http.ResponseWriter, r *http.Request, accounts []auth.Account) bool {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxJMAPRequest+1))
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return true
	}
	if len(body) > maxJMAPRequest {
		// Refused rather than forwarded in part: a truncated envelope is not the
		// request the client sent, and guessing is worse than saying so.
		http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
		return true
	}
	// The library answers from these bytes, so they go back on the request.
	r.Body = io.NopCloser(bytes.NewReader(body))

	owned := make(map[string]bool, len(accounts))
	for _, a := range accounts {
		owned[strconv.Itoa(int(a.ID))] = true
	}

	responses := foreignRefusal(parseCalls(body), owned)
	if responses == nil {
		return false
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"sessionState":    "0",
		"methodResponses": responses,
	})
	return true
}

// parseCalls reads the method calls a request carries. A call this cannot read is
// skipped: the library answers a malformed envelope itself.
func parseCalls(body []byte) []jmapCall {
	var req struct {
		MethodCalls []json.RawMessage `json:"methodCalls"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return nil
	}
	calls := make([]jmapCall, 0, len(req.MethodCalls))
	for _, raw := range req.MethodCalls {
		var call [3]json.RawMessage
		if json.Unmarshal(raw, &call) != nil {
			continue
		}
		var c jmapCall
		_ = json.Unmarshal(call[0], &c.name)
		_ = json.Unmarshal(call[2], &c.callID)
		var envelope struct {
			AccountID json.RawMessage `json:"accountId"`
		}
		_ = json.Unmarshal(call[1], &envelope)
		_ = json.Unmarshal(envelope.AccountID, &c.accountID)
		calls = append(calls, c)
	}
	return calls
}

// foreignRefusal is the answer for a request that names an account this credential
// does not own, or nil when every call stays in scope. It answers one response
// per call: the calls that named a foreign account carry accountNotFound, and the
// rest say why they did not run.
func foreignRefusal(calls []jmapCall, owned map[string]bool) []any {
	foreign := false
	for _, c := range calls {
		if c.accountID != "" && !owned[c.accountID] {
			foreign = true
		}
	}
	if !foreign {
		return nil
	}

	responses := make([]any, 0, len(calls))
	for _, c := range calls {
		if c.accountID != "" && !owned[c.accountID] {
			responses = append(responses, []any{c.name, map[string]string{
				"type":        mailjmap.CodeAccountNotFound,
				"description": `No account "` + c.accountID + `" for this user.`,
			}, c.callID})
			continue
		}
		responses = append(responses, []any{c.name, map[string]string{
			"type":        mailjmap.CodeServerFail,
			"description": "This request names an account that is not yours.",
		}, c.callID})
	}
	return responses
}
