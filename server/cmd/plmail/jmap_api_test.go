package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	mailjmap "github.com/muava12/pl_mail/server/internal/jmap/mail"
)

// The /jmap/api/ route, without a database: the envelope it writes and the
// context it hands to a handler.
//
// The four types a client switches on are seeded here as the errors the handlers
// raise, so the mapping is proved for every one of them — including serverFail,
// which a seeded database call cannot produce on demand.

// stubCall is one method call a handler answers with a canned result or error.
type stubCall struct {
	result any
	err    error
}

// stubHandler answers every method with the one call it was built with, and keeps
// the context it was given: the deadline and the cancellation of the request are
// what the route has to pass on (#188).
type stubHandler struct {
	call  stubCall
	ctx   context.Context
	calls int
}

func (h *stubHandler) HandleContext(ctx context.Context, method string, args json.RawMessage) (any, error) {
	h.ctx = ctx
	h.calls++
	if h.call.err != nil {
		return nil, h.call.err
	}
	return h.call.result, nil
}

// serve drives one request through the route and returns its envelope. The body
// names one call, whose arguments the test writes.
func serveAPIRequest(t *testing.T, h callHandler, method, args string) (int, map[string]any) {
	t.Helper()
	body := `{"methodCalls":[[` + strconv.Quote(method) + `,` + args + `,"c1"]]}`
	req := httptest.NewRequest(http.MethodPost, "/jmap/api/", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	(&jmapSurface{}).serveAPI(rec, req, h)
	if rec.Code != http.StatusOK {
		t.Fatalf("%s -> %d: %s", method, rec.Code, rec.Body.String())
	}
	var answer map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatalf("%s: decode: %v (%s)", method, err, rec.Body.String())
	}
	return rec.Code, answer
}

// methodError is the error object of the one method response an envelope carries.
func methodError(t *testing.T, answer map[string]any) map[string]any {
	t.Helper()
	responses, ok := answer["methodResponses"].([]any)
	if !ok || len(responses) != 1 {
		t.Fatalf("methodResponses = %v, want one", answer["methodResponses"])
	}
	tuple, ok := responses[0].([]any)
	if !ok || len(tuple) != 3 {
		t.Fatalf("method response = %v, want a name, a value and a callId", responses[0])
	}
	if tuple[0] != "Email/query" || tuple[2] != "c1" {
		t.Fatalf("method response = %v, want the name and callId the request sent", tuple)
	}
	value, ok := tuple[1].(map[string]any)
	if !ok {
		t.Fatalf("value = %v, want an object", tuple[1])
	}
	return value
}

// Four method errors, each read back as the type the handler raised. This is the
// bug of #193: before this route, all four arrived as serverFail.
func TestWireTypeIsTheErrorType(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"unsupportedMethod", &mailjmap.MethodError{Type: mailjmap.CodeUnsupportedMethod, Description: "Email/copy is not supported."}, "unsupportedMethod"},
		{"cannotCalculateChanges", &mailjmap.MethodError{Type: "cannotCalculateChanges", Description: "This server cannot calculate changes from that state."}, "cannotCalculateChanges"},
		{"invalidArguments", &mailjmap.MethodError{Type: mailjmap.CodeInvalidArguments, Description: `"ids" must be an array.`}, "invalidArguments"},
		{"serverFail", &mailjmap.MethodError{Type: mailjmap.CodeServerFail, Description: "The server could not answer this call."}, "serverFail"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := &stubHandler{call: stubCall{err: c.err}}
			_, answer := serveAPIRequest(t, h, "Email/query", `{"accountId":"7"}`)

			value := methodError(t, answer)
			if got := value["type"]; got != c.want {
				t.Fatalf("type = %v, want %q", got, c.want)
			}
			if got := value["description"]; got != c.err.Error() {
				t.Fatalf("description = %v, want the handler's sentence %q", got, c.err.Error())
			}
		})
	}
}

// An error that names no type of its own is a serverFail, and its text — which may
// carry SQL or the host a query dialled — stays out of the response.
func TestUntypedErrorIsAServerFailWithoutItsText(t *testing.T) {
	h := &stubHandler{call: stubCall{err: errors.New(`pq: relation "message" does not exist`)}}
	_, answer := serveAPIRequest(t, h, "Email/query", `{"accountId":"7"}`)

	value := methodError(t, answer)
	if got := value["type"]; got != "serverFail" {
		t.Fatalf("type = %v, want serverFail", got)
	}
	if description, _ := value["description"].(string); strings.Contains(description, "relation") {
		t.Fatalf("description = %q, want the fixed sentence instead of the driver's text", description)
	}
}

// A call runs on the request's context, with a deadline of its own, so a client
// that disconnects and a call that runs too long both stop the work (#188).
func TestCallRunsOnTheRequestContextWithADeadline(t *testing.T) {
	h := &stubHandler{call: stubCall{result: map[string]any{"ids": []string{}}}}
	serveAPIRequest(t, h, "Email/query", `{"accountId":"7"}`)

	if h.ctx == nil {
		t.Fatal("the handler was given no context")
	}
	deadline, ok := h.ctx.Deadline()
	if !ok {
		t.Fatal("the handler's context has no deadline")
	}
	if left := time.Until(deadline); left <= 0 || left > jmapCallTimeout {
		t.Fatalf("deadline is %v away, want one inside %v", left, jmapCallTimeout)
	}
}

// The context a handler is given is the request's, so cancelling the request
// cancels the call: a handler that waits on it returns at once instead of running
// to the end.
func TestCancellingTheRequestCancelsTheCall(t *testing.T) {
	body := `{"methodCalls":[["Email/query",{"accountId":"7"},"c1"]]}`
	req := httptest.NewRequest(http.MethodPost, "/jmap/api/", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	ctx, cancel := context.WithCancel(req.Context())
	req = req.WithContext(ctx)

	// The request goes away while the handler is still working.
	working := make(chan struct{})
	h := handlerFunc(func(ctx context.Context) (any, error) {
		close(working)
		<-ctx.Done()
		return nil, ctx.Err()
	})

	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		(&jmapSurface{}).serveAPI(rec, req, h)
	}()

	<-working
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the call kept running after its request was cancelled")
	}
}

// handlerFunc answers one call with whatever the test wants to observe.
type handlerFunc func(ctx context.Context) (any, error)

func (f handlerFunc) HandleContext(ctx context.Context, method string, args json.RawMessage) (any, error) {
	return f(ctx)
}

// A result reference reads an earlier call's result, which is the one place a
// request carries data from call to call (RFC 8620 §3.7).
func TestResultReferenceReadsTheEarlierCall(t *testing.T) {
	h := &stubHandler{call: stubCall{result: map[string]any{"ids": []string{"11", "12"}}}}
	body := `{"methodCalls":[
		["Email/query",{"accountId":"7"},"q"],
		["Email/get",{"accountId":"7","#ids":{"resultOf":"q","path":"/ids"}},"g"]
	]}`
	req := httptest.NewRequest(http.MethodPost, "/jmap/api/", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	(&jmapSurface{}).serveAPI(rec, req, h)

	if h.calls != 2 {
		t.Fatalf("%d calls reached the handler, want 2: %s", h.calls, rec.Body.String())
	}
}
