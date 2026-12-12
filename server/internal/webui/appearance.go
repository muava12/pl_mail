package webui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/muava12/pl_mail/server/internal/auth"
)

// Appearance is the three settings the appearance screen owns.
//
// They live on the "user" row (appearance_theme, appearance_density,
// appearance_font_scale), so they follow a person to another browser instead of
// sitting in one browser's storage. The reference keeps them in the same columns.
type Appearance struct {
	Theme     string  `json:"theme"`
	Density   string  `json:"density"`
	FontScale float64 `json:"fontScale"`
}

// Themes this port can paint. styles.css carries exactly these three token sets
// today; the reference's other 36 arrive with the generated theme list (P06), and
// until then a stored theme this port cannot paint falls back to the default
// tokens instead of painting an unstyled page.
var themes = map[string]bool{"default": true, "dark": true, "midnight": true}

var densities = map[string]bool{"comfortable": true, "compact": true}

// fontScales are the steps the screen offers. The column is a float, so the set
// here is fixed: an arbitrary scale would let one request ask for 0.01 and leave a
// page nobody can read.
var fontScales = map[float64]bool{0.875: true, 1: true, 1.125: true, 1.25: true}

// DefaultAppearance is what a new row answers: the paper tokens, comfortable rows,
// normal type. The column default is the reference's "paper" theme, which this
// port paints with its default token set.
var DefaultAppearance = Appearance{Theme: "default", Density: "comfortable", FontScale: 1}

// Valid reports whether every field is one this port can paint.
func (a Appearance) Valid() bool {
	return themes[a.Theme] && densities[a.Density] && fontScales[a.FontScale]
}

// normalise maps a stored row onto something paintable. A row the reference wrote
// can carry a theme this port has no tokens for yet ("paper", "nord"), so it
// degrades per field and never fails the page.
func (a Appearance) normalise() Appearance {
	out := DefaultAppearance
	if themes[a.Theme] {
		out.Theme = a.Theme
	}
	if densities[a.Density] {
		out.Density = a.Density
	}
	if fontScales[a.FontScale] {
		out.FontScale = a.FontScale
	}
	return out
}

// Source is the persistence this package needs. *pgxpool.Pool and pgx.Tx both
// satisfy it, so a test can drive the same code inside a rollback.
type Source interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// ErrNoUser means the row a session names is gone.
var ErrNoUser = errors.New("no such user")

// LoadAppearance reads one user's three settings.
func LoadAppearance(ctx context.Context, src Source, userID int32) (Appearance, error) {
	a, _, err := LoadAppearanceFor(ctx, src, userID)
	return a, err
}

// LoadAppearanceFor reads the painted columns and the stored password hash in one
// round trip. The shell asks on every page load, and the session it arrives with
// is only current while that hash is the one it was minted for, so the second
// question costs no second query.
func LoadAppearanceFor(ctx context.Context, src Source, userID int32) (Appearance, string, error) {
	var (
		a    Appearance
		hash string
	)
	err := src.QueryRow(ctx, `
		SELECT appearance_theme, appearance_density, appearance_font_scale, password
		FROM "user" WHERE id = $1 AND deleted_at IS NULL`, userID).
		Scan(&a.Theme, &a.Density, &a.FontScale, &hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return DefaultAppearance, "", ErrNoUser
	}
	if err != nil {
		return DefaultAppearance, "", fmt.Errorf("load appearance: %w", err)
	}
	return a.normalise(), hash, nil
}

// SaveAppearance writes one user's three settings and reports whether the row
// still exists. It is one statement because the three are saved together: a
// half-written row would paint a theme with another setting's density.
func SaveAppearance(ctx context.Context, src Source, userID int32, a Appearance) error {
	if !a.Valid() {
		return errors.New("appearance is not a value this port can paint")
	}
	tag, err := src.Exec(ctx, `
		UPDATE "user"
		SET appearance_theme = $2, appearance_density = $3,
		    appearance_font_scale = $4, updated_at = now()
		WHERE id = $1 AND deleted_at IS NULL`,
		userID, a.Theme, a.Density, a.FontScale)
	if err != nil {
		return fmt.Errorf("save appearance: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNoUser
	}
	return nil
}

// SetAppearance makes the shell paint, and the routes read, the signed-in
// person's row. Without it the shell still paints the cookie's theme, which is
// what a signed-out page (login, setup) has to do anyway.
func (h *Handler) SetAppearance(src Source, sessions *auth.Sessions) *Handler {
	h.prefs = src
	h.sessions = sessions
	return h
}

// Register puts the appearance routes on the server's mux. They sit under /api/
// so the shell's catch-all never answers them with HTML.
func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/appearance", h.readAppearance)
	mux.HandleFunc("PUT /api/appearance", h.writeAppearance)
}

