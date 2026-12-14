//go:build integration

package main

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
	"github.com/muava12/pl_mail/server/internal/contacts"
	"github.com/muava12/pl_mail/server/internal/store"
)

// The route the composer calls must answer the contacts the importer wrote, for
// the signed-in person only. This drives the handler through its session guard
// against the playground database, so the wiring and the JSON shape are both
// covered: a route that answers 500 or an empty list would still pass a unit test
// of the reader.
func TestContactAutocompleteRoute(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://app:app@127.0.0.1:54329/app?sslmode=disable"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping %s: %v (is the playground db up?)", dsn, err)
	}

	email := fmt.Sprintf("contacts-route-%d@plmail.test", time.Now().UnixNano())
	var userID int32
	if err := pool.QueryRow(ctx, `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, 'x', 'Route', 'Test', now(), now())
		RETURNING id`, email).Scan(&userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM "user" WHERE id = $1`, userID)
	})

	st, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	importer := contacts.NewImporter(st)
	book := contacts.Book{Owner: userID, RemoteID: "http://carddav.test/route/", Name: "Route"}
	if _, err := importer.Import(ctx, book, []contacts.Resource{{
		Href: "http://carddav.test/route/ada.vcf",
		Raw:  "BEGIN:VCARD\nVERSION:4.0\nUID:route-ada\nFN:Ada Lovelace\nEMAIL;TYPE=work:ada@analytical.example\nEND:VCARD\n",
	}}); err != nil {
		t.Fatalf("import: %v", err)
	}

	sessions := auth.NewSessions([32]byte{11})
	sealed, err := sessions.Seal(sessions.New(userID, email, scopePassword))
	if err != nil {
		t.Fatalf("seal session: %v", err)
	}

	handler := requireSession(sessions, auth.NewService(store.New(pool)))(
		func(w http.ResponseWriter, r *http.Request, user auth.User) {
			handleContactAutocomplete(contacts.NewReader(st), user)(w, r)
		})

	t.Run("signed in", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/contacts/autocomplete?q=ada", nil)
		req.AddCookie(&http.Cookie{Name: auth.CookieName, Value: sealed})
		rec := httptest.NewRecorder()
		handler(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status %d, body %s", rec.Code, rec.Body.String())
		}
		var body struct {
			Suggestions []contacts.Suggestion `json:"suggestions"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode %s: %v", rec.Body.String(), err)
		}
		if len(body.Suggestions) != 1 {
			t.Fatalf("suggestions = %+v, want the one imported address", body.Suggestions)
		}
		if body.Suggestions[0].Email != "ada@analytical.example" ||
			body.Suggestions[0].Name != "Ada Lovelace" ||
			body.Suggestions[0].ContactID == 0 {
			t.Errorf("suggestion = %+v", body.Suggestions[0])
		}
	})

	t.Run("no cookie", func(t *testing.T) {
		rec := httptest.NewRecorder()
		handler(rec, httptest.NewRequest(http.MethodGet, "/api/contacts/autocomplete?q=ada", nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status %d, want 401", rec.Code)
		}
	})

	t.Run("empty query", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/contacts/autocomplete?q=", nil)
		req.AddCookie(&http.Cookie{Name: auth.CookieName, Value: sealed})
		rec := httptest.NewRecorder()
		handler(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d", rec.Code)
		}
		if got := rec.Body.String(); got != "{\"suggestions\":[]}\n" {
			t.Errorf("body = %s, want an empty list", got)
		}
	})
}
