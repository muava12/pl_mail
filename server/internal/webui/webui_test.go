package webui

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".vite"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"src/main.tsx":{"file":"assets/main-abc123.js","css":["assets/main-abc123.css"],"isEntry":true}}`
	if err := os.WriteFile(filepath.Join(root, ".vite", "manifest.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func renderShell(t *testing.T, h *Handler, cookies []*http.Cookie, acceptLang string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	if acceptLang != "" {
		req.Header.Set("Accept-Language", acceptLang)
	}
	rec := httptest.NewRecorder()
	h.Shell(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200", rec.Code)
	}
	return rec.Body.String()
}

func TestThemeFromCookie(t *testing.T) {
	h, err := New(fixture(t))
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name   string
		cookie string
		want   string
	}{
		{"no cookie", "", `data-theme="default"`},
		{"dark", "dark", `data-theme="dark"`},
		{"midnight", "midnight", `data-theme="midnight"`},
		{"unknown falls back", "../../etc/passwd", `data-theme="default"`},
	} {
		var cookies []*http.Cookie
		if tc.cookie != "" {
			cookies = append(cookies, &http.Cookie{Name: "plmail_theme", Value: tc.cookie})
		}
		if page := renderShell(t, h, cookies, ""); !strings.Contains(page, tc.want) {
			t.Fatalf("%s: want %s in shell:\n%s", tc.name, tc.want, page)
		}
	}
}

func TestLangFromAcceptLanguage(t *testing.T) {
	h, err := New(fixture(t))
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct{ header, want string }{
		{"", `lang="en"`},
		{"de-DE,de;q=0.9", `lang="de"`},
		{"zh-CN", `lang="zh"`},
		{"ja-JP, en;q=0.5", `lang="ja"`},
		{"pt-BR", `lang="en"`},
	} {
		if page := renderShell(t, h, nil, tc.header); !strings.Contains(page, tc.want) {
			t.Fatalf("%q: want %s in shell", tc.header, tc.want)
		}
	}
}

func TestMissingManifestIsAnError(t *testing.T) {
	if _, err := New(t.TempDir()); err == nil {
		t.Fatal("want an error when the Vite manifest is missing")
	}
}

func TestManifestWithoutEntryIsAnError(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".vite"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".vite", "manifest.json"), []byte(`{"x":{"file":"assets/x.js"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := New(root); err == nil {
		t.Fatal("want an error when the manifest has no entry chunk")
	}
}

// An API path must read 404, never the HTML shell: a JSON client that mistypes a
// route cannot parse a page, and the shell would hand it one with status 200.
func TestShellDoesNotAnswerAPIPaths(t *testing.T) {
	h, err := New(fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/nope", "/api/auth/session/nope", "/api/", "/jmap/nope", "/healthz/nope"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		h.Shell(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s -> %d, want 404", path, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "<html") {
			t.Errorf("GET %s answered the shell", path)
		}
	}

	// A client-side route still gets the shell, or a hard reload of it breaks.
	rec := httptest.NewRecorder()
	h.Shell(rec, httptest.NewRequest(http.MethodGet, "/threads", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "<html") {
		t.Errorf("GET /threads -> %d, want the shell", rec.Code)
	}
}
