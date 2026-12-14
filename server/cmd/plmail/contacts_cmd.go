package main

import (
	"context"
	"encoding/json"
	"flag"
	"log"
	"os"
	"time"

	"github.com/muava12/pl_mail/server/internal/contacts"
	"github.com/muava12/pl_mail/server/internal/store"
)

// The `contacts-import` subcommand: one CardDAV address book into the contact
// tables, with its credential in the environment rather than in a flag.

// contactsImport reads one CardDAV address book into the contact tables.
//
// Credentials arrive in CARDDAV_USER and CARDDAV_PASSWORD, never in a flag, so
// they cannot land in shell history. The report is the importer's own answer:
// what it added, what it left alone, and every address two contacts share.
func contactsImport(args []string) {
	fs := flag.NewFlagSet("contacts-import", flag.ExitOnError)
	bookURL := fs.String("book", os.Getenv("CARDDAV_BOOK_URL"), "CardDAV collection url")
	name := fs.String("name", "", "label for the address book")
	userID := fs.Int("user", 0, "the user the contacts belong to")
	_ = fs.Parse(args)

	username := os.Getenv("CARDDAV_USER")
	password := os.Getenv("CARDDAV_PASSWORD")
	if *bookURL == "" || username == "" || password == "" || *userID == 0 {
		log.Fatal("contacts-import: set CARDDAV_BOOK_URL, CARDDAV_USER, CARDDAV_PASSWORD and pass -user")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	st, err := store.Open(ctx, "")
	if err != nil {
		log.Fatalf("contacts-import: %v", err)
	}
	defer st.Close()

	client := &contacts.Client{BookURL: *bookURL, Username: username, Password: password}
	resources, err := client.Book(ctx)
	if err != nil {
		log.Fatalf("contacts-import: %v", err)
	}

	importer := contacts.NewImporter(st)
	result, err := importer.Import(ctx, contacts.Book{
		Owner:    int32(*userID),
		RemoteID: *bookURL,
		Name:     *name,
	}, resources)
	if err != nil {
		log.Fatalf("contacts-import: %v", err)
	}

	out, _ := json.MarshalIndent(result, "", "  ")
	log.Printf("contacts-import: book %d: %d added, %d updated, %d unchanged, %d duplicate address(es)\n%s",
		result.BookID, result.Added, result.Updated, result.Unchanged, len(result.Duplicates), out)
}
