package main

import (
	"context"
	"flag"
	"log"
	"net"
	"os"
	"time"

	"github.com/muava12/pl_mail/server/internal/blob"
	"github.com/muava12/pl_mail/server/internal/imap"
	"github.com/muava12/pl_mail/server/internal/store"
	"github.com/muava12/pl_mail/server/internal/sync"
)

// The two subcommands that fill a mailbox: `imap-import` over a real server, and
// `import` over the in-memory source the kill -9 proof drives.

func importMailbox(args []string) {
	fs := flag.NewFlagSet("import", flag.ExitOnError)
	mailboxID := fs.Int("mailbox", 0, "mailbox id to import")
	fakeMsgs := fs.Int("fake-msgs", 20, "messages in the in-memory source")
	pageSize := fs.Int("page", 5, "messages per page")
	delay := fs.Duration("sleep", 0, "delay per stored message, for the kill -9 proof")
	_ = fs.Parse(args)

	ctx := context.Background()
	s, err := store.Open(ctx, "")
	if err != nil {
		log.Fatalf("import: %v", err)
	}
	defer s.Close()

	s.Blobs = &blob.Store{Dir: envOr("PLMAIL_BLOB_DIR", "var/uploads")}
	src := sync.NewFakeSource(*fakeMsgs)
	src.Delay = *delay
	// A death mid-page is proven by killing the process, so the source does not
	// need to fail on its own here.
	im := &sync.Importer{Store: s, Source: src, PageSize: *pageSize}
	if err := im.Run(ctx, int32(*mailboxID)); err != nil {
		log.Fatalf("import mailbox %d: %v", *mailboxID, err)
	}
	ledger, err := s.Ledger(ctx, int32(*mailboxID))
	if err != nil {
		log.Fatalf("import ledger: %v", err)
	}
	log.Printf("import done: mailbox %d floor=%d lastSeen=%d remaining=%d fetched=%d",
		*mailboxID, ledger.ImportFloorUID, ledger.LastSeenUID, ledger.ImportRemaining, src.DistinctFetched())
}

// imapImport imports one real mailbox into an existing mailbox row.
func imapImport(args []string) {
	fs := flag.NewFlagSet("imap-import", flag.ExitOnError)
	host := fs.String("host", envOr("IMAP_HOST", ""), "IMAP host")
	port := fs.String("port", envOr("IMAP_PORT", "993"), "IMAP port")
	mailboxName := fs.String("mailbox", envOr("IMAP_MAILBOX", "INBOX"), "mailbox to import")
	mailboxID := fs.Int("mailbox-id", 0, "row id in the mailbox table")
	_ = fs.Parse(args)

	user := os.Getenv("IMAP_USER")
	password := os.Getenv("IMAP_PASSWORD")
	if *host == "" || user == "" || password == "" || *mailboxID == 0 {
		log.Fatal("imap-import: set IMAP_HOST, IMAP_USER, IMAP_PASSWORD and pass -mailbox-id")
	}

	ctx := context.Background()
	st, err := store.Open(ctx, "")
	if err != nil {
		log.Fatalf("imap-import: %v", err)
	}
	defer st.Close()
	// A real import keeps each part's bytes, so an attachment stays downloadable
	// after the mailbox is fetched. Without a directory the rows land with an
	// empty storage_path and the routes answer 404.
	st.Blobs = &blob.Store{Dir: envOr("PLMAIL_BLOB_DIR", "var/uploads")}

	client, err := imap.DialTLS(net.JoinHostPort(*host, *port), user, password, *mailboxName)
	if err != nil {
		log.Fatalf("imap-import: %v", err)
	}
	defer client.Close()

	stop := make(chan struct{})
	go func() {
		t := time.NewTicker(10 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				if l, err := st.Ledger(ctx, int32(*mailboxID)); err == nil {
					if n, err := st.CountMessages(ctx, int32(*mailboxID)); err == nil {
						log.Printf("progress: top=%d stored=%d", l.LastSeenUID, n)
					}
				}
			}
		}
	}()
	defer close(stop)

	im := &sync.Importer{Store: st, Source: client, PageSize: 50}
	if err := im.Run(ctx, int32(*mailboxID)); err != nil {
		log.Fatalf("imap-import: %v", err)
	}
	ledger, err := st.Ledger(ctx, int32(*mailboxID))
	if err != nil {
		log.Fatalf("imap-import: %v", err)
	}
	count, err := st.CountMessages(ctx, int32(*mailboxID))
	if err != nil {
		log.Fatalf("imap-import: %v", err)
	}
	log.Printf("imap-import done: mailbox %d top=%d messages=%d", *mailboxID, ledger.LastSeenUID, count)
}
