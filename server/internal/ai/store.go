package ai

import (
	"context"
	"errors"
	"fmt"
	"html"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/muava12/pl_mail/server/internal/admin"
	"github.com/muava12/pl_mail/server/internal/enc"
	"github.com/muava12/pl_mail/server/internal/store"
)

// Source is the persistence this package needs. *pgxpool.Pool and pgx.Tx both
// satisfy it, so a test can drive the same code inside a rollback.
type Source interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// ErrBadAddress is an endpoint address this server will not store. It is a
// typo, not a fault, and the route answers it as a 400.
var ErrBadAddress = errors.New("the address must start with http:// or https://")

// ErrNoSealingKey is a server with no APP_ENCRYPTION_KEY, so a token could only
// be kept in the clear. It refuses rather than doing that.
var ErrNoSealingKey = errors.New("this server has no encryption key")

// Store reads and writes the frozen schema: the ai_settings singleton, the two
// switch columns on the "user" row, and the mail a feature works on. It creates
// no table and no column.
type Store struct {
	Src Source
	// Key seals and opens the stored API token. Nil means APP_ENCRYPTION_KEY
	// through internal/enc, and it is a field so a test can round trip a sealed
	// value without setting the process environment.
	Key func() ([32]byte, error)
}

// key is the sealing key this store uses.
func (s Store) key() ([32]byte, error) {
	if s.Key != nil {
		return s.Key()
	}
	return enc.KeyFromEnv()
}

// Load reads the singleton, or the defaults when no row exists yet.
//
// A stored token is opened here, so a server whose APP_ENCRYPTION_KEY changed
// reports that once, at the point where it matters, instead of failing later
// with an empty key and a 401 from an endpoint that was configured correctly.
func (s Store) Load(ctx context.Context) (Config, error) {
	cfg := DefaultConfig()

	var (
		baseURL, token, chat, embed *string
		provider                    *string
		minSimilarity               *float64
		instruction                 *string
	)
	err := s.Src.QueryRow(ctx, `
		SELECT is_enabled, provider, base_url, api_token, chat_model, embedding_model,
		       search_enabled, summary_enabled, semantic_min_similarity,
		       search_query_instruction
		FROM ai_settings ORDER BY singleton LIMIT 1`).
		Scan(&cfg.Enabled, &provider, &baseURL, &token, &chat, &embed,
			&cfg.SearchEnabled, &cfg.SummaryEnabled, &minSimilarity, &instruction)
	if errors.Is(err, pgx.ErrNoRows) {
		return cfg, nil
	}
	if err != nil {
		return Config{}, fmt.Errorf("load ai settings: %w", err)
	}

	// The column defaults to 'ollama' in the frozen schema, which is the
	// reference's first dialect. A row that says so is not a mistake here: it is
	// a row nobody has saved a dialect into yet, and the screen shows it as the
	// choice it currently is.
	cfg.Provider = Provider(deref(provider)).orDefault()
	cfg.BaseURL = deref(baseURL)
	cfg.ChatModel = deref(chat)
	cfg.EmbeddingModel = deref(embed)
	cfg.QueryInstruction = deref(instruction)
	if minSimilarity != nil {
		cfg.MinSimilarity = *minSimilarity
	}

	if sealed := deref(token); sealed != "" {
		if !enc.HasPrefix(sealed) {
			// A value written before the column was sealed is legal in the
			// reference: plaintext is what an old install has. It is still a
			// token, so it is used rather than discarded.
			cfg.key = sealed
			cfg.HasKey = true
			return cfg, nil
		}
		key, err := s.key()
		if err != nil {
			return Config{}, fmt.Errorf("the stored AI token cannot be opened: %w", err)
		}
		opened, err := enc.OpenWithKey(sealed, key)
		if err != nil {
			return Config{}, fmt.Errorf("the stored AI token cannot be opened: %w", err)
		}
		cfg.key = opened
		cfg.HasKey = true
	}

	return cfg, nil
}

