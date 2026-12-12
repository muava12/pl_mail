package webui

import (
	"cmp"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/muava12/pl_mail/server/internal/auth"
)

// fakePasswordHash is the hash the fake row carries and the cookies in these tests
// are minted for. A row carrying another one is the stale session a reset makes.
const fakePasswordHash = "$argon2id$v=19$m=65536,t=3,p=1$c2FsdA$a2V5"

// fakeSource is the persistence without a database: one canned row to read and a
// record of what a save wrote, so the two routes can be driven as HTTP.
type fakeSource struct {
	theme    string
	density  string
	scale    float64
	password string
	rowErr   error

	saved    Appearance
	savedFor int32
	execErr  error
	touched  int
}

func (f *fakeSource) QueryRow(context.Context, string, ...any) pgx.Row { return f }

func (f *fakeSource) Scan(dest ...any) error {
	if f.rowErr != nil {
		return f.rowErr
	}
	*dest[0].(*string) = f.theme
	*dest[1].(*string) = f.density
	*dest[2].(*float64) = f.scale
	if len(dest) > 3 {
		// The row's password hash is what the cookie is checked against, so an
		// unset fake answers the same one sessionCookie mints with.
		*dest[3].(*string) = cmp.Or(f.password, fakePasswordHash)
	}
	return nil
}

func (f *fakeSource) Exec(_ context.Context, _ string, args ...any) (pgconn.CommandTag, error) {
	f.touched++
	if f.execErr != nil {
		return pgconn.CommandTag{}, f.execErr
	}
	f.savedFor = args[0].(int32)
	f.saved = Appearance{Theme: args[1].(string), Density: args[2].(string), FontScale: args[3].(float64)}
	return pgconn.NewCommandTag("UPDATE 1"), nil
}

// sessionCookie seals a session for userID and returns it as a request cookie.
func sessionCookie(t *testing.T, sessions *auth.Sessions, userID int32) *http.Cookie {
	t.Helper()
	sealed, err := sessions.Seal(sessions.New(userID, "appearance@plmail.test", fakePasswordHash))
	if err != nil {
		t.Fatalf("seal session: %v", err)
	}
	return &http.Cookie{Name: auth.CookieName, Value: sealed}
}

func newAppearanceHandler(t *testing.T, src Source, sessions *auth.Sessions) *Handler {
	t.Helper()
	h, err := New(fixture(t))
	if err != nil {
		t.Fatalf("webui.New: %v", err)
	}
	if src != nil && sessions != nil {
		h.SetAppearance(src, sessions)
	}
	return h
}

// A stored choice must be what the first paint is, before the bundle runs: that
// is the whole reason the shell is rendered by Go.
func TestShellPaintsTheStoredAppearance(t *testing.T) {
	sessions := auth.NewSessions([32]byte{1})
	src := &fakeSource{theme: "midnight", density: "compact", scale: 1.125}
	h := newAppearanceHandler(t, src, sessions)

	page := renderShell(t, h, []*http.Cookie{sessionCookie(t, sessions, 7)}, "")
	for _, want := range []string{
		`data-theme="midnight"`,
		`data-density="compact"`,
		`data-font-scale="1.125"`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("want %s in the first paint:\n%s", want, page)
		}
	}
	if src.touched != 0 {
		t.Fatal("rendering the shell wrote to the database")
	}
}

// The stored row beats the cookie: a person who chose dark on a phone must get
// dark on a laptop whose cookie still says paper.
func TestStoredThemeBeatsTheCookie(t *testing.T) {
	sessions := auth.NewSessions([32]byte{2})
	src := &fakeSource{theme: "dark", density: "comfortable", scale: 1}
	h := newAppearanceHandler(t, src, sessions)

	cookies := []*http.Cookie{sessionCookie(t, sessions, 7), {Name: themeCookie, Value: "midnight"}}
	if page := renderShell(t, h, cookies, ""); !strings.Contains(page, `data-theme="dark"`) {
		t.Fatalf("want the stored dark theme, not the cookie's midnight:\n%s", page)
	}
}

