package webui

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/muava12/pl_mail/server/internal/auth"
	"github.com/muava12/pl_mail/server/internal/blob"
)

// onePixelPNG is a real 1x1 transparent PNG. The routes decide a file's type
// from its bytes, so a test that sent made-up bytes would be testing the
// refusal rather than the save.
var onePixelPNG, _ = base64.StdEncoding.DecodeString(
	"iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==")

// onePixelJPEG is the smallest JPEG that sniffs as image/jpeg, which is what the
// signature route has to refuse.
var onePixelJPEG, _ = base64.StdEncoding.DecodeString(
	"/9j/4AAQSkZJRgABAQEAYABgAAD/2wBDAAgGBgcGBQgHBwcJCQgKDBQNDAsLDBkSEw8UHRofHh0a" +
		"HBwgJC4nICIsIxwcKDcpLDAxNDQ0Hyc5PTgyPC4zNDL/wAALCAABAAEBAREA/8QAHwAAAQUBAQEB" +
		"AQEAAAAAAAAAAAECAwQFBgcICQoL/8QAtRAAAgEDAwIEAwUFBAQAAAF9AQIDAAQRBRIhMUEGE1Fh" +
		"ByJxFDKBkaEII0KxwRVS0fAkM2JyggkKFhcYGRolJicoKSo0NTY3ODk6Q0RFRkdISUpTVFVWV1hZ" +
		"WmNkZWZnaGlqc3R1dnd4eXqDhIWGh4iJipKTlJWWl5iZmqKjpKWmp6ipqrKztLW2t7i5usLDxMXG" +
		"x8jJytLT1NXW19jZ2uHi4+Tl5ufo6erx8vP09fb3+Pn6/9oACAEBAAA/AKp/2Q==")

// fakeProfile is the "user" row without a database: one canned row to read, and
// a record of what a save wrote, so the routes can be driven as HTTP.
type fakeProfile struct {
	first, last, avatar, signature string
	rowErr, execErr                error
	wroteName, wroteColumn         string
	wroteFile                      string
}

func (f *fakeProfile) QueryRow(context.Context, string, ...any) pgx.Row { return f }

func (f *fakeProfile) Scan(dest ...any) error {
	if f.rowErr != nil {
		return f.rowErr
	}
	*dest[0].(*string) = f.first
	*dest[1].(*string) = f.last
	*dest[2].(*string) = f.avatar
	*dest[3].(*string) = f.signature
	*dest[4].(*string) = fakePasswordHash
	return nil
}

func (f *fakeProfile) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if f.execErr != nil {
		return pgconn.CommandTag{}, f.execErr
	}
	switch {
	case strings.Contains(sql, "name_first"):
		f.wroteName = args[1].(string) + " " + args[2].(string)
		f.first, f.last = args[1].(string), args[2].(string)
	case strings.Contains(sql, "avatar ="):
		f.wroteColumn, f.wroteFile = avatarColumn, args[1].(string)
		f.avatar = args[1].(string)
	case strings.Contains(sql, "signature ="):
		f.wroteColumn, f.wroteFile = signatureColumn, args[1].(string)
		f.signature = args[1].(string)
	}
	return pgconn.NewCommandTag("UPDATE 1"), nil
}

// newProfileHandler builds the screen's routes over a temp picture directory, so
// a test can see the file the row points at.
func newProfileHandler(t *testing.T, src Source, sessions *auth.Sessions) (*Profile, string, *http.ServeMux) {
	t.Helper()
	dir := t.TempDir()
	p := &Profile{Store: src, Pictures: &blob.Store{Dir: dir}, Sessions: sessions}
	mux := http.NewServeMux()
	p.Register(mux)
	return p, dir, mux
}

// formRequest builds the multipart body the screen's form posts.
func formRequest(t *testing.T, method, path string, fields map[string]string, file, fileName string, data []byte) *http.Request {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for name, value := range fields {
		if err := form.WriteField(name, value); err != nil {
			t.Fatalf("write field %s: %v", name, err)
		}
	}
	if file != "" {
		part, err := form.CreateFormFile(file, fileName)
		if err != nil {
			t.Fatalf("create file part: %v", err)
		}
		if _, err := part.Write(data); err != nil {
			t.Fatalf("write file: %v", err)
		}
	}
	if err := form.Close(); err != nil {
		t.Fatalf("close form: %v", err)
	}
	req := httptest.NewRequest(method, path, &body)
	req.Header.Set("Content-Type", form.FormDataContentType())
	return req
}

