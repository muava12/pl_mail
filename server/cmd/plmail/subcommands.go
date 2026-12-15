package main

import (
	"context"
	"flag"
	"log"
	"net"
	"os"
	"strings"
	"time"

	"github.com/muava12/pl_mail/server/internal/imap"
	"github.com/muava12/pl_mail/server/internal/store"
	"github.com/muava12/pl_mail/server/internal/sync"
)

// The subcommands that read or repair one mailbox on the server: the readiness
// check, the sweep that marks vanished messages, one uid removed, and the read state
// re-read. The three that dial IMAP take the same three variables. backfillSigner is
// the one repair here that is not about one mailbox: it rewrites a column of
// message rows that no longer matches how the writer spells it (#214).

func dbping() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	s, err := store.Open(ctx, "")
	if err != nil {
		log.Fatalf("dbping: %v", err)
	}
	defer s.Close()

	facts, err := s.SchemaFacts(ctx)
	if err != nil {
		log.Fatalf("dbping: %v", err)
	}
	log.Printf("dbping ok: %d tables, extensions %s", facts.Tables, strings.Join(facts.Extensions, ","))
}

// sweepMailbox marks messages that left the server as vanished, then refreshes
// the folder counters.
func sweepMailbox(args []string) {
	fs := flag.NewFlagSet("sweep", flag.ExitOnError)
	host := fs.String("host", envOr("IMAP_HOST", ""), "IMAP host")
	port := fs.String("port", envOr("IMAP_PORT", "993"), "IMAP port")
	mailboxName := fs.String("mailbox", envOr("IMAP_MAILBOX", "INBOX"), "mailbox to sweep")
	mailboxID := fs.Int("mailbox-id", 0, "row id in the mailbox table")
	_ = fs.Parse(args)

	user := os.Getenv("IMAP_USER")
	password := os.Getenv("IMAP_PASSWORD")
	if *host == "" || user == "" || password == "" || *mailboxID == 0 {
		log.Fatal("sweep: set IMAP_HOST, IMAP_USER, IMAP_PASSWORD and pass -mailbox-id")
	}

	ctx := context.Background()
	st, err := store.Open(ctx, "")
	if err != nil {
		log.Fatalf("sweep: %v", err)
	}
	defer st.Close()

	client, err := imap.DialTLS(net.JoinHostPort(*host, *port), user, password, *mailboxName)
	if err != nil {
		log.Fatalf("sweep: %v", err)
	}
	defer client.Close()

	uids, err := client.UIDs(ctx, 1, ^uint32(0), 0)
	if err != nil {
		log.Fatalf("sweep: %v", err)
	}
	keep := make(map[uint32]struct{}, len(uids))
	for _, u := range uids {
		keep[u] = struct{}{}
	}

	marked, err := st.MarkVanished(ctx, int32(*mailboxID), keep)
	if err != nil {
		log.Fatalf("sweep: %v", err)
	}
	if err := st.RefreshMailboxCounts(ctx, int32(*mailboxID)); err != nil {
		log.Fatalf("sweep: %v", err)
	}
	log.Printf("sweep done: on server %d, vanished now %d", len(uids), marked)
}

// writeback carries one account's local changes to its IMAP server (#141): the
// read, starred, moved and trashed messages the person changed here. It is the
// same pass the settings screen starts from POST /api/mail/writeback, so a box
// whose screen does not work can still be caught up from a shell.
func writeback(args []string) {
	fs := flag.NewFlagSet("writeback", flag.ExitOnError)
	host := fs.String("host", envOr("IMAP_HOST", ""), "IMAP host")
	port := fs.String("port", envOr("IMAP_PORT", "993"), "IMAP port")
	mailboxName := fs.String("mailbox", envOr("IMAP_MAILBOX", "INBOX"), "mailbox to select first")
	accountID := fs.Int("account-id", 0, "row id in the account table")
	_ = fs.Parse(args)

	user := os.Getenv("IMAP_USER")
	password := os.Getenv("IMAP_PASSWORD")
	if *host == "" || user == "" || password == "" || *accountID == 0 {
		log.Fatal("writeback: set IMAP_HOST, IMAP_USER, IMAP_PASSWORD and pass -account-id")
	}

	ctx := context.Background()
	st, err := store.Open(ctx, "")
	if err != nil {
		log.Fatalf("writeback: %v", err)
	}
	defer st.Close()

	client, err := imap.DialTLS(net.JoinHostPort(*host, *port), user, password, *mailboxName)
	if err != nil {
		log.Fatalf("writeback: %v", err)
	}
	defer client.Close()

	push := &sync.Pusher{Store: st, Target: client}
	result, err := push.Run(ctx, int32(*accountID))
	if err != nil {
		log.Fatalf("writeback: %v", err)
	}
	log.Printf("writeback done: %d flags, %d moves, %d refused",
		result.Flags, result.Moves, len(result.Refusals))
}

