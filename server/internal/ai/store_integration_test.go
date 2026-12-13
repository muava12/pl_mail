//go:build integration

package ai

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/muava12/pl_mail/server/internal/enc"
)

// The frozen schema, on the playground database. Everything here runs inside a
// transaction that is rolled back, so the row a run writes is gone before the
// next test looks, and no fixture has to be cleaned up by hand.
func testDSN() string {
	if dsn := os.Getenv("DATABASE_URL"); dsn != "" {
		return dsn
	}
	return "postgres://app:app@127.0.0.1:54329/app?sslmode=disable"
}

// rolledBack opens the pool and one transaction, and never commits.
func rolledBack(t *testing.T) (pgx.Tx, *pgxpool.Pool) {
	t.Helper()

	pool, err := pgxpool.New(t.Context(), testDSN())
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	t.Cleanup(pool.Close)

	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	t.Cleanup(func() {
		// Cancel, not Commit: nothing this test wrote may survive it.
		_ = tx.Rollback(context.Background())
	})
	return tx, pool
}

// fixtureUser inserts one person with one account, and returns both ids.
func fixtureUser(t *testing.T, tx pgx.Tx, email string) (userID, accountID int32) {
	t.Helper()

	if err := tx.QueryRow(t.Context(), `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, 'x', 'Test', 'Person', now(), now())
		RETURNING id`, email).Scan(&userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}

	if err := tx.QueryRow(t.Context(), `
		INSERT INTO account (username, email, auth_type, created_at, updated_at, usr_id,
		                     is_primary, graph_delta_links)
		VALUES ($1, $1, 'password', now(), now(), $2, true, '{}'::json)
		RETURNING id`, email, userID).Scan(&accountID); err != nil {
		t.Fatalf("insert account: %v", err)
	}
	return userID, accountID
}

// fixtureThread inserts one conversation with the messages given, and returns
// its id. Each message is (subject, fromName, fromAddress, body, sentAt).
func fixtureThread(t *testing.T, tx pgx.Tx, accountID int32, messages [][5]string) int32 {
	t.Helper()

	var threadID int32
	if err := tx.QueryRow(t.Context(), `
		INSERT INTO message_thread (subject, message_count, unread_count, account_id,
		                            threading_method, normalized_subject, attachment_count)
		VALUES ('Subject', $1, 0, $2, 'subject', 'subject', 0)
		RETURNING id`, len(messages), accountID).Scan(&threadID); err != nil {
		t.Fatalf("insert thread: %v", err)
	}

	for _, m := range messages {
		sentAt, err := time.Parse(time.RFC3339, m[4])
		if err != nil {
			t.Fatalf("parse sent at: %v", err)
		}
		if _, err := tx.Exec(t.Context(), `
			INSERT INTO message (subject, from_name, from_address, body_text, sent_at,
			                     created_at, updated_at, has_attachments, flags, cancelled,
			                     account_id, thread_id)
			VALUES ($1, $2, $3, $4, $5, now(), now(), false, '[]'::json, false, $6, $7)`,
			m[0], m[1], m[2], m[3], sentAt, accountID, threadID); err != nil {
			t.Fatalf("insert message: %v", err)
		}
	}
	return threadID
}