func TestProfileRefusesEverybodyWithoutASession(t *testing.T) {
	sessions := auth.NewSessions([32]byte{11})
	src := &fakeProfile{first: "Ada", last: "Lovelace"}
	_, _, mux := newProfileHandler(t, src, sessions)

	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/api/profile"},
		{http.MethodGet, "/api/profile/avatar"},
		{http.MethodGet, "/api/profile/signature"},
		{http.MethodDelete, "/api/profile/signature"},
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(route.method, route.path, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s without a session -> %d, want 401", route.method, route.path, rec.Code)
		}
	}
}

// The screen reads the name and whether either picture is set, and never the
// filenames: the browser asks for the picture at one fixed address.
func TestProfileReadsTheNamesAndTheTwoPictures(t *testing.T) {
	sessions := auth.NewSessions([32]byte{12})
	src := &fakeProfile{first: "Ada", last: "Lovelace", avatar: "a1.png", signature: "s1.png"}
	_, _, mux := newProfileHandler(t, src, sessions)

	req := httptest.NewRequest(http.MethodGet, "/api/profile", nil)
	req.AddCookie(sessionCookie(t, sessions, 7))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET -> %d (%s), want 200", rec.Code, rec.Body.String())
	}
	var got ProfileSettings
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	want := ProfileSettings{NameFirst: "Ada", NameLast: "Lovelace", HasAvatar: true, HasSignature: true}
	if got != want {
		t.Fatalf("GET answered %+v, want %+v", got, want)
	}
}

func TestProfileSavesTheName(t *testing.T) {
	sessions := auth.NewSessions([32]byte{13})
	src := &fakeProfile{first: "Ada", last: "Lovelace"}
	_, _, mux := newProfileHandler(t, src, sessions)

	req := formRequest(t, http.MethodPost, "/api/profile",
		map[string]string{"nameFirst": " Ada ", "nameLast": "Byron"}, "", "", nil)
	req.AddCookie(sessionCookie(t, sessions, 7))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("POST -> %d (%s), want 200", rec.Code, rec.Body.String())
	}
	if src.wroteName != "Ada Byron" {
		t.Fatalf("saved %q, want the trimmed pair", src.wroteName)
	}
	if !strings.Contains(rec.Body.String(), `"nameFirst":"Ada"`) {
		t.Fatalf("the answer does not read back what it saved: %s", rec.Body.String())
	}
}

// Both name columns are NOT NULL, so an empty one is refused before it is
// written rather than left to the database.
func TestProfileRefusesAnEmptyName(t *testing.T) {
	sessions := auth.NewSessions([32]byte{14})
	src := &fakeProfile{first: "Ada", last: "Lovelace"}
	_, _, mux := newProfileHandler(t, src, sessions)

	req := formRequest(t, http.MethodPost, "/api/profile",
		map[string]string{"nameFirst": "Ada", "nameLast": "  "}, "", "", nil)
	req.AddCookie(sessionCookie(t, sessions, 7))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST with an empty last name -> %d, want 400", rec.Code)
	}
	if src.wroteName != "" {
		t.Fatalf("a refused save still wrote %q", src.wroteName)
	}
}

