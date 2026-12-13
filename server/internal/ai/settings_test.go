package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/muava12/pl_mail/server/internal/enc"
)

// testKey is one 32-byte key, so a round trip test does not read the process
// environment and does not need APP_ENCRYPTION_KEY set.
var testKey = [32]byte{
	7, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15,
	16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31,
}

// memSource is the ai_settings row as a value, so the store's own SQL side can be
// driven without a database. It answers the one SELECT it is given and records
// what the INSERT sent.
type memSource struct {
	row      []any
	execSQL  string
	execArgs []any
	execErr  error
}

func (m *memSource) QueryRow(_ context.Context, _ string, _ ...any) pgx.Row {
	return &memRow{values: m.row}
}

func (m *memSource) Query(_ context.Context, _ string, _ ...any) (pgx.Rows, error) {
	return nil, errors.New("memSource: Query is not stubbed in this test")
}

func (m *memSource) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	m.execSQL, m.execArgs = sql, args
	return pgconn.NewCommandTag("INSERT 0 1"), m.execErr
}

// memRow assigns the column values to the pointers the caller scans into. It
// fails loudly on a type it does not have, which is what makes it a check of the
// scan rather than a stub that always agrees.
type memRow struct{ values []any }

func (r *memRow) Scan(dest ...any) error {
	if r.values == nil {
		// A fresh installation has no ai_settings row, and the store answers the
		// defaults for it.
		return pgx.ErrNoRows
	}
	if len(dest) != len(r.values) {
		return fmt.Errorf("memRow: %d columns into %d destinations", len(r.values), len(dest))
	}
	for i := range dest {
		target := reflect.ValueOf(dest[i]).Elem()
		if r.values[i] == nil {
			target.Set(reflect.Zero(target.Type()))
			continue
		}
		source := reflect.ValueOf(r.values[i])
		if source.Type() != target.Type() {
			return fmt.Errorf("memRow: column %d is %s, want %s", i, source.Type(), target.Type())
		}
		target.Set(source)
	}
	return nil
}

// The row Load reads, in the order it scans it.
func settingsRow(cfg Config, sealedToken *string) []any {
	enabled := cfg.Enabled
	base, chat, embed := cfg.BaseURL, cfg.ChatModel, cfg.EmbeddingModel
	similarity := cfg.MinSimilarity
	instruction := cfg.QueryInstruction
	provider := string(cfg.Provider.orDefault())
	return []any{
		enabled, &provider, &base, sealedToken, &chat, &embed,
		cfg.SearchEnabled, cfg.SummaryEnabled, &similarity, &instruction,
	}
}

func TestConfigRoundTripKeepsTheTokenSealed(t *testing.T) {
	source := &memSource{}
	store := Store{Src: source, Key: func() ([32]byte, error) { return testKey, nil }}

	cfg := Config{
		Enabled:        true,
		BaseURL:        "http://192.168.1.9:8080/v1",
		ChatModel:      "llama3.1:8b",
		EmbeddingModel: "qwen3-embedding:0.6b",
		SearchEnabled:  true,
		SummaryEnabled: true,
		MinSimilarity:  0.42,
	}
	plaintext := "sk-test-token-value"

	if err := store.Save(t.Context(), cfg, &plaintext); err != nil {
		t.Fatalf("save: %v", err)
	}

	// What went into the row: a sealed value, and not the token.
	if source.execArgs == nil {
		t.Fatal("no row was written")
	}
	sealed, ok := source.execArgs[3].(*string)
	if !ok || sealed == nil {
		t.Fatalf("api_token argument is %T, want the sealed string", source.execArgs[3])
	}
	if *sealed == plaintext {
		t.Fatal("the token was written in the clear")
	}
	if !enc.HasPrefix(*sealed) {
		t.Errorf("stored value %q does not carry the enc prefix", *sealed)
	}
	if strings.Contains(*sealed, plaintext) {
		t.Error("the stored value contains the token")
	}

	// What comes back: the same configuration, the token opened, and HasKey set.
	source.row = settingsRow(cfg, sealed)
	loaded, err := store.Load(t.Context())
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if loaded.BaseURL != cfg.BaseURL || loaded.ChatModel != cfg.ChatModel ||
		loaded.EmbeddingModel != cfg.EmbeddingModel {
		t.Errorf("loaded = %+v, want the row that was written", loaded)
	}
	if !loaded.Enabled || !loaded.SearchEnabled || !loaded.SummaryEnabled {
		t.Errorf("switches = %+v, want them as saved", loaded)
	}
	if !loaded.HasKey {
		t.Error("hasKey = false, want true: a token is stored")
	}

	endpoint, err := loaded.Endpoint()
	if err != nil {
		t.Fatalf("endpoint: %v", err)
	}
	if endpoint.Key != plaintext {
		t.Errorf("key = %q, want the token that was sealed", endpoint.Key)
	}
	if endpoint.BaseURL != cfg.BaseURL {
		t.Errorf("base URL = %q, want %q", endpoint.BaseURL, cfg.BaseURL)
	}

	// And the token is not a field any answer can carry: Config marshals without
	// it because the field is unexported, which is what keeps it out of the
	// settings screen's body.
	encoded, err := json.Marshal(loaded)
	if err != nil {
		t.Fatalf("encode config: %v", err)
	}
	if strings.Contains(string(encoded), plaintext) {
		t.Error("the token appears in the configuration the screen reads")
	}
}

