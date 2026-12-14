package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"testing"
)

// An icon request must not answer the shell. Every one of these paths used to
// fall through registerWebRoutes' catch-all, so a browser that asked for a
// favicon was handed a page — 200, text/html, and a broken tab. The paths here
// are the ones a browser asks for by itself plus the ones the manifest names.
func TestBrandFilesAnswerTheirOwnType(t *testing.T) {
	s := newTestServer(t)
	defer s.Close()

	for _, tc := range []struct {
		path  string
		ctype string
		magic []byte
	}{
		// The ICO container's 6-byte header starts here: reserved 0, type 1 (icon).
		{"/favicon.ico", "image/vnd.microsoft.icon", []byte{0x00, 0x00, 0x01, 0x00}},
		// An SVG starts with "<svg" once whitespace and the XML prolog are past;
		// this file has neither, so the first bytes say it.
		{"/favicon.svg", "image/svg+xml", []byte("<svg")},
		{"/apple-touch-icon.png", "image/png", []byte("\x89PNG\r\n\x1a\n")},
		{"/icons/icon-192.png", "image/png", []byte("\x89PNG\r\n\x1a\n")},
		{"/icons/icon-512.png", "image/png", []byte("\x89PNG\r\n\x1a\n")},
		{"/icons/icon-maskable-512.png", "image/png", []byte("\x89PNG\r\n\x1a\n")},
	} {
		res, body := get(t, s.URL+tc.path)
		if res.StatusCode != http.StatusOK {
			t.Errorf("GET %s -> %d, want 200", tc.path, res.StatusCode)
		}
		if got := res.Header.Get("Content-Type"); got != tc.ctype {
			t.Errorf("GET %s content type %q, want %q", tc.path, got, tc.ctype)
		}
		if !bytes.HasPrefix(body, tc.magic) {
			t.Errorf("GET %s body does not start with %q", tc.path, tc.magic)
		}
	}
}

// The manifest is JSON, says what a browser needs to install the app, and names
// icons that are really there at the size they claim. A manifest that points at
// a 404 is the failure this file exists to catch, and so is a PNG whose pixels
// do not match the size beside its name.
func TestManifestIsValidJSONNamingRealIcons(t *testing.T) {
	s := newTestServer(t)
	defer s.Close()

	res, body := get(t, s.URL+"/manifest.webmanifest")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET /manifest.webmanifest -> %d, want 200", res.StatusCode)
	}
	if got := res.Header.Get("Content-Type"); got != "application/manifest+json" {
		t.Fatalf("manifest content type %q, want application/manifest+json", got)
	}

	var m struct {
		Name       string `json:"name"`
		StartURL   string `json:"start_url"`
		Display    string `json:"display"`
		ThemeColor string `json:"theme_color"`
		Background string `json:"background_color"`
		Icons      []struct {
			Src   string `json:"src"`
			Sizes string `json:"sizes"`
			Type  string `json:"type"`
		} `json:"icons"`
	}
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("manifest is not JSON: %v\n%s", err, body)
	}
	if m.Name == "" || m.StartURL != "/" || m.Display != "standalone" {
		t.Errorf("manifest name=%q start_url=%q display=%q, want a standalone app starting at /", m.Name, m.StartURL, m.Display)
	}
	if m.ThemeColor != "#a21caf" {
		t.Errorf("theme_color %q, want #a21caf", m.ThemeColor)
	}

	var saw192, saw512 bool
	for _, icon := range m.Icons {
		if icon.Type != "image/png" {
			t.Errorf("icon %s type %q, want image/png", icon.Src, icon.Type)
			continue
		}
		iconRes, iconBody := get(t, s.URL+icon.Src)
		if iconRes.StatusCode != http.StatusOK {
			t.Errorf("icon %s -> %d, want 200", icon.Src, iconRes.StatusCode)
			continue
		}
		if got := iconRes.Header.Get("Content-Type"); got != "image/png" {
			t.Errorf("icon %s content type %q, want image/png", icon.Src, got)
		}
		if width, height := pngSize(t, icon.Src, iconBody); icon.Sizes != strconv.Itoa(width)+"x"+strconv.Itoa(height) {
			t.Errorf("icon %s declares %s but the file is %dx%d", icon.Src, icon.Sizes, width, height)
		}
		switch icon.Sizes {
		case "192x192":
			saw192 = true
		case "512x512":
			saw512 = true
		}
	}
	if !saw192 || !saw512 {
		t.Errorf("manifest icons 192x192=%v 512x512=%v, want both", saw192, saw512)
	}
}

// The shell still answers a client-side route, so the brand routes did not take
// the catch-all's place. A hard reload of /threads depends on this.
func TestClientRouteStillGetsTheShell(t *testing.T) {
	s := newTestServer(t)
	defer s.Close()

	res, body := get(t, s.URL+"/threads")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET /threads -> %d, want 200", res.StatusCode)
	}
	if got := res.Header.Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Fatalf("/threads content type %q, want the shell", got)
	}
	if !bytes.Contains(body, []byte(`id="root"`)) {
		t.Fatalf("/threads did not answer the shell:\n%s", body)
	}
}

func get(t *testing.T, url string) (*http.Response, []byte) {
	t.Helper()
	res, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	t.Cleanup(func() { res.Body.Close() })
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("read %s: %v", url, err)
	}
	return res, body
}

// pngSize reads a PNG's width and height from IHDR, the first chunk after the
// 8-byte signature: 4 bytes of length, 4 of the chunk name, then the two.
func pngSize(t *testing.T, name string, body []byte) (int, int) {
	t.Helper()
	if len(body) < 24 {
		t.Fatalf("%s is too short to be a PNG", name)
	}
	return int(binary.BigEndian.Uint32(body[16:20])), int(binary.BigEndian.Uint32(body[20:24]))
}