// A new picture replaces the one the row pointed at, and the file behind the old
// name is removed rather than left in the directory for good.
func TestProfileStoresAPictureAndForgetsTheOldOne(t *testing.T) {
	sessions := auth.NewSessions([32]byte{15})
	src := &fakeProfile{first: "Ada", last: "Lovelace", avatar: "old.png"}
	_, dir, mux := newProfileHandler(t, src, sessions)
	old := filepath.Join(dir, "old.png")
	if err := os.WriteFile(old, onePixelPNG, 0o600); err != nil {
		t.Fatalf("seed the old picture: %v", err)
	}

	req := formRequest(t, http.MethodPost, "/api/profile",
		map[string]string{"nameFirst": "Ada", "nameLast": "Lovelace"}, "avatar", "me.png", onePixelPNG)
	req.AddCookie(sessionCookie(t, sessions, 7))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("POST with a picture -> %d (%s), want 200", rec.Code, rec.Body.String())
	}
	if src.wroteColumn != avatarColumn || src.avatar == "" || src.avatar == "old.png" {
		t.Fatalf("the row points at %q (column %q)", src.avatar, src.wroteColumn)
	}
	if _, err := os.Stat(filepath.Join(dir, src.avatar)); err != nil {
		t.Fatalf("the saved picture is not in the directory: %v", err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("the replaced picture is still on disk: %v", err)
	}

	// And the route serves it back.
	req = httptest.NewRequest(http.MethodGet, "/api/profile/avatar", nil)
	req.AddCookie(sessionCookie(t, sessions, 7))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "image/png") {
		t.Fatalf("GET the picture -> %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
}

func TestProfileRefusesAFileThatIsNotAPicture(t *testing.T) {
	sessions := auth.NewSessions([32]byte{16})
	src := &fakeProfile{first: "Ada", last: "Lovelace"}
	_, _, mux := newProfileHandler(t, src, sessions)

	req := formRequest(t, http.MethodPost, "/api/profile",
		map[string]string{"nameFirst": "Ada", "nameLast": "Lovelace"}, "avatar", "notes.txt", []byte("not a picture"))
	req.AddCookie(sessionCookie(t, sessions, 7))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST with a text file -> %d, want 400", rec.Code)
	}
	if src.avatar != "" {
		t.Fatalf("a refused picture still reached the row: %q", src.avatar)
	}
}

// The handwritten signature is PNG only: it is stamped onto somebody else's
// document and has to carry a transparent background.
func TestSignatureIsPNGOnlyAndCanBeRemoved(t *testing.T) {
	sessions := auth.NewSessions([32]byte{17})
	src := &fakeProfile{first: "Ada", last: "Lovelace"}
	_, dir, mux := newProfileHandler(t, src, sessions)

	req := formRequest(t, http.MethodPost, "/api/profile/signature", nil, "signature", "sign.png", onePixelJPEG)
	req.AddCookie(sessionCookie(t, sessions, 7))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST a JPEG signature -> %d, want 400", rec.Code)
	}

	req = formRequest(t, http.MethodPost, "/api/profile/signature", nil, "signature", "sign.png", onePixelPNG)
	req.AddCookie(sessionCookie(t, sessions, 7))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST a PNG signature -> %d (%s), want 200", rec.Code, rec.Body.String())
	}
	if src.wroteColumn != signatureColumn || src.signature == "" {
		t.Fatalf("the row points at %q (column %q)", src.signature, src.wroteColumn)
	}
	if !strings.Contains(rec.Body.String(), `"hasSignature":true`) {
		t.Fatalf("the answer does not say the signature is saved: %s", rec.Body.String())
	}
	stored := filepath.Join(dir, src.signature)

	req = httptest.NewRequest(http.MethodDelete, "/api/profile/signature", nil)
	req.AddCookie(sessionCookie(t, sessions, 7))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE -> %d (%s), want 200", rec.Code, rec.Body.String())
	}
	if src.signature != "" {
		t.Fatalf("the row still points at %q", src.signature)
	}
	if _, err := os.Stat(stored); !os.IsNotExist(err) {
		t.Fatalf("the removed signature is still on disk: %v", err)
	}
}

// A row that is gone is a stale session, not a server fault.
func TestProfileRefusesAStaleSession(t *testing.T) {
	sessions := auth.NewSessions([32]byte{18})
	src := &fakeProfile{rowErr: pgx.ErrNoRows}
	_, _, mux := newProfileHandler(t, src, sessions)

	req := httptest.NewRequest(http.MethodGet, "/api/profile", nil)
	req.AddCookie(sessionCookie(t, sessions, 7))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET with a stale session -> %d, want 401", rec.Code)
	}
}
