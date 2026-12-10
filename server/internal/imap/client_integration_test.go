//go:build integration

package imap

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	goimap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"

	"github.com/muava12/pl_mail/server/internal/store"
	"github.com/muava12/pl_mail/server/internal/sync"
)

func testDSN() string {
	if dsn := os.Getenv("DATABASE_URL"); dsn != "" {
		return dsn
	}
	return "postgres://app:app@127.0.0.1:54329/app?sslmode=disable"
}

// literal is an IMAP literal that reads once, in order. A fresh bytes.Reader on
// every Read call would replay the same bytes forever and hang the server.
type literal struct {
	r    *bytes.Reader
	size int64
}

func newLiteral(b []byte) literal { return literal{r: bytes.NewReader(b), size: int64(len(b))} }

func (l literal) Read(p []byte) (int, error) { return l.r.Read(p) }
func (l literal) Size() int64                { return l.size }

// startMemServer runs a real IMAP server in-process with n messages, and returns
// its address plus a stop function.
// startMemServerWithExtra seeds n plain messages plus one multipart message that
// carries an attachment, so part rows can be asserted.
func startMemServerWithExtra(t *testing.T, n int) string {
	t.Helper()

	user := imapmemserver.NewUser("imap@plmail.test", "secret")
	if err := user.Create("INBOX", nil); err != nil {
		t.Fatalf("create INBOX: %v", err)
	}
	for i := 0; i < n; i++ {
		body := fmt.Sprintf("Subject: message %d\r\n\r\nbody of message %d\r\n", i+1, i+1)
		// A nil AppendOptions panics inside the in-memory server, which
		// dereferences it. The real APPEND path always builds one.
		if _, err := user.Append("INBOX", newLiteral([]byte(body)), &goimap.AppendOptions{}); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}
	multipart := "From: Hotel Aare <book@hotel.example>\r\n" +
		"To: me@plmail.test\r\n" +
		"Subject: booking confirmed\r\n" +
		"Message-Id: <multi-1@example.test>\r\n" +
		"Date: Fri, 02 Oct 2026 02:46:00 +0800\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: multipart/mixed; boundary=BOUND\r\n\r\n" +
		"--BOUND\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nRoom 214, two nights.\r\n" +
		"--BOUND\r\nContent-Type: text/html; charset=utf-8\r\n\r\n" +
		"<p class=\"hotel\">Room <script>alert(1)</script>214 <img src=\"cid:logo@hotel.example\"></p>\r\n" +
		"--BOUND\r\nContent-Type: image/png; name=logo.png\r\n" +
		"Content-ID: <logo@hotel.example>\r\n" +
		"Content-Disposition: inline; filename=logo.png\r\n\r\n" +
		"\x89PNG fake\r\n" +
		"--BOUND\r\nContent-Type: application/pdf; name=booking.pdf\r\n" +
		"Content-Disposition: attachment; filename=booking.pdf\r\n\r\n%PDF-1.4 fake\r\n" +
		"--BOUND--\r\n"
	if _, err := user.Append("INBOX", newLiteral([]byte(multipart)), &goimap.AppendOptions{}); err != nil {
		t.Fatalf("append multipart: %v", err)
	}

	// An HTML-only reply: the sender's new text sits above a quoted history. Its
	// preview must cut the quote; its stored body must keep it.
	reply := "From: Reply Person <r@example.test>\r\n" +
		"To: me@plmail.test\r\n" +
		"Subject: Re: bookshelf\r\n" +
		"Message-Id: <reply-1@example.test>\r\n" +
		"Date: Sat, 03 Oct 2026 09:00:00 +0800\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: text/html; charset=utf-8\r\n\r\n" +
		"<p>My answer: it fits.</p>" +
		"<div>On 2 Oct 2026, Priya &lt;p@example.test&gt; wrote:</div>" +
		"<blockquote><p>old quoted text about the alcove</p></blockquote>\r\n"
	if _, err := user.Append("INBOX", newLiteral([]byte(reply)), &goimap.AppendOptions{}); err != nil {
		t.Fatalf("append reply: %v", err)
	}

	srv := imapserver.New(&imapserver.Options{
		// The client dials plain TCP in this test; the real deployment uses TLS
		// or STARTTLS, and the server refuses LOGIN without it otherwise.
		InsecureAuth: true,
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return imapmemserver.NewUserSession(user), nil, nil
		},
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	return ln.Addr().String()
}

func fixtureMailbox(t *testing.T, s *store.Store) int32 {
	t.Helper()
	ctx := context.Background()
	email := fmt.Sprintf("imap-test-%d@plmail.test", time.Now().UnixNano())

	var userID, accountID, mailboxID int32
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, 'x', 'Imap', 'Test', now(), now()) RETURNING id`,
		email).Scan(&userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = s.DB().Exec(context.Background(), `DELETE FROM "user" WHERE id = $1`, userID)
	})
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO account (username, auth_type, created_at, updated_at, usr_id, is_primary,
		                     graph_delta_links, incoming_protocol)
		VALUES ($1, 'password', now(), now(), $2, true, '{}', 'imap') RETURNING id`,
		email, userID).Scan(&accountID); err != nil {
		t.Fatalf("insert account: %v", err)
	}
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO mailbox (name, full_path, is_sync_enabled, is_idle_enabled,
		                     created_at, updated_at, account_id)
		VALUES ('INBOX', 'INBOX', true, true, now(), now(), $1) RETURNING id`,
		accountID).Scan(&mailboxID); err != nil {
		t.Fatalf("insert mailbox: %v", err)
	}
	return mailboxID
}

// counting wraps a Source and counts Fetch calls, to prove a second run has
// nothing left to do.
type counting struct {
	sync.Source
	fetches int
}

func (c *counting) Fetch(ctx context.Context, uid uint32) (sync.Fetched, error) {
	c.fetches++
	return c.Source.Fetch(ctx, uid)
}

// The transport test: a real IMAP server, the real client, the real importer,
// the frozen schema. Import 7 messages, then run again and expect no work.
func TestImportFromRealIMAPServer(t *testing.T) {
	addr := startMemServerWithExtra(t, 7) // 7 plain + 1 multipart + 1 html-only reply

	ctx := context.Background()
	s, err := store.Open(ctx, testDSN())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer s.Close()

	client, err := Dial(addr, "imap@plmail.test", "secret", "INBOX")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer client.Close()

	top, err := client.HighestUID(ctx)
	if err != nil {
		t.Fatalf("highest uid: %v", err)
	}
	if top != 9 {
		t.Fatalf("highest uid = %d, want 9", top)
	}
	validity, err := client.UIDValidity(ctx)
	if err != nil || validity == 0 {
		t.Fatalf("uid validity = %d, err %v", validity, err)
	}

	mailbox := fixtureMailbox(t, s)
	im := &sync.Importer{Store: s, Source: client, PageSize: 3}
	if err := im.Run(ctx, mailbox); err != nil {
		t.Fatalf("first import: %v", err)
	}

	ledger, err := s.Ledger(ctx, mailbox)
	if err != nil {
		t.Fatalf("ledger: %v", err)
	}
	if ledger.ImportFloorUID != 0 || ledger.ImportRemaining != 0 {
		t.Fatalf("after import: %+v", ledger)
	}
	if ledger.LastSeenUID != 9 {
		t.Fatalf("last seen uid = %d, want 9", ledger.LastSeenUID)
	}
	if ledger.UIDValidity != int64(validity) {
		t.Fatalf("stored uidvalidity = %d, want %d", ledger.UIDValidity, validity)
	}

	// Second run: the ledger says the import is done, so nothing is fetched.
	cw := &counting{Source: client}
	im2 := &sync.Importer{Store: s, Source: cw, PageSize: 3}
	if err := im2.Run(ctx, mailbox); err != nil {
		t.Fatalf("second import: %v", err)
	}
	if cw.fetches != 0 {
		t.Fatalf("second run fetched %d messages, want 0", cw.fetches)
	}

	// The bodies landed: one row per message, and the trigger filled search.
	rows, err := s.CountMessages(ctx, mailbox)
	if err != nil {
		t.Fatalf("count messages: %v", err)
	}
	if rows != 9 {
		t.Fatalf("message rows = %d, want 9", rows)
	}
	vectors, err := s.SearchVectorPresent(ctx, mailbox)
	if err != nil {
		t.Fatalf("search vectors: %v", err)
	}
	if vectors != 9 {
		t.Fatalf("search_vector filled for %d rows, want 9 (the trigger must do it)", vectors)
	}

	// preview/preview_key must actually land: the worker slice could not test the
	// INSERT without a database, so the proof lives here.
	var preview *string
	var previewKey *int16
	if err := s.DB().QueryRow(ctx,
		`SELECT preview, preview_key FROM message WHERE mailbox_id = $1 AND imap_uid = 1`,
		mailbox).Scan(&preview, &previewKey); err != nil {
		t.Fatalf("read preview: %v", err)
	}
	if preview == nil || *preview != "body of message 1" {
		t.Fatalf("preview = %v, want \"body of message 1\"", preview)
	}
	if previewKey == nil || *previewKey != 2 {
		t.Fatalf("preview_key = %v, want 2", previewKey)
	}

	// The multipart message must have produced one part row and one location per
	// message, and a search must find the attachment-bearing message.
	parts, err := s.CountParts(ctx, mailbox)
	if err != nil {
		t.Fatalf("count parts: %v", err)
	}
	if parts != 2 {
		t.Fatalf("message_part rows = %d, want 2 (logo.png + booking.pdf)", parts)
	}
	locations, err := s.CountLocations(ctx, mailbox)
	if err != nil {
		t.Fatalf("count locations: %v", err)
	}
	if locations != 9 {
		t.Fatalf("message_location rows = %d, want 9", locations)
	}
	safe, err := s.BodyHTMLSafe(ctx, mailbox, 8)
	if err != nil {
		t.Fatalf("body_html_safe: %v", err)
	}
	if !strings.Contains(safe, "Room") {
		t.Fatalf("sanitised HTML lost its text: %q", safe)
	}
	if strings.Contains(safe, "cid:logo@hotel.example") {
		t.Fatalf("cid reference was not resolved to the attachment route: %q", safe)
	}
	if !strings.Contains(safe, "/mail/attachment/") {
		t.Fatalf("resolved cid is missing its attachment route: %q", safe)
	}
	for _, forbidden := range []string{"<script", "class=", "alert(1)"} {
		if strings.Contains(safe, forbidden) {
			t.Fatalf("%s survived sanitising: %q", forbidden, safe)
		}
	}

	// The preview cuts the quoted history; the stored body keeps it.
	var replyPreview *string
	if err := s.DB().QueryRow(ctx,
		`SELECT preview FROM message WHERE mailbox_id = $1 AND imap_uid = 9`,
		mailbox).Scan(&replyPreview); err != nil {
		t.Fatalf("read reply preview: %v", err)
	}
	if replyPreview == nil || !strings.Contains(*replyPreview, "My answer") {
		t.Fatalf("preview lost the new text: %v", replyPreview)
	}
	if strings.Contains(*replyPreview, "old quoted text") {
		t.Fatalf("preview kept the quoted history: %q", *replyPreview)
	}
	replySafe, err := s.BodyHTMLSafe(ctx, mailbox, 9)
	if err != nil {
		t.Fatalf("reply body_html_safe: %v", err)
	}
	if !strings.Contains(replySafe, "old quoted text") {
		t.Fatalf("stored body should keep the quote for the reader to unfold: %q", replySafe)
	}

	booking, err := s.SearchText(ctx, mailbox, "booking confirmed")
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(booking) != 1 {
		t.Fatalf("search \"booking confirmed\" returned %d hits, want 1", len(booking))
	}
	ids, err := s.SearchText(ctx, mailbox, "subject")
	if err != nil {
		t.Fatalf("search text: %v", err)
	}
	if len(ids) != 0 {
		// The fixture subjects are "message N", not the word "subject".
		t.Fatalf("unexpected hits for 'subject': %v", ids)
	}
	hits, err := s.SearchText(ctx, mailbox, "message 3")
	if err != nil {
		t.Fatalf("search text: %v", err)
	}
	if len(hits) != 1 {
		t.Fatalf("search \"message 3\" returned %d hits, want 1", len(hits))
	}
}

// A changed UIDVALIDITY makes every stored UID stale, so the import restarts.
func TestUIDValidityChangeRestartsImport(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testDSN())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer s.Close()

	mailbox := fixtureMailbox(t, s)

	src := sync.NewFakeSource(5)
	src.Validity = 100
	im := &sync.Importer{Store: s, Source: src, PageSize: 2}
	if err := im.Run(ctx, mailbox); err != nil {
		t.Fatalf("first import: %v", err)
	}
	first, _ := s.Ledger(ctx, mailbox)
	if first.UIDValidity != 100 {
		t.Fatalf("stored validity = %d, want 100", first.UIDValidity)
	}

	// The server rebuilt the folder. Same message count, new generation.
	src2 := sync.NewFakeSource(5)
	src2.Validity = 200
	im2 := &sync.Importer{Store: s, Source: src2, PageSize: 2}
	if err := im2.Run(ctx, mailbox); err != nil {
		t.Fatalf("import after validity change: %v", err)
	}
	second, _ := s.Ledger(ctx, mailbox)
	if second.UIDValidity != 200 {
		t.Fatalf("stored validity = %d, want 200", second.UIDValidity)
	}
	if src2.DistinctFetched() != 5 {
		t.Fatalf("refetched %d messages after the rebuild, want 5", src2.DistinctFetched())
	}
}