func TestSettingsRoundTripThroughPostgres(t *testing.T) {
	tx, _ := rolledBack(t)
	store := Store{Src: tx, Key: func() ([32]byte, error) { return testKey, nil }}

	// A server that has never configured this reads the defaults, not an error.
	empty, err := store.Load(t.Context())
	if err != nil {
		t.Fatalf("load on an empty table: %v", err)
	}
	if empty.Enabled || empty.HasKey {
		t.Errorf("defaults = %+v, want everything off and no token", empty)
	}

	cfg := Config{
		Enabled:          true,
		BaseURL:          "http://192.168.1.9:8080/v1",
		ChatModel:        "llama3.1:8b",
		EmbeddingModel:   "qwen3-embedding:0.6b",
		SearchEnabled:    true,
		SummaryEnabled:   true,
		MinSimilarity:    0.42,
		QueryInstruction: "Instruct: retrieve mail\nQuery: ",
	}
	token := "sk-integration-token"

	if err := store.Save(t.Context(), cfg, &token); err != nil {
		t.Fatalf("save: %v", err)
	}

	// The column holds a sealed value, which is the one thing that must never be
	// the token itself.
	var stored string
	if err := tx.QueryRow(t.Context(), `SELECT api_token FROM ai_settings`).Scan(&stored); err != nil {
		t.Fatalf("read column: %v", err)
	}
	if !enc.HasPrefix(stored) {
		t.Errorf("ai_settings.api_token = %.20q…, want the enc prefix", stored)
	}
	if strings.Contains(stored, token) {
		t.Error("ai_settings.api_token contains the token in the clear")
	}

	loaded, err := store.Load(t.Context())
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if loaded.BaseURL != cfg.BaseURL || loaded.ChatModel != cfg.ChatModel ||
		loaded.EmbeddingModel != cfg.EmbeddingModel || loaded.QueryInstruction != cfg.QueryInstruction {
		t.Errorf("loaded = %+v, want the row that was written", loaded)
	}
	if !loaded.Enabled || !loaded.SearchEnabled || !loaded.SummaryEnabled || !loaded.HasKey {
		t.Errorf("loaded = %+v, want every switch as saved and a token present", loaded)
	}
	endpoint, err := loaded.Endpoint()
	if err != nil {
		t.Fatalf("endpoint: %v", err)
	}
	if endpoint.Key != token {
		t.Errorf("key = %q, want the token that was sealed", endpoint.Key)
	}

	// A second save with no token keeps the stored one: the singleton upsert is
	// what makes that true, and a screen showing a mask depends on it.
	cfg.ChatModel = "llama3.1:70b"
	if err := store.Save(t.Context(), cfg, nil); err != nil {
		t.Fatalf("second save: %v", err)
	}
	loaded, err = store.Load(t.Context())
	if err != nil {
		t.Fatalf("load after the second save: %v", err)
	}
	if loaded.ChatModel != "llama3.1:70b" {
		t.Errorf("chat model = %q, want the newest one", loaded.ChatModel)
	}
	if endpoint, err := loaded.Endpoint(); err != nil || endpoint.Key != token {
		t.Errorf("key after a save with an empty field = %v (%v), want the stored token kept", endpoint, err)
	}

	// One row, always: the unique index on singleton is what the upsert writes to.
	var rows int
	if err := tx.QueryRow(t.Context(), `SELECT count(*) FROM ai_settings`).Scan(&rows); err != nil {
		t.Fatalf("count: %v", err)
	}
	if rows != 1 {
		t.Errorf("ai_settings rows = %d, want 1", rows)
	}

	// provider is the dialect the row names, and a row that names none is the
	// compatible one — every row written before there were two dialects meant
	// that. The column defaults to 'ollama' in the frozen schema, so a save that
	// forgot to write it would silently move this installation onto Ollama's
	// paths and report the 404 that followed as a bad model name.
	var provider string
	if err := tx.QueryRow(t.Context(), `SELECT provider FROM ai_settings`).Scan(&provider); err != nil {
		t.Fatalf("read provider: %v", err)
	}
	if provider != string(ProviderOpenAI) {
		t.Errorf("provider = %q, want %q for a configuration that names no dialect", provider, ProviderOpenAI)
	}

	// And a row that does name one keeps it, both in the column and back through
	// the screen's own read.
	cfg.Provider = ProviderOllama
	cfg.BaseURL = "http://192.168.1.9:11434"
	if err := store.Save(t.Context(), cfg, nil); err != nil {
		t.Fatalf("save as Ollama: %v", err)
	}
	if err := tx.QueryRow(t.Context(), `SELECT provider FROM ai_settings`).Scan(&provider); err != nil {
		t.Fatalf("read provider: %v", err)
	}
	if provider != string(ProviderOllama) {
		t.Errorf("provider = %q, want %q", provider, ProviderOllama)
	}
	loaded, err = store.Load(t.Context())
	if err != nil {
		t.Fatalf("load as Ollama: %v", err)
	}
	if loaded.Provider != ProviderOllama {
		t.Errorf("loaded provider = %q, want %q", loaded.Provider, ProviderOllama)
	}
	if endpoint, err := loaded.Endpoint(); err != nil || endpoint.Provider != ProviderOllama {
		t.Errorf("endpoint = %+v (%v), want the Ollama dialect", endpoint, err)
	}
}