// Save writes the singleton.
//
// apiKey is the token when one was typed, and nil when the field was left empty:
// nil keeps the stored token, because a screen that shows a mask cannot show the
// value it would otherwise save back. An empty string is not a way to erase a
// token — turning the feature off is, and it keeps the configuration underneath
// it, which is the difference between "we are not using this" and "we have lost
// the settings".
func (s Store) Save(ctx context.Context, cfg Config, apiKey *string) error {
	if base := strings.TrimSpace(cfg.BaseURL); base != "" && !strings.HasPrefix(strings.ToLower(base), "http") {
		return ErrBadAddress
	}

	var sealed *string
	if apiKey != nil && strings.TrimSpace(*apiKey) != "" {
		key, err := s.key()
		if err != nil {
			return fmt.Errorf("%w: %w", ErrNoSealingKey, err)
		}
		box, err := enc.Seal(strings.TrimSpace(*apiKey), key)
		if err != nil {
			return fmt.Errorf("seal the AI token: %w", err)
		}
		sealed = &box
	}

	minSimilarity := cfg.MinSimilarity
	if minSimilarity <= 0 {
		minSimilarity = DefaultMinSimilarity
	}

	// provider is written from the row's own answer rather than hardcoded. It was
	// 'openai' while there was one dialect; with two, a save that forgot it would
	// silently move an Ollama installation onto /chat/completions and report the
	// 404 that followed as a wrong model name.
	_, err := s.Src.Exec(ctx, `
		INSERT INTO ai_settings
			(singleton, is_enabled, provider, base_url, api_token, chat_model, embedding_model,
			 search_enabled, summary_enabled, semantic_min_similarity, search_query_instruction,
			 created_at, updated_at)
		VALUES (1, $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, now(), now())
		ON CONFLICT (singleton) DO UPDATE SET
			is_enabled = EXCLUDED.is_enabled,
			provider = EXCLUDED.provider,
			base_url = EXCLUDED.base_url,
			api_token = COALESCE(EXCLUDED.api_token, ai_settings.api_token),
			chat_model = EXCLUDED.chat_model,
			embedding_model = EXCLUDED.embedding_model,
			search_enabled = EXCLUDED.search_enabled,
			summary_enabled = EXCLUDED.summary_enabled,
			semantic_min_similarity = EXCLUDED.semantic_min_similarity,
			search_query_instruction = EXCLUDED.search_query_instruction,
			updated_at = now()`,
		cfg.Enabled, string(cfg.Provider.orDefault()), nullable(cfg.BaseURL), sealed,
		nullable(cfg.ChatModel), nullable(cfg.EmbeddingModel), cfg.SearchEnabled,
		cfg.SummaryEnabled, minSimilarity, exact(cfg.QueryInstruction))
	if err != nil {
		return fmt.Errorf("save ai settings: %w", err)
	}
	return nil
}

// Prefs reads one person's own answers.
func (s Store) Prefs(ctx context.Context, userID int32) (AiPrefs, error) {
	var p AiPrefs
	err := s.Src.QueryRow(ctx, `
		SELECT ai_search_off, ai_summary_off FROM "user"
		WHERE id = $1 AND deleted_at IS NULL`, userID).
		Scan(&p.SearchOff, &p.SummaryOff)
	if errors.Is(err, pgx.ErrNoRows) {
		return AiPrefs{}, admin.ErrNoUser
	}
	if err != nil {
		return AiPrefs{}, fmt.Errorf("load ai preferences: %w", err)
	}
	return p, nil
}