// A signed-out browser has no row, so the cookie is what the login and setup
// pages paint with. A database that is down must paint the same page, not a 500.
func TestShellFallsBackWithoutAUsableRow(t *testing.T) {
	sessions := auth.NewSessions([32]byte{3})
	src := &fakeSource{rowErr: pgx.ErrNoRows}
	h := newAppearanceHandler(t, src, sessions)

	cookie := []*http.Cookie{sessionCookie(t, sessions, 7), {Name: themeCookie, Value: "midnight"}}
	page := renderShell(t, h, cookie, "")
	if !strings.Contains(page, `data-theme="midnight"`) {
		t.Fatalf("a missing row should fall back to the cookie:\n%s", page)
	}
	if !strings.Contains(page, `data-density="comfortable"`) || !strings.Contains(page, `data-font-scale="1"`) {
		t.Fatalf("a missing row should fall back to the defaults:\n%s", page)
	}
}

// A row the reference wrote can carry values this port cannot paint. Each field
// degrades on its own, so one unknown theme does not throw away a chosen density.
func TestNormaliseDegradesEachField(t *testing.T) {
	stored := Appearance{Theme: "paper", Density: "compact", FontScale: 1.25}
	want := Appearance{Theme: "default", Density: "compact", FontScale: 1.25}
	if got := stored.normalise(); got != want {
		t.Fatalf("normalise(%+v) = %+v, want %+v", stored, got, want)
	}
}

func TestAppearanceRoundTripThroughTheRoutes(t *testing.T) {
	sessions := auth.NewSessions([32]byte{4})
	src := &fakeSource{theme: "default", density: "comfortable", scale: 1}
	h := newAppearanceHandler(t, src, sessions)
	mux := http.NewServeMux()
	h.Register(mux)

	// No cookie: a settings route answers nobody's settings.
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/appearance", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET without a session -> %d, want 401", rec.Code)
	}

	// Read what is stored.
	req := httptest.NewRequest(http.MethodGet, "/api/appearance", nil)
	req.AddCookie(sessionCookie(t, sessions, 7))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET with a session -> %d, want 200", rec.Code)
	}
	if body := rec.Body.String(); !strings.Contains(body, `"theme":"default"`) {
		t.Fatalf("GET answered %s", body)
	}

	// Write a new one.
	req = httptest.NewRequest(http.MethodPut, "/api/appearance",
		strings.NewReader(`{"theme":"midnight","density":"compact","fontScale":1.125}`))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(sessionCookie(t, sessions, 7))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT -> %d (%s), want 200", rec.Code, rec.Body.String())
	}
	want := Appearance{Theme: "midnight", Density: "compact", FontScale: 1.125}
	if src.saved != want || src.savedFor != 7 {
		t.Fatalf("saved %+v for user %d, want %+v for 7", src.saved, src.savedFor, want)
	}
	if cookie := rec.Header().Get("Set-Cookie"); !strings.Contains(cookie, themeCookie+"=midnight") {
		t.Fatalf("PUT did not keep the theme cookie in step: %q", cookie)
	}
}

// A value this port cannot paint is refused before it is written, so a bad
// request cannot leave the row half-changed.
func TestAppearanceRefusesValuesItCannotPaint(t *testing.T) {
	sessions := auth.NewSessions([32]byte{5})
	src := &fakeSource{theme: "default", density: "comfortable", scale: 1}
	h := newAppearanceHandler(t, src, sessions)
	mux := http.NewServeMux()
	h.Register(mux)

	for _, body := range []string{
		`{"theme":"solar","density":"comfortable","fontScale":1}`,
		`{"theme":"dark","density":"airy","fontScale":1}`,
		`{"theme":"dark","density":"compact","fontScale":0.01}`,
		`not json`,
	} {
		req := httptest.NewRequest(http.MethodPut, "/api/appearance", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(sessionCookie(t, sessions, 7))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s -> %d, want 400", body, rec.Code)
		}
	}
	if src.touched != 0 {
		t.Fatalf("a refused request reached the database %d times", src.touched)
	}
}

// The three columns are written in one statement: a theme saved with another
// setting's density would paint a state nobody chose.
func TestSaveAppearanceWritesAllThreeColumns(t *testing.T) {
	src := &fakeSource{}
	err := SaveAppearance(context.Background(), src, 4, Appearance{Theme: "dark", Density: "compact", FontScale: 0.875})
	if err != nil {
		t.Fatalf("SaveAppearance: %v", err)
	}
	want := Appearance{Theme: "dark", Density: "compact", FontScale: 0.875}
	if src.saved != want {
		t.Fatalf("saved %+v, want %+v", src.saved, want)
	}
}
