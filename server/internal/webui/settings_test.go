package webui

// Every settings address of the tree answers 200 with the app shell (#123).
//
// The tree itself lives in the bundle (web/src/settings/sections.ts), so this
// test reads that file rather than keeping a second copy: a page added to the
// tree is a page the server must answer, and a page the server stops answering is
// a dead entry in the navigation. What the page then says — a real screen or the
// "Coming soon" page with its sentence and its tracker link — is checked where
// that text lives, in web/src/settings/sections.test.mjs.
//
// The failure this guards against is real and cheap to make: adding /settings to
// the list of paths Shell() refuses (the API paths it must not answer with HTML)
// would turn every entry of the tree into a 404 on a hard reload.

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// settingsSlugs reads the slugs out of the settings tree in the bundle.
func settingsSlugs(t *testing.T) []string {
	t.Helper()

	path := filepath.Join("..", "..", "..", "web", "src", "settings", "sections.ts")
	source, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the settings tree %s: %v", path, err)
	}

	slugs := make([]string, 0, 32)
	for _, m := range regexp.MustCompile(`slug: '([a-z-]+)'`).FindAllStringSubmatch(string(source), -1) {
		if !slices.Contains(slugs, m[1]) {
			slugs = append(slugs, m[1])
		}
	}

	if len(slugs) < 29 {
		t.Fatalf("found %d slugs in %s, want the whole tree (the PHP app has 29 pages): %v", len(slugs), path, slugs)
	}

	return slugs
}

func TestEverySettingsPageAnswersTheShell(t *testing.T) {
	h, err := New(fixture(t))
	if err != nil {
		t.Fatal(err)
	}

	paths := []string{"/settings", "/settings/"}
	for _, slug := range settingsSlugs(t) {
		paths = append(paths, "/settings/"+slug)
	}

	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.Shell(rec, httptest.NewRequest(http.MethodGet, path, nil))

			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s answered %d, want 200", path, rec.Code)
			}
			if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/html") {
				t.Fatalf("GET %s answered %q, want the HTML shell", path, got)
			}
			// The entry chunk is what draws the page, and the marker of a
			// placeholder with it: a shell without it is a blank page.
			if !strings.Contains(rec.Body.String(), "assets/main-abc123.js") {
				t.Fatalf("GET %s answered a shell with no entry chunk", path)
			}
		})
	}
}

// The old addresses stay good. /settings/imap was the IMAP screen before the
// accounts screen took it over (#83), and it is answered by the same shell that
// sends the browser on to the accounts page.
func TestOldSettingsAddressesStillAnswer(t *testing.T) {
	h, err := New(fixture(t))
	if err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{"/settings/imap", "/settings/accounts/"} {
		rec := httptest.NewRecorder()
		h.Shell(rec, httptest.NewRequest(http.MethodGet, path, nil))

		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s answered %d, want 200", path, rec.Code)
		}
	}
}
