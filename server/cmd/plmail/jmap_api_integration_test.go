//go:build integration

package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/muava12/pl_mail/server/internal/store"
	"github.com/muava12/pl_mail/server/internal/testdb"
	"github.com/muava12/pl_mail/server/internal/webui"
)

// The /jmap/api/ envelope, on the wire and against real rows: the type a client
// switches on is the type the handler raised, and a request whose context is
// cancelled stops its query.
//
// Both are properties of the envelope the library writes (go-jmapserver@v0.1.4
// server.go:283-335), which is why they are tested here rather than in the
// handler packages: the handler raises the right type already, and a cancelled
// context only matters if the envelope passes it on.

// callJMAPWithArgs sends one method call with arguments the test wrote, the way a
// mail client does, and returns the status and the first method response.
func callJMAPWithArgs(t *testing.T, srv *httptest.Server, u scopeUser, method, args string) (int, jmapResponse) {
	t.Helper()
	body := fmt.Sprintf(`{"methodCalls":[[%q,%s,"c1"]]}`, method, args)
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/jmap/api/", strings.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(u.email+":"+u.secret)))

	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%s -> %d, want 200", method, res.StatusCode)
	}

	var answer struct {
		MethodResponses [][3]json.RawMessage `json:"methodResponses"`
	}
	if err := json.NewDecoder(res.Body).Decode(&answer); err != nil {
		t.Fatalf("%s: decode: %v", method, err)
	}
	if len(answer.MethodResponses) != 1 {
		t.Fatalf("%s: %d method responses, want 1", method, len(answer.MethodResponses))
	}
	out := jmapResponse{value: map[string]any{}}
	if err := json.Unmarshal(answer.MethodResponses[0][0], &out.name); err != nil {
		t.Fatalf("%s: decode name: %v", method, err)
	}
	if err := json.Unmarshal(answer.MethodResponses[0][1], &out.value); err != nil {
		t.Fatalf("%s: decode value: %v", method, err)
	}
	return res.StatusCode, out
}

// The three types a seeded call can raise, each read back from the wire. On
// origin/main every one of them arrives as serverFail, which is the bug: a client
// cannot choose between "never call this", "refetch" and "the server broke".
func TestMethodErrorsCarryTheirOwnWireType(t *testing.T) {
	t.Setenv("DATABASE_URL", testdb.DSN(t))

	st := openScopeStore(t)
	defer st.Close()

	alice := newScopeUser(t, st, "t188-wire", true)
	srv := newScopeServer(t)
	account := fmt.Sprint(alice.accountID)

	cases := []struct {
		name   string
		method string
		args   string
		want   string
	}{
		{
			name:   "a method this port refuses by name",
			method: "Email/copy",
			args:   `{"accountId":"` + account + `"}`,
			want:   "unsupportedMethod",
		},
		{
			name:   "a delta the server cannot compute",
			method: "Mailbox/changes",
			args:   `{"accountId":"` + account + `","sinceState":"999"}`,
			want:   "cannotCalculateChanges",
		},
		{
			name:   "an argument of the wrong type",
			method: "Email/get",
			args:   `{"accountId":"` + account + `","ids":["1"],"properties":"nope"}`,
			want:   "invalidArguments",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, answer := callJMAPWithArgs(t, srv, alice, c.method, c.args)
			if got := answer.value["type"]; got != c.want {
				t.Fatalf("%s answered type %v, want %q (response %v)", c.method, got, c.want, answer.value)
			}
		})
	}
}

// A request a client abandoned stops its query. The call is made to wait on a
// lock this test holds, so the wait is deterministic; the answer the test wants is
// that a Postgres backend stops waiting once the request's context is cancelled,
// instead of holding the connection and the backend after the browser is gone
// (#188).
func TestCancelledRequestStopsTheQuery(t *testing.T) {
	t.Setenv("DATABASE_URL", testdb.DSN(t))

	st := openScopeStore(t)
	t.Cleanup(st.Close)

	alice := newScopeUser(t, st, "t188-cancel", true)
	mux := jmapAPIMux(t)

	// Every read of message waits behind this lock, so Email/query cannot finish
	// on its own and the test decides when the request goes away.
	holdMessageLock(t, st)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	body := fmt.Sprintf(`{"methodCalls":[["Email/query",{"accountId":%q},"c1"]]}`, fmt.Sprint(alice.accountID))
	req := httptest.NewRequest(http.MethodPost, "/jmap/api/", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.SetBasicAuth(alice.email, alice.secret)
	req = req.WithContext(ctx)

	served := make(chan struct{})
	go func() {
		defer close(served)
		mux.ServeHTTP(httptest.NewRecorder(), req)
	}()

	// The credential is proved first, so the call is only waiting once a backend
	// is blocked on the lock.
	if !waitFor(t, 10*time.Second, func() bool { return messageQueryOnLock(t, st) }) {
		t.Fatalf("Email/query never reached the lock; the request cannot be cancelled mid-call")
	}

	cancel()

	select {
	case <-served:
	case <-time.After(5 * time.Second):
		t.Fatalf("the call was still running 5s after the request was cancelled: its query waits on a context the request does not own")
	}
	if !waitFor(t, 2*time.Second, func() bool { return !messageQueryOnLock(t, st) }) {
		t.Fatalf("the query was still waiting on the lock after the request was cancelled")
	}
}

// holdMessageLock takes ACCESS EXCLUSIVE on message for the rest of the test, on a
// connection of its own, so a read of that table waits instead of finishing.
func holdMessageLock(t *testing.T, st *store.Store) {
	t.Helper()
	ctx := context.Background()
	conn, err := st.DB().Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if _, err := conn.Exec(ctx, "BEGIN"); err != nil {
		conn.Release()
		t.Fatalf("begin: %v", err)
	}
	if _, err := conn.Exec(ctx, "LOCK TABLE message IN ACCESS EXCLUSIVE MODE"); err != nil {
		_, _ = conn.Exec(ctx, "ROLLBACK")
		conn.Release()
		t.Fatalf("lock message: %v", err)
	}
	t.Cleanup(func() {
		_, _ = conn.Exec(context.Background(), "ROLLBACK")
		conn.Release()
	})
}

// messageQueryOnLock reports whether a backend is waiting for a lock inside
// Email/query's page read. The query text of that read is the store's
// "SELECT m.id FROM message m WHERE ...", which the send queue's own reads of the
// same table do not share, so only the call under test can match.
func messageQueryOnLock(t *testing.T, st *store.Store) bool {
	t.Helper()
	var n int
	if err := st.DB().QueryRow(context.Background(), `
		SELECT count(*) FROM pg_stat_activity
		WHERE datname = current_database() AND wait_event_type = 'Lock'
		  AND query LIKE '%FROM message m WHERE%'`).Scan(&n); err != nil {
		t.Fatalf("pg_stat_activity: %v", err)
	}
	return n > 0
}

// waitFor polls cond until it holds or the budget runs out.
func waitFor(t *testing.T, budget time.Duration, cond func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(budget)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return cond()
}

// jmapAPIMux is buildMux's handler without a listener, so a test can hand it a
// context of its own.
func jmapAPIMux(t *testing.T) http.Handler {
	t.Helper()
	ui, err := webui.New(fixtureWebroot(t))
	if err != nil {
		t.Fatalf("webui.New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	mux, err := buildMux(ctx, "127.0.0.1:0", ui)
	if err != nil {
		t.Fatalf("buildMux: %v", err)
	}
	return mux
}
