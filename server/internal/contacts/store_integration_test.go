//go:build integration

package contacts

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/muava12/pl_mail/server/internal/store"
)

// The playground database. `docker compose -f compose.go-port.yaml up -d db`
// publishes it on 54329 with the app user; the same DSN the store tests use.
func testDSN() string {
	if dsn := os.Getenv("DATABASE_URL"); dsn != "" {
		return dsn
	}
	return "postgres://app:app@127.0.0.1:54329/app?sslmode=disable"
}

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()

	dsn := testDSN()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		t.Fatalf("ping %s: %v (is the playground db up?)", dsn, err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// owner creates a user and one account, because address_book's account column
// takes a real account id, and cleanup deletes the user, which cascades to the
// book and every contact under it.
func owner(t *testing.T, pool *pgxpool.Pool) (userID, accountID int32) {
	t.Helper()
	ctx := context.Background()
	email := fmt.Sprintf("contacts-test-%d@plmail.test", time.Now().UnixNano())

	if err := pool.QueryRow(ctx, `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, 'x', 'Contacts', 'Test', now(), now())
		RETURNING id`, email).Scan(&userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM "user" WHERE id = $1`, userID)
	})

	if err := pool.QueryRow(ctx, `
		INSERT INTO account (username, auth_type, created_at, updated_at, usr_id, is_primary,
		                     graph_delta_links, incoming_protocol)
		VALUES ($1, 'password', now(), now(), $2, true, '{}', 'imap')
		RETURNING id`, email, userID).Scan(&accountID); err != nil {
		t.Fatalf("insert account: %v", err)
	}
	return userID, accountID
}

// openTestStore is the write path these tests prove: internal/store against the
// frozen tables. The pool above is the fixtures'; this is the code under test.
func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), testDSN())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(st.Close)
	return st
}

// The idempotency the ticket asks for: a second import of the same book adds no
// duplicate. It reads the same fixture book twice through the same code path a
// real import uses, and then counts the rows the frozen schema holds.
func TestImportBookTwice(t *testing.T) {
	pool := testPool(t)
	userID, accountID := owner(t, pool)
	importer := NewImporter(openTestStore(t))
	ctx := context.Background()

	server := carddavServer(t, "ada", "engine")
	client := &Client{BookURL: server.URL + "/dav/", Username: "ada", Password: "engine"}

	resources, err := client.Book(ctx)
	if err != nil {
		t.Fatalf("read book: %v", err)
	}
	book := Book{Owner: userID, RemoteID: client.BookURL, Name: "CardDAV test book", AccountID: &accountID}

	first, err := importer.Import(ctx, book, resources)
	if err != nil {
		t.Fatalf("first import: %v", err)
	}
	if first.Added != 2 || first.Updated != 0 || first.Unchanged != 0 {
		t.Fatalf("first import = added %d updated %d unchanged %d, want 2/0/0",
			first.Added, first.Updated, first.Unchanged)
	}

	second, err := importer.Import(ctx, book, resources)
	if err != nil {
		t.Fatalf("second import: %v", err)
	}
	if second.Added != 0 || second.Updated != 0 || second.Unchanged != 2 {
		t.Fatalf("second import = added %d updated %d unchanged %d, want 0/0/2",
			second.Added, second.Updated, second.Unchanged)
	}
	if second.BookID != first.BookID {
		t.Errorf("the second import made book %d, the first made %d: one book, one row",
			second.BookID, first.BookID)
	}

	var books, contacts, emails int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM address_book WHERE usr_id = $1`, userID).Scan(&books); err != nil {
		t.Fatalf("count books: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM contacts_contact WHERE usr_id = $1`, userID).Scan(&contacts); err != nil {
		t.Fatalf("count contacts: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM contacts_contact_email e
		JOIN contacts_contact c ON c.id = e.contact_id WHERE c.usr_id = $1`, userID).Scan(&emails); err != nil {
		t.Fatalf("count emails: %v", err)
	}
	if books != 1 || contacts != 2 || emails != 3 {
		t.Fatalf("after two imports the book holds %d book(s), %d contact(s), %d email(s); want 1/2/3",
			books, contacts, emails)
	}
}

// A card that changed is written once and reported as updated; an address the
// card dropped loses its row. Without this, "idempotent" would only mean "never
// writes again", and a corrected card would never land.
func TestImportBookChangedCard(t *testing.T) {
	pool := testPool(t)
	userID, accountID := owner(t, pool)
	importer := NewImporter(openTestStore(t))
	ctx := context.Background()
	book := Book{Owner: userID, RemoteID: "http://carddav.test/book/", Name: "Changed", AccountID: &accountID}

	before := []Resource{{Href: "http://carddav.test/book/ada.vcf", Raw: fixture(t, "ada.vcf")}}
	if _, err := importer.Import(ctx, book, before); err != nil {
		t.Fatalf("first import: %v", err)
	}

	// The same UID with one address removed and the title changed.
	after := []Resource{{Href: "http://carddav.test/book/ada.vcf", Raw: `BEGIN:VCARD
VERSION:4.0
UID:urn:uuid:3f1c0a2e-1b44-4b64-9c2d-1f2b7c7b1a01
FN:Ada Lovelace
TITLE:Countess
EMAIL;TYPE=work:ada@analytical.example
END:VCARD
`}}
	result, err := importer.Import(ctx, book, after)
	if err != nil {
		t.Fatalf("second import: %v", err)
	}
	if result.Added != 0 || result.Updated != 1 || result.Unchanged != 0 {
		t.Fatalf("second import = added %d updated %d unchanged %d, want 0/1/0",
			result.Added, result.Updated, result.Unchanged)
	}

	var title string
	var emails int
	if err := pool.QueryRow(ctx, `
		SELECT job_title FROM contacts_contact WHERE address_book_id = $1`, result.BookID).Scan(&title); err != nil {
		t.Fatalf("read contact: %v", err)
	}
	if title != "Countess" {
		t.Errorf("job_title = %q, want Countess", title)
	}
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM contacts_contact_email WHERE contact_id = (
			SELECT id FROM contacts_contact WHERE address_book_id = $1)`, result.BookID).Scan(&emails); err != nil {
		t.Fatalf("count emails: %v", err)
	}
	if emails != 1 {
		t.Errorf("emails = %d, want 1: the dropped address must lose its row", emails)
	}
}

// Two contacts that hold one address are reported, and both rows stay. The
// importer never merges: merging is the user's decision, recorded separately.
func TestImportReportsDuplicateAndMergesNothing(t *testing.T) {
	pool := testPool(t)
	userID, accountID := owner(t, pool)
	importer := NewImporter(openTestStore(t))
	ctx := context.Background()
	book := Book{Owner: userID, RemoteID: "http://carddav.test/dupes/", Name: "Dupes", AccountID: &accountID}

	cards := []Resource{
		{Href: "http://carddav.test/dupes/a.vcf", Raw: "BEGIN:VCARD\nVERSION:4.0\nUID:a\nFN:Ada One\nEMAIL:shared@example.test\nEND:VCARD\n"},
		{Href: "http://carddav.test/dupes/b.vcf", Raw: "BEGIN:VCARD\nVERSION:4.0\nUID:b\nFN:Ada Two\nEMAIL:shared@example.test\nEND:VCARD\n"},
	}
	result, err := importer.Import(ctx, book, cards)
	if err != nil {
		t.Fatalf("import: %v", err)
	}

	if len(result.Duplicates) != 1 {
		t.Fatalf("duplicates = %d, want 1: %+v", len(result.Duplicates), result.Duplicates)
	}
	dup := result.Duplicates[0]
	if dup.Email != "shared@example.test" {
		t.Errorf("duplicate email = %q", dup.Email)
	}
	if len(dup.Contacts) != 2 {
		t.Fatalf("duplicate holds %d contacts, want 2: %+v", len(dup.Contacts), dup.Contacts)
	}
	names := map[string]bool{dup.Contacts[0].Name: true, dup.Contacts[1].Name: true}
	if !names["Ada One"] || !names["Ada Two"] {
		t.Errorf("duplicate contacts = %+v, want both names", dup.Contacts)
	}

	// Not merged: both contacts and both email rows survive.
	var contacts, emails int
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM contacts_contact WHERE address_book_id = $1`, result.BookID).Scan(&contacts); err != nil {
		t.Fatalf("count contacts: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM contacts_contact_email e
		JOIN contacts_contact c ON c.id = e.contact_id
		WHERE c.address_book_id = $1`, result.BookID).Scan(&emails); err != nil {
		t.Fatalf("count emails: %v", err)
	}
	if contacts != 2 || emails != 2 {
		t.Errorf("contacts %d, emails %d; want 2 and 2: a duplicate is reported, never merged", contacts, emails)
	}
}

// Autocomplete reads what the import wrote, best match first, and never crosses
// users.
func TestSuggestAfterImport(t *testing.T) {
	pool := testPool(t)
	userID, accountID := owner(t, pool)
	importer := NewImporter(openTestStore(t))
	reader := NewReader(openTestStore(t))
	ctx := context.Background()

	server := carddavServer(t, "ada", "engine")
	client := &Client{BookURL: server.URL + "/dav/", Username: "ada", Password: "engine"}
	resources, err := client.Book(ctx)
	if err != nil {
		t.Fatalf("read book: %v", err)
	}
	book := Book{Owner: userID, RemoteID: client.BookURL, Name: "Book", AccountID: &accountID}
	if _, err := importer.Import(ctx, book, resources); err != nil {
		t.Fatalf("import: %v", err)
	}

	got, err := reader.Suggest(ctx, userID, "ada")
	if err != nil {
		t.Fatalf("suggest: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("suggested %d rows, want 2: %+v", len(got), got)
	}
	// "ada@analytical.example" starts with the text; "ada@home.example" too. Both
	// are tier 2, so the order is the query's, by name: Ada Lovelace first.
	if got[0].Email != "ada@analytical.example" {
		t.Errorf("first = %q, want the analytical address", got[0].Email)
	}

	// Grace's address does not contain "ada", so she answers a query for "grace".
	byName, err := reader.Suggest(ctx, userID, "grace")
	if err != nil {
		t.Fatalf("suggest grace: %v", err)
	}
	if len(byName) != 1 || byName[0].Name != "Grace Hopper" {
		t.Fatalf("suggest grace = %+v, want Grace Hopper", byName)
	}

	// A second user sees nothing: the query is scoped to the owner.
	otherID, _ := owner(t, pool)
	if rows, err := reader.Suggest(ctx, otherID, "ada"); err != nil {
		t.Fatalf("suggest for other owner: %v", err)
	} else if len(rows) != 0 {
		t.Errorf("other owner saw %d rows of this owner's contacts", len(rows))
	}

	if empty, err := reader.Suggest(ctx, userID, "  "); err != nil {
		t.Fatalf("suggest blank: %v", err)
	} else if len(empty) != 0 {
		t.Errorf("blank query returned %d rows", len(empty))
	}
}