func TestRoundTripOfAnEmptyFieldKeepsTheStoredToken(t *testing.T) {
	source := &memSource{}
	store := Store{Src: source, Key: func() ([32]byte, error) { return testKey, nil }}

	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.BaseURL = "http://model.test/v1"
	if err := store.Save(t.Context(), cfg, nil); err != nil {
		t.Fatalf("save: %v", err)
	}
	if source.execArgs[3] != (*string)(nil) {
		t.Errorf("api_token argument = %v, want nil so the upsert keeps the stored one", source.execArgs[3])
	}
}

func TestConfigWithNoRowIsOffAndEmpty(t *testing.T) {
	source := &memSource{row: nil}
	store := Store{Src: source, Key: func() ([32]byte, error) { return testKey, nil }}

	// A nil row is no row, which is what a fresh installation has: the answer is
	// the defaults and not an error.
	source.row = nil
	cfg, err := store.Load(t.Context())
	if err != nil {
		t.Fatalf("load with no row: %v", err)
	}
	if cfg.Enabled || cfg.HasKey || cfg.BaseURL != "" {
		t.Errorf("config = %+v, want the defaults for a server that has never set this up", cfg)
	}

	// With a row of zeros — the state a fresh INSERT would make — everything is
	// off and nothing is named.
	empty := DefaultConfig()
	source.row = settingsRow(empty, nil)
	cfg, err = store.Load(t.Context())
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Enabled || cfg.SearchEnabled || cfg.SummaryEnabled {
		t.Errorf("config = %+v, want every switch off by default", cfg)
	}
	if cfg.HasKey {
		t.Error("hasKey = true, want false: no token is stored")
	}
	if a := cfg.Availability(FeatureSearch, AiPrefs{}); a.Usable() {
		t.Error("a fresh installation offers a feature that is switched off")
	}
}

func TestATokenFromAnotherKeySaysSo(t *testing.T) {
	source := &memSource{}
	store := Store{Src: source, Key: func() ([32]byte, error) { return testKey, nil }}

	other := testKey
	other[0] ^= 0xFF
	sealed, err := enc.Seal("sk-test-token-value", other)
	if err != nil {
		t.Fatalf("seal: %v", err)
	}

	source.row = settingsRow(DefaultConfig(), &sealed)
	_, err = store.Load(t.Context())
	if err == nil {
		t.Fatal("a token sealed with another key was opened")
	}
	if !strings.Contains(err.Error(), "cannot be opened") {
		t.Errorf("error = %q, want it to name the cause", err)
	}
}

func TestSaveRefusesAnAddressThatIsNotOne(t *testing.T) {
	store := Store{Src: &memSource{}, Key: func() ([32]byte, error) { return testKey, nil }}

	cfg := DefaultConfig()
	cfg.BaseURL = "192.168.1.9:8080"
	if err := store.Save(t.Context(), cfg, nil); !errors.Is(err, ErrBadAddress) {
		t.Errorf("error = %v, want ErrBadAddress: a typed address with no scheme cannot be dialled", err)
	}

	// And a server with no key refuses to keep a token at all rather than
	// writing it in the clear.
	noKey := Store{Src: &memSource{}, Key: func() ([32]byte, error) {
		return [32]byte{}, errors.New("APP_ENCRYPTION_KEY is not set")
	}}
	key := "sk-test"
	err := noKey.Save(t.Context(), DefaultConfig(), &key)
	if !errors.Is(err, ErrNoSealingKey) {
		t.Errorf("error = %v, want ErrNoSealingKey", err)
	}
}

func TestPrefsAreSubtractions(t *testing.T) {
	prefs := AiPrefs{}
	if !prefs.Get(FeatureSearch) || !prefs.Get(FeatureSummary) {
		t.Error("a fresh row has both features off, want both answerable")
	}

	prefs = prefs.Set(FeatureSearch, false)
	if prefs.Get(FeatureSearch) || !prefs.SearchOff {
		t.Error("switching search off did not record the subtraction")
	}
	if prefs.Get(FeatureSummary) == false {
		t.Error("switching search off also switched the summary off")
	}

	prefs = prefs.Set(FeatureSearch, true)
	if prefs.SearchOff {
		t.Error("switching search back on left it stored as off")
	}
}

func TestTheDialectIsStoredAndComesBack(t *testing.T) {
	source := &memSource{}
	store := Store{Src: source, Key: func() ([32]byte, error) { return testKey, nil }}

	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.Provider = ProviderOllama
	cfg.BaseURL = "http://192.168.1.9:11434"
	if err := store.Save(t.Context(), cfg, nil); err != nil {
		t.Fatalf("save: %v", err)
	}

	// provider is the second argument: is_enabled, provider, base_url, …
	if got, _ := source.execArgs[1].(string); got != string(ProviderOllama) {
		t.Errorf("provider argument = %q, want %q", got, ProviderOllama)
	}

	source.row = settingsRow(cfg, nil)
	loaded, err := store.Load(t.Context())
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if loaded.Provider != ProviderOllama {
		t.Errorf("loaded provider = %q, want %q", loaded.Provider, ProviderOllama)
	}

	// A row saved with no dialect at all is the compatible one, which is what
	// every row written before there were two meant.
	unset := DefaultConfig()
	unset.Provider = ""
	source.row = settingsRow(unset, nil)
	loaded, err = store.Load(t.Context())
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if loaded.Provider != ProviderOpenAI {
		t.Errorf("loaded provider = %q, want %q for a row that names none", loaded.Provider, ProviderOpenAI)
	}
}