func deleteUID(args []string) {
	fs := flag.NewFlagSet("delete-uid", flag.ExitOnError)
	host := fs.String("host", envOr("IMAP_HOST", ""), "IMAP host")
	port := fs.String("port", envOr("IMAP_PORT", "993"), "IMAP port")
	mailboxName := fs.String("mailbox", envOr("IMAP_MAILBOX", "INBOX"), "mailbox")
	uid := fs.Uint("uid", 0, "uid to delete")
	_ = fs.Parse(args)

	user := os.Getenv("IMAP_USER")
	password := os.Getenv("IMAP_PASSWORD")
	if *host == "" || user == "" || password == "" || *uid == 0 {
		log.Fatal("delete-uid: set IMAP_HOST, IMAP_USER, IMAP_PASSWORD and pass -uid")
	}

	client, err := imap.DialTLS(net.JoinHostPort(*host, *port), user, password, *mailboxName)
	if err != nil {
		log.Fatalf("delete-uid: %v", err)
	}
	defer client.Close()

	if err := client.DeleteUID(context.Background(), uint32(*uid)); err != nil {
		log.Fatalf("delete-uid: %v", err)
	}
	log.Printf("delete-uid done: uid %d removed from %s", *uid, *mailboxName)
}

func refreshFlags(args []string) {
	fs := flag.NewFlagSet("refresh-flags", flag.ExitOnError)
	host := fs.String("host", envOr("IMAP_HOST", ""), "IMAP host")
	port := fs.String("port", envOr("IMAP_PORT", "993"), "IMAP port")
	mailboxName := fs.String("mailbox", envOr("IMAP_MAILBOX", "INBOX"), "mailbox")
	mailboxID := fs.Int("mailbox-id", 0, "row id in the mailbox table")
	limit := fs.Int("limit", 50, "how many of the newest messages to refresh")
	_ = fs.Parse(args)

	user := os.Getenv("IMAP_USER")
	password := os.Getenv("IMAP_PASSWORD")
	if *host == "" || user == "" || password == "" || *mailboxID == 0 {
		log.Fatal("refresh-flags: set IMAP_HOST, IMAP_USER, IMAP_PASSWORD and pass -mailbox-id")
	}

	ctx := context.Background()
	st, err := store.Open(ctx, "")
	if err != nil {
		log.Fatalf("refresh-flags: %v", err)
	}
	defer st.Close()

	client, err := imap.DialTLS(net.JoinHostPort(*host, *port), user, password, *mailboxName)
	if err != nil {
		log.Fatalf("refresh-flags: %v", err)
	}
	defer client.Close()

	uids, err := client.UIDs(ctx, 1, ^uint32(0), *limit)
	if err != nil {
		log.Fatalf("refresh-flags: %v", err)
	}
	seen := 0
	for _, uid := range uids {
		fetched, ferr := client.Fetch(ctx, uid)
		if ferr != nil {
			log.Fatalf("refresh-flags: uid %d: %v", uid, ferr)
		}
		read := false
		for _, f := range fetched.Flags {
			if f == "\\Seen" {
				read = true
			}
		}
		if err := st.SetSeenByUID(ctx, int32(*mailboxID), uid, read); err != nil {
			log.Fatalf("refresh-flags: uid %d: %v", uid, err)
		}
		if read {
			seen++
		}
	}
	if err := st.RefreshMailboxCounts(ctx, int32(*mailboxID)); err != nil {
		log.Printf("refresh-flags: counters: %v", err)
	}
	log.Printf("refresh-flags done: %d messages, %d seen on the server", len(uids), seen)
}

// backfillSigner spells the stored signer values that kept a fingerprint's raw
// bytes in hex, and prints how many rows it rewrote (#214). It touches nothing
// but message.signer and rewrites nothing when it is run again, so an operator
// who is unsure whether it has run may simply run it twice.
func backfillSigner() {
	ctx := context.Background()

	st, err := store.Open(ctx, "")
	if err != nil {
		log.Fatalf("backfill-signer: %v", err)
	}
	defer st.Close()

	changed, err := st.BackfillSignerHex(ctx)
	if err != nil {
		log.Fatalf("backfill-signer: %v", err)
	}
	log.Printf("backfill-signer done: %d rows rewritten to hex", changed)
}