// appearanceFrom is what the shell paints. The stored row wins over the cookie: a
// person who chose midnight on their phone must get midnight on this one. The
// cookie is the signed-out fallback, which is also what the check script drives.
func (h *Handler) appearanceFrom(r *http.Request) Appearance {
	out := DefaultAppearance
	if c, err := r.Cookie(themeCookie); err == nil && themes[c.Value] {
		out.Theme = c.Value
	}
	sess, ok := h.signedIn(r)
	if !ok || h.prefs == nil {
		return out
	}
	stored, hash, err := LoadAppearanceFor(r.Context(), h.prefs, sess.UserID)
	if err != nil {
		// A missing row is a stale cookie; a database that is down must paint
		// something rather than answer 500 for the whole app.
		return out
	}
	if !h.sessions.Match(sess, hash) {
		// A cookie minted before the password was reset paints the signed-out
		// page, which is what every other route answers it with.
		return out
	}
	return stored
}

// signedIn reads the session cookie. It resolves the cookie only, because the
// shell needs three columns, not a whole user row. Whether the cookie is still
// current is the next question, asked against the row those columns come from.
func (h *Handler) signedIn(r *http.Request) (auth.Session, bool) {
	if h.sessions == nil {
		return auth.Session{}, false
	}
	c, err := r.Cookie(auth.CookieName)
	if err != nil {
		return auth.Session{}, false
	}
	sess, err := h.sessions.Open(c.Value)
	if err != nil {
		return auth.Session{}, false
	}
	return sess, true
}

func (h *Handler) readAppearance(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.signedIn(r)
	if !ok {
		writeAppearanceError(w, http.StatusUnauthorized, "Sign in first.")
		return
	}
	if h.prefs == nil {
		writeAppearanceJSON(w, http.StatusOK, DefaultAppearance)
		return
	}
	current, hash, err := LoadAppearanceFor(r.Context(), h.prefs, sess.UserID)
	if err != nil {
		if errors.Is(err, ErrNoUser) {
			writeAppearanceError(w, http.StatusUnauthorized, "Sign in first.")
			return
		}
		writeAppearanceError(w, http.StatusInternalServerError, "The server could not read that.")
		return
	}
	if !h.sessions.Match(sess, hash) {
		writeAppearanceError(w, http.StatusUnauthorized, "Sign in first.")
		return
	}
	writeAppearanceJSON(w, http.StatusOK, current)
}

func (h *Handler) writeAppearance(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.signedIn(r)
	if !ok {
		writeAppearanceError(w, http.StatusUnauthorized, "Sign in first.")
		return
	}
	if h.prefs == nil {
		writeAppearanceError(w, http.StatusServiceUnavailable, "This server keeps no settings yet.")
		return
	}
	// The row is read before it is written, because the write is only allowed to
	// the password the cookie was minted for.
	_, hash, err := LoadAppearanceFor(r.Context(), h.prefs, sess.UserID)
	if err != nil {
		if errors.Is(err, ErrNoUser) {
			writeAppearanceError(w, http.StatusUnauthorized, "Sign in first.")
			return
		}
		writeAppearanceError(w, http.StatusInternalServerError, "The server could not read that.")
		return
	}
	if !h.sessions.Match(sess, hash) {
		writeAppearanceError(w, http.StatusUnauthorized, "Sign in first.")
		return
	}
	var body Appearance
	if err := decodeAppearance(w, r, &body); err != nil {
		writeAppearanceError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := SaveAppearance(r.Context(), h.prefs, sess.UserID, body); err != nil {
		if errors.Is(err, ErrNoUser) {
			writeAppearanceError(w, http.StatusUnauthorized, "Sign in first.")
			return
		}
		writeAppearanceError(w, http.StatusInternalServerError, "The server could not save that.")
		return
	}
	// The cookie follows the saved theme, so a page served while the database is
	// unreachable still paints the last choice.
	http.SetCookie(w, &http.Cookie{
		Name: themeCookie, Value: body.Theme, Path: "/", SameSite: http.SameSiteLaxMode,
		MaxAge: 400 * 24 * 60 * 60,
	})
	writeAppearanceJSON(w, http.StatusOK, body)
}

// decodeAppearance reads a JSON body of at most 1 KiB. The three fields are
// validated before anything is written, so a bad request leaves the row alone.
func decodeAppearance(w http.ResponseWriter, r *http.Request, dst *Appearance) error {
	if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		return errors.New("Send application/json.")
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<10))
	if err != nil {
		return errors.New("That request is too large.")
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return errors.New("That request is not JSON this server reads.")
	}
	if !dst.Valid() {
		return fmt.Errorf("Pick one theme (%s), one density (%s) and one font scale (%s).",
			joinKeys(themes), joinKeys(densities), joinScales())
	}
	return nil
}

func writeAppearanceJSON(w http.ResponseWriter, status int, body Appearance) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeAppearanceError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
}

func joinKeys(set map[string]bool) string {
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return strings.Join(keys, ", ")
}

func joinScales() string {
	scales := make([]string, 0, len(fontScales))
	for v := range fontScales {
		scales = append(scales, strconv.FormatFloat(v, 'g', -1, 64))
	}
	sort.Strings(scales)
	return strings.Join(scales, ", ")
}
