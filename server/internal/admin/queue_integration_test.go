//go:build integration

package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/muava12/pl_mail/server/internal/auth"
	"github.com/muava12/pl_mail/server/internal/mailparse"
	"github.com/muava12/pl_mail/server/internal/store"
	"github.com/muava12/pl_mail/server/internal/testdb"
)

// The queue view is a statement about the real rows, so this test builds rows the
// way the server builds them (SaveMessage, then the submission columns) and reads
// the count back through the route. Against a real database rather than a fake,
// because the two things that can be wrong here are a predicate that disagrees
// with the worker's and a count that disagrees with the rows it lists.

// queueStore opens a store on a schema of the test's own, holding empty copies of
// the tables the queue view reads and the fixtures write. The numbers here are
// counts over the whole queue, and the database under test is shared with every
// other package of the run: in it, another package queues or cancels a row
// between the two reads and the count moves underneath the test (#235). The copy
// starts empty, so the counts are exact.
func queueStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(context.Background(), testdb.SchemaDSN(t,
		"user", "account", "mailbox", "message", "message_part", "message_location"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(s.Close)
	return s
}

// operator is one user and the account the queue rows hang off.
type operator struct {
	userID    int32
	accountID int32
	mailboxID int32
	// passwordHash is what the row carries in its password column. A session
	// cookie is bound to it, so a cookie minted with anything else is the stale
	// one a reset ends.
	passwordHash string
}

func newOperator(t *testing.T, pool *pgxpool.Pool, roles string) operator {
	t.Helper()
	ctx := context.Background()
	email := fmt.Sprintf("admin-view-%d@plmail.test", time.Now().UnixNano())

	var op operator
	op.passwordHash = operatorPassword
	if err := pool.QueryRow(ctx, `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, $2::json, $3, 'Operator', 'Test', now(), now()) RETURNING id`,
		email, roles, op.passwordHash).Scan(&op.userID); err != nil {
		t.Fatalf("user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM "user" WHERE id = $1`, op.userID)
	})

	if err := pool.QueryRow(ctx, `
		INSERT INTO account (username, email, auth_type, created_at, updated_at, usr_id, is_primary,
		                     graph_delta_links, incoming_protocol)
		VALUES ($1, $1, 'password', now(), now(), $2, true, '{}', 'imap') RETURNING id`,
		email, op.userID).Scan(&op.accountID); err != nil {
		t.Fatalf("account: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM account WHERE id = $1`, op.accountID)
	})

	if err := pool.QueryRow(ctx, `
		INSERT INTO mailbox (name, full_path, is_sync_enabled, is_idle_enabled, created_at, updated_at, account_id)
		VALUES ('INBOX', 'INBOX', true, true, now(), now(), $1) RETURNING id`,
		op.accountID).Scan(&op.mailboxID); err != nil {
		t.Fatalf("mailbox: %v", err)
	}
	return op
}

// queued writes one row that is due now, then backdates it, so the row is at the
// head of the queue whatever an earlier run left pending in the same database.
func queued(t *testing.T, s *store.Store, op operator, uid uint32, subject, failure string) int32 {
	t.Helper()
	ctx := context.Background()
	id, err := s.SaveMessage(ctx, op.mailboxID, op.accountID, uid, mailparse.Parsed{
		Subject: subject, To: []string{"you@example.test"}, Text: "body", Date: time.Now(),
	})
	if err != nil {
		t.Fatalf("save %q: %v", subject, err)
	}
	t.Cleanup(func() {
		_, _ = s.DB().Exec(context.Background(), `DELETE FROM message WHERE id = $1`, id)
	})
	if err := s.MarkSubmission(ctx, op.accountID, id, 0); err != nil {
		t.Fatalf("mark submission %q: %v", subject, err)
	}
	if failure != "" {
		if err := s.MarkSubmissionFailed(ctx, id, failure); err != nil {
			t.Fatalf("mark failed %q: %v", subject, err)
		}
	}
	// Each fixture row gets an age of its own, so the order in the queue is a
	// fact of the fixture and not of the clock: a larger uid means an older row.
	if _, err := s.DB().Exec(ctx,
		`UPDATE message SET submission_send_at = now() - make_interval(hours => $2) WHERE id = $1`,
		id, uid*12); err != nil {
		t.Fatalf("backdate %q: %v", subject, err)
	}
	return id
}

// indexOf finds one fixture row among the listed rows, or -1.
func indexOf(rows []QueueRow, subject string) int {
	for i, row := range rows {
		if row.Subject == subject {
			return i
		}
	}
	return -1
}

func TestTheQueueViewCountsTheRowsTheWorkerWouldTake(t *testing.T) {
	ctx := context.Background()
	s := queueStore(t)

	op := newOperator(t, s.DB(), `["ROLE_USER","ROLE_ADMIN"]`)

	before, err := s.LoadQueue(ctx, RecentLimit)
	if err != nil {
		t.Fatalf("queue before: %v", err)
	}
	if before.Pending != 0 || before.Failed != 0 {
		t.Fatalf("the copy starts empty, the queue answered %+v", before)
	}

	// Both rows carry the one code a live worker can write for them: the account
	// has no SMTP host, so a worker pass stores no_server and leaves the row
	// pending. A test that stored another word would be asserting against a race
	// with that worker, which is not what the screen's numbers mean.
	queued(t, s, op, 1, "Admin view -- waiting", ReasonNoServer)
	queued(t, s, op, 2, "Admin view -- failed", ReasonNoServer)
	// A cancelled request is not in the queue: the worker must never take it.
	cancelled := queued(t, s, op, 3, "Admin view -- cancelled", "")
	if err := s.CancelSubmission(ctx, op.accountID, cancelled); err != nil {
		t.Fatalf("cancel: %v", err)
	}

	after, err := s.LoadQueue(ctx, RecentLimit)
	if err != nil {
		t.Fatalf("queue after: %v", err)
	}
	if got, want := after.Pending, 2; got != want {
		t.Fatalf("pending %d, want %d (the cancelled row must not count)", got, want)
	}
	if got, want := after.Failed, 2; got != want {
		t.Fatalf("failed %d, want %d", got, want)
	}
	if after.OldestPendingSeconds < 0 {
		t.Fatalf("oldest age is %d, want a count of seconds", after.OldestPendingSeconds)
	}

	// Both fixture rows are listed, oldest first, with the short code an operator
	// acts on. The copy holds these rows and nothing else, so the order is the
	// fixture's and not the clock's.
	failed, waiting := indexOf(after.Rows, "Admin view -- failed"), indexOf(after.Rows, "Admin view -- waiting")
	if failed < 0 || waiting < 0 {
		t.Fatalf("the listed rows are %+v, want both fixture rows", after.Rows)
	}
	if failed > waiting {
		t.Fatalf("the older row is listed after the newer one: %+v", after.Rows)
	}
	if len(after.Rows) != 2 {
		t.Fatalf("%d rows, want the two fixture rows: %+v", len(after.Rows), after.Rows)
	}
	for _, i := range []int{failed, waiting} {
		if after.Rows[i].SendFailure != ReasonNoServer {
			t.Fatalf("row %+v, want the stored code %q", after.Rows[i], ReasonNoServer)
		}
	}
}

// The screen's promise is that the numbers it shows are the rows the server
// holds, so the route is driven with a real session cookie rather than called
// directly: a person without ROLE_ADMIN must not read the same numbers.
func TestTheRouteAnswersTheQueueToAnOperatorAndRefusesEveryoneElse(t *testing.T) {
	ctx := context.Background()
	s := queueStore(t)

	op := newOperator(t, s.DB(), `["ROLE_USER","ROLE_ADMIN"]`)
	plain := newOperator(t, s.DB(), `["ROLE_USER"]`)
	queued(t, s, op, 1, "Admin route -- failed", ReasonNoServer)

	sessions := auth.NewSessions([32]byte{7, 7, 7})
	mux := http.NewServeMux()
	(&Handler{Source: s, Sessions: sessions, Logs: NewRing(10), Push: NewPush()}).Register(mux)

	fetch := func(cookie *http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/admin/queue", nil)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	if rec := fetch(nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no session answered %d, want 401", rec.Code)
	}
	if rec := fetch(sessionCookieFor(t, sessions, plain)); rec.Code != http.StatusForbidden {
		t.Fatalf("a person without ROLE_ADMIN answered %d, want 403", rec.Code)
	}

	rec := fetch(sessionCookieFor(t, sessions, op))
	if rec.Code != http.StatusOK {
		t.Fatalf("an operator answered %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	var answer Queue
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatalf("decode queue: %v", err)
	}
	direct, err := s.LoadQueue(ctx, RecentLimit)
	if err != nil {
		t.Fatalf("queue: %v", err)
	}
	if answer.Pending != direct.Pending || answer.Failed != direct.Failed || len(answer.Rows) != len(direct.Rows) {
		t.Fatalf("route answered %+v, the table holds %+v", answer, direct)
	}
	if i := indexOf(answer.Rows, "Admin route -- failed"); i < 0 || answer.Rows[i].SendFailure != ReasonNoServer {
		t.Fatalf("the listed rows are %+v, want the fixture row with its code", answer.Rows)
	}
}

// operatorPassword is what these rows carry in the password column. It is not an
// argon2id string on purpose: a session cookie carries a print of the stored
// value, so a stable string proves the binding without a slow hash.
const operatorPassword = "x"

// sessionCookieFor mints the cookie a signed-in browser holds for one operator,
// bound to the hash in their row: the route refuses a cookie minted for another.
func sessionCookieFor(t *testing.T, sessions *auth.Sessions, op operator) *http.Cookie {
	t.Helper()
	value, err := sessions.Seal(sessions.New(op.userID, "person@plmail.test", op.passwordHash))
	if err != nil {
		t.Fatalf("seal session: %v", err)
	}
	return &http.Cookie{Name: auth.CookieName, Value: value}
}

// Main states once per package whether this run has a database, instead of every
// test in it failing with a dial error (#178).
func TestMain(m *testing.M) { os.Exit(testdb.Main(m)) }