func TestPrefsRoundTripThroughPostgres(t *testing.T) {
	tx, _ := rolledBack(t)
	store := Store{Src: tx, Key: func() ([32]byte, error) { return testKey, nil }}

	userID, _ := fixtureUser(t, tx, "prefs-"+time.Now().Format("150405.000000")+"@plmail.test")

	fresh, err := store.Prefs(t.Context(), userID)
	if err != nil {
		t.Fatalf("read prefs: %v", err)
	}
	if fresh.SearchOff || fresh.SummaryOff {
		t.Errorf("prefs = %+v, want a fresh row answerable on both features", fresh)
	}

	if err := store.SavePrefs(t.Context(), userID, AiPrefs{SearchOff: true}); err != nil {
		t.Fatalf("save prefs: %v", err)
	}
	after, err := store.Prefs(t.Context(), userID)
	if err != nil {
		t.Fatalf("read prefs back: %v", err)
	}
	if !after.SearchOff || after.SummaryOff {
		t.Errorf("prefs = %+v, want only search switched off", after)
	}

	// A save through this route must not touch the columns the reference's other
	// features own.
	var categoriseOff bool
	if err := tx.QueryRow(t.Context(), `SELECT ai_categorise_off FROM "user" WHERE id = $1`, userID).
		Scan(&categoriseOff); err != nil {
		t.Fatalf("read categorise switch: %v", err)
	}
	if categoriseOff {
		t.Error("a save through the AI route changed the categorisation switch")
	}
}

func TestThreadAndVectorsAreScopedToOnePerson(t *testing.T) {
	tx, _ := rolledBack(t)
	store := Store{Src: tx, Key: func() ([32]byte, error) { return testKey, nil }}

	stamp := time.Now().Format("150405.000000")
	owner, ownerAccount := fixtureUser(t, tx, "owner-"+stamp+"@plmail.test")
	stranger, strangerAccount := fixtureUser(t, tx, "stranger-"+stamp+"@plmail.test")

	// Arrival and send time disagree on purpose: the account's own reply has no
	// received_at, and sorting by arrival would put it at the bottom.
	ownerThread := fixtureThread(t, tx, ownerAccount, [][5]string{
		{"Subject", "Alice", "alice@example.test", "Can we move the review to Thursday?", "2026-03-02T09:00:00Z"},
		{"Subject", "Bob", "bob@example.test", "Thursday works.", "2026-03-03T09:00:00Z"},
	})
	fixtureThread(t, tx, strangerAccount, [][5]string{
		{"Subject", "Mallory", "mallory@example.test", "This is somebody else's mail.", "2026-03-01T09:00:00Z"},
	})

	turns, err := store.Thread(t.Context(), owner, ownerThread)
	if err != nil {
		t.Fatalf("read thread: %v", err)
	}
	if len(turns) != 2 {
		t.Fatalf("turns = %d, want the two of this person's conversation", len(turns))
	}
	if !strings.Contains(turns[0].Body, "move the review") {
		t.Errorf("first turn = %q, want the oldest message", turns[0].Body)
	}
	if turns[1].From != "Bob <bob@example.test>" {
		t.Errorf("second turn from = %q, want the newest message's sender", turns[1].From)
	}

	// A stranger asking for the same id gets nothing, which is the whole reason
	// the account join is in the query and not in the caller.
	if _, err := store.Thread(t.Context(), stranger, ownerThread); err == nil {
		t.Error("another person's thread id answered that person's mail")
	}

	// One embedding each, at the same model and width.
	for _, row := range []struct {
		account int32
		thread  int32
	}{
		{ownerAccount, ownerThread},
		{strangerAccount, ownerThread + 1},
	} {
		if _, err := tx.Exec(t.Context(), `
			INSERT INTO message_embedding (message_id, embedding, dimensions, model, created_at)
			SELECT id, ARRAY[0.6, 0.8]::real[], 2, 'qwen3-embedding:0.6b', now()
			FROM message WHERE account_id = $1 LIMIT 1`, row.account); err != nil {
			t.Fatalf("insert embedding: %v", err)
		}
	}

	stored, err := store.Vectors(t.Context(), owner, "qwen3-embedding:0.6b", 2)
	if err != nil {
		t.Fatalf("read vectors: %v", err)
	}
	if len(stored) != 1 {
		t.Fatalf("vectors = %d, want only this person's one", len(stored))
	}
	if len(stored[0].Vector) != 2 || stored[0].Vector[0] != 0.6 {
		t.Errorf("vector = %v, want the stored components", stored[0].Vector)
	}

	// Another width is another space, and must not be mixed in.
	if other, err := store.Vectors(t.Context(), owner, "qwen3-embedding:0.6b", 4); err != nil || len(other) != 0 {
		t.Errorf("vectors at another width = %d (%v), want 0", len(other), err)
	}
}