// SavePrefs writes one person's own answers.
//
// It writes only the two columns this port has a feature for: a save through
// this route must not clear ai_categorise_off or ai_writing_help_off, which the
// reference's remaining features own.
func (s Store) SavePrefs(ctx context.Context, userID int32, p AiPrefs) error {
	tag, err := s.Src.Exec(ctx, `
		UPDATE "user" SET ai_search_off = $2, ai_summary_off = $3, updated_at = now()
		WHERE id = $1 AND deleted_at IS NULL`, userID, p.SearchOff, p.SummaryOff)
	if err != nil {
		return fmt.Errorf("save ai preferences: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return admin.ErrNoUser
	}
	return nil
}

// Credential is the role and password hash a session is judged against, read
// from internal/store so the two screens cannot disagree about who the operator
// is: this source is the pool, not a *store.Store, so it takes the statement's
// function form.
func (s Store) Credential(ctx context.Context, userID int32) (bool, string, error) {
	return store.UserCredential(ctx, s.Src, userID)
}

// Thread reads one conversation in conversation order, for a summary.
//
// Ordered by the date the message carries, not by arrival: this account's own
// replies have no received_at, and sorting by arrival puts every one of them at
// the bottom. A summary of such a thread would describe an argument in which one
// side spoke only after the other had finished.
//
// The account join is the scoping. A thread id is a number a browser sends, and
// without it one person's summary is another person's mail.
func (s Store) Thread(ctx context.Context, userID, threadID int32) ([]Turn, error) {
	rows, err := s.Src.Query(ctx, `
		SELECT COALESCE(m.from_name, ''), COALESCE(m.from_address, ''),
		       COALESCE(m.body_text, ''), COALESCE(m.body_html_safe, '')
		FROM message m
		JOIN account a ON a.id = m.account_id
		WHERE m.thread_id = $2 AND a.usr_id = $1 AND m.vanished_at IS NULL
		ORDER BY COALESCE(m.sent_at, m.received_at, m.created_at), m.id`, userID, threadID)
	if err != nil {
		return nil, fmt.Errorf("read conversation: %w", err)
	}
	defer rows.Close()

	turns := make([]Turn, 0, 8)
	for rows.Next() {
		var name, address, text, markup string
		if err := rows.Scan(&name, &address, &text, &markup); err != nil {
			return nil, fmt.Errorf("read conversation: %w", err)
		}
		body := strings.TrimSpace(text)
		if body == "" {
			// A thread written in HTML alone has no text parts, and was summarised
			// as "no message content" in the reference (#477). body_html_safe is
			// the sanitised markup, so its text is what a reader would have seen.
			body = plainText(markup)
		}
		turns = append(turns, Turn{From: header(name, address), Body: body})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read conversation: %w", err)
	}
	if len(turns) == 0 {
		return nil, ErrNoThread
	}
	return turns, nil
}

// vectorRows is the ceiling on one ranking pass.
//
// The frozen schema keeps an embedding as real[], so the distance is computed
// here rather than by the database: pgvector's ORDER BY needs the vector variant
// of the column, which schema.sql does not have. Ranking the newest 5000 is the
// honest bound of that choice — a mailbox indexed past it searches the recent
// part by meaning and finds the rest by words, and the pgvector ordering that
// removes the bound lands with the search screen.
const vectorRows = 5000

// Vectors reads this person's stored embeddings at one model and width.
//
// Both bounds are in the query, not in a caller: vectors from two models are not
// comparable, and a 768-wide query against 1024-wide rows is compared over the
// first 768 components and answers a plausible number that means nothing.
func (s Store) Vectors(ctx context.Context, userID int32, model string, dimensions int) ([]Stored, error) {
	rows, err := s.Src.Query(ctx, `
		SELECT m.id, COALESCE(m.subject, ''), COALESCE(m.from_name, ''),
		       COALESCE(m.from_address, ''), COALESCE(m.sent_at, m.received_at, m.created_at),
		       me.embedding
		FROM message_embedding me
		JOIN message m ON m.id = me.message_id
		JOIN account a ON a.id = m.account_id
		WHERE a.usr_id = $1 AND me.model = $2 AND me.dimensions = $3 AND m.vanished_at IS NULL
		ORDER BY m.id DESC
		LIMIT $4`, userID, model, dimensions, vectorRows)
	if err != nil {
		return nil, fmt.Errorf("read embeddings: %w", err)
	}
	defer rows.Close()

	stored := make([]Stored, 0, 256)
	for rows.Next() {
		var (
			row              Stored
			name, address    string
			when             time.Time
			embeddingFloat32 []float32
		)
		if err := rows.Scan(&row.MessageID, &row.Subject, &name, &address, &when, &embeddingFloat32); err != nil {
			return nil, fmt.Errorf("read embeddings: %w", err)
		}
		row.From = header(name, address)
		row.When = when
		row.Vector = embeddingFloat32
		stored = append(stored, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read embeddings: %w", err)
	}
	return stored, nil
}

// header is one sender as a transcript line names them.
func header(name, address string) string {
	name, address = strings.TrimSpace(name), strings.TrimSpace(address)
	switch {
	case name == "" && address == "":
		return "unknown sender"
	case name == "":
		return address
	case address == "":
		return name
	}
	return name + " <" + address + ">"
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// nullable is a column that earns a NULL when nothing was typed. The value keeps
// its own edges: an address or a model name is compared to what a server prints,
// and a space nobody meant is a difference worth seeing.
func nullable(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	trimmed := strings.TrimSpace(s)
	return &trimmed
}

// exact is nullable for text whose whitespace MEANS something: the search
// instruction is concatenated onto the query, so the space that ends it is the
// separator between "Query:" and the words the person typed.
func exact(s string) *string {
	if s == "" {
		return nil
	}
	value := s
	return &value
}

// plainText is the readable text of sanitised markup.
//
// Deliberately small: bodies are sanitised before they reach this column
// (body_html_safe), so the job here is separating words from tags and entities,
// not parsing HTML. Two tags carry no space of their own close enough — <p> and
// <br> — and everything else is removed without adding one, which is exactly how
// the reference's ReadableBody arrives at a paragraph.
func plainText(markup string) string {
	if markup == "" {
		return ""
	}

	var out strings.Builder
	out.Grow(len(markup))

	inTag := false
	skipUntil := ""
	for i := 0; i < len(markup); i++ {
		c := markup[i]

		if skipUntil != "" {
			if strings.HasPrefix(markup[i:], skipUntil) {
				i += len(skipUntil) - 1
				skipUntil = ""
			}
			continue
		}
		if inTag {
			if c == '>' {
				inTag = false
			}
			continue
		}

		switch c {
		case '<':
			lower := strings.ToLower(markup[i:])
			if strings.HasPrefix(lower, "<script") {
				skipUntil = "</script>"
				continue
			}
			if strings.HasPrefix(lower, "<style") {
				skipUntil = "</style>"
				continue
			}
			if strings.HasPrefix(lower, "<br") || strings.HasPrefix(lower, "</p") ||
				strings.HasPrefix(lower, "</div") || strings.HasPrefix(lower, "</tr") ||
				strings.HasPrefix(lower, "</h") {
				out.WriteByte('\n')
			}
			inTag = true
		case '&':
			if end := strings.IndexByte(markup[i:], ';'); end > 0 && end <= 10 {
				out.WriteString(html.UnescapeString(markup[i : i+end+1]))
				i += end
				continue
			}
			out.WriteByte(c)
		default:
			out.WriteByte(c)
		}
	}

	return squeeze(out.String())
}

// squeeze trims each line and collapses runs of blank ones, so a transcript
// spends its budget on words instead of on the indentation of a mail template.
func squeeze(s string) string {
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	blank := false
	for _, line := range lines {
		line = strings.Join(strings.Fields(line), " ")
		if line == "" {
			if blank || len(out) == 0 {
				continue
			}
			blank = true
			out = append(out, "")
			continue
		}
		blank = false
		out = append(out, line)
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return strings.Join(out, "\n")
}
