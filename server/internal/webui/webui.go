// Package webui serves the React shell and its hashed assets.
//
// The shell is rendered by Go, not by the bundle: <html> carries data-theme and
// lang so the first paint is already the right colour. The reference paints
// appearance into the HTML the same way (templates/_layout/app.html.twig:27-33)
// and React must not take that job over, or navigation flashes the default theme.
package webui

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

//go:embed shell.html.tmpl
var shellFS embed.FS

// Themes that the server is allowed to paint. P06 replaces this list with the 39
// theme cases generated from one source of truth.
var themes = map[string]bool{"default": true, "dark": true, "midnight": true}

var langs = map[string]bool{"en": true, "de": true, "fr": true, "zh": true, "ja": true}

// Handler knows how to render the shell and where the built assets live.
type Handler struct {
	tmpl   *template.Template
	entry  string
	css    []string
	assets http.Handler
}

type shellData struct {
	Theme string
	Lang  string
	Entry string
	CSS   []string
}

type manifestEntry struct {
	File    string   `json:"file"`
	CSS     []string `json:"css"`
	IsEntry bool     `json:"isEntry"`
}

// New reads the Vite manifest from webroot and returns a handler serving the
// shell and the hashed assets. A missing manifest is an error at startup, not a
// broken page later.
func New(webroot string) (*Handler, error) {
	tmpl, err := template.ParseFS(shellFS, "shell.html.tmpl")
	if err != nil {
		return nil, fmt.Errorf("parse shell template: %w", err)
	}

	entry, css, err := readManifest(filepath.Join(webroot, ".vite", "manifest.json"))
	if err != nil {
		return nil, err
	}

	return &Handler{
		tmpl:   tmpl,
		entry:  entry,
		css:    css,
		assets: http.FileServer(http.Dir(filepath.Join(webroot, "assets"))),
	}, nil
}

func readManifest(path string) (entry string, css []string, err error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", nil, fmt.Errorf("read vite manifest %s (run `npm run build` in web/): %w", path, err)
	}
	var m map[string]manifestEntry
	if err := json.Unmarshal(raw, &m); err != nil {
		return "", nil, fmt.Errorf("parse vite manifest: %w", err)
	}
	if e, ok := m["src/main.tsx"]; ok && e.File != "" {
		return e.File, e.CSS, nil
	}
	// Fallback: the single entry, whatever it is called.
	for _, e := range m {
		if e.IsEntry && e.File != "" {
			return e.File, e.CSS, nil
		}
	}
	return "", nil, errors.New("vite manifest has no entry chunk (set build.manifest = true)")
}

// Assets serves /assets/* from the built bundle.
func (h *Handler) Assets() http.Handler { return h.assets }

// Shell renders index.html for any unmatched GET, so client-side routes such as
// /threads work on a hard reload.
func (h *Handler) Shell(w http.ResponseWriter, r *http.Request) {
	// API paths must not fall through to HTML: a client that mistypes a JSON
	// route reads 404, not a page it cannot parse.
	if strings.HasPrefix(r.URL.Path, "/healthz") || strings.HasPrefix(r.URL.Path, "/jmap") ||
		strings.HasPrefix(r.URL.Path, "/.well-known") || strings.HasPrefix(r.URL.Path, "/api/") {
		http.NotFound(w, r)
		return
	}
	data := shellData{
		Theme: themeFrom(r),
		Lang:  langFrom(r),
		Entry: h.entry,
		CSS:   h.css,
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := h.tmpl.Execute(w, data); err != nil {
		http.Error(w, "render shell", http.StatusInternalServerError)
	}
}

func themeFrom(r *http.Request) string {
	if c, err := r.Cookie("plmail_theme"); err == nil && themes[c.Value] {
		return c.Value
	}
	return "default"
}

func langFrom(r *http.Request) string {
	for _, part := range strings.Split(r.Header.Get("Accept-Language"), ",") {
		tag := strings.ToLower(strings.TrimSpace(strings.SplitN(part, ";", 2)[0]))
		if i := strings.IndexAny(tag, "-_"); i > 0 {
			tag = tag[:i]
		}
		if langs[tag] {
			return tag
		}
	}
	return "en"
}
