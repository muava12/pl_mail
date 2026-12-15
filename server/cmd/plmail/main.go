// Command plmail is the Go server for the plMail port.
//
// This is the P00 scaffold: it answers /healthz, the JMAP session discovery
// routes, the React shell and the built assets. It serves no JMAP methods yet
// and does not touch Postgres yet; both arrive in P01 to P03.
//
// CI covers this tree with gofmt, go vet and go test, and runs the
// //go:build integration suites against a real Postgres with pgvector
// (.github/workflows/ci.yaml).
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/muava12/pl_mail/server/internal/webui"
)

func main() {
	// `plmail dbping` answers one question: does the frozen schema answer this
	// binary? It is the readiness check the check scripts and the operator use.
	if len(os.Args) > 1 && os.Args[1] == "dbping" {
		dbping()
		return
	}
	// `plmail set-password` writes a new password into an existing user, which is
	// the way back in when the old one is forgotten. The password itself is on
	// stdin, never in a flag.
	if len(os.Args) > 1 && os.Args[1] == "set-password" {
		setPassword(os.Args[2:])
		return
	}

	// `plmail app-password` mints one app password for one user and prints it once.
	// It is the supported way to give a box a JMAP credential, and the way to keep
	// the file a client reads and the api_token row from drifting apart (#181).
	if len(os.Args) > 1 && os.Args[1] == "app-password" {
		appPassword(os.Args[2:])
		return
	}

	// `plmail imap-import` imports one real mailbox over IMAP. Credentials come
	// from the environment, never from a flag, so they cannot land in shell history.
	if len(os.Args) > 1 && os.Args[1] == "imap-import" {
		imapImport(os.Args[2:])
		return
	}

	// `plmail refresh-flags` re-reads the server's read state for the newest
	// messages, which the first import never asked for.
	if len(os.Args) > 1 && os.Args[1] == "refresh-flags" {
		refreshFlags(os.Args[2:])
		return
	}

	// `plmail delete-uid` removes one message from the server, for proving the
	// vanish path end to end.
	if len(os.Args) > 1 && os.Args[1] == "delete-uid" {
		deleteUID(os.Args[2:])
		return
	}

	// `plmail sweep` compares one mailbox with the server and marks the messages
	// that disappeared as vanished instead of deleting them.
	if len(os.Args) > 1 && os.Args[1] == "sweep" {
		sweepMailbox(os.Args[2:])
		return
	}

	// `plmail writeback` carries one account's local changes to its IMAP server:
	// the read, starred, moved and trashed messages the person changed here (#141).
	if len(os.Args) > 1 && os.Args[1] == "writeback" {
		writeback(os.Args[2:])
		return
	}

	// `plmail backfill-signer` spells the signer values the old writer kept as a
	// fingerprint's raw bytes in hex, so they read beside every other fingerprint
	// in the app. Running it again rewrites nothing (#214).
	if len(os.Args) > 1 && os.Args[1] == "backfill-signer" {
		backfillSigner()
		return
	}

	// `plmail contacts-import` reads one CardDAV address book into the contact
	// tables. Credentials come from the environment, never from a flag.
	if len(os.Args) > 1 && os.Args[1] == "contacts-import" {
		contactsImport(os.Args[2:])
		return
	}

	// `plmail import` drives the resumable importer against a mailbox. `--fake`
	// uses an in-memory source, which is what the kill -9 proof drives.
	if len(os.Args) > 1 && os.Args[1] == "import" {
		importMailbox(os.Args[2:])
		return
	}

	addr := flag.String("addr", envOr("PLMAIL_ADDR", ":8099"), "listen address")
	webroot := flag.String("webroot", envOr("PLMAIL_WEBROOT", "web/dist"), "directory holding the built React bundle")
	flag.Parse()

	ui, err := webui.New(*webroot)
	if err != nil {
		log.Fatalf("web ui: %v", err)
	}

	// A restart is a signal, not a kill. The same context ends the send queue and
	// asks the server to stop accepting, so a send that is on the wire when the
	// signal arrives finishes instead of dying with the process (issue #171).
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	mux, err := buildMux(ctx, *addr, ui)
	if err != nil {
		log.Fatalf("jmap: %v", err)
	}

	// Every route sits behind the one chain: the recover, the three headers and
	// the access line (issue #170).
	srv := &http.Server{Addr: *addr, Handler: withMiddleware(mux)}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), shutdownGrace)
		defer cancel()
		if err := srv.Shutdown(shutdown); err != nil {
			log.Printf("shutdown: %v", err)
		}
	}()

	log.Printf("plmail listening on %s (web root %s)", *addr, *webroot)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("listen: %v", err)
	}
}

// shutdownGrace is how long a request in flight has to finish once the process
// has been asked to stop. A request that needs longer is cut, which is what the
// deadline is for.
const shutdownGrace = 20 * time.Second
