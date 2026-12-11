package contacts

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// carddavServer is a CardDAV book in one process: a PROPFIND that lists a nested
// collection and two cards, and a GET per card. No external CardDAV server is
// configured for this repository, so the book the importer reads is this one.
func carddavServer(t *testing.T, user, password string) *httptest.Server {
	t.Helper()

	cards := map[string]string{
		"/dav/ada.vcf":   fixture(t, "ada.vcf"),
		"/dav/grace.vcf": fixture(t, "grace.vcf"),
	}

	const listing = `<?xml version="1.0" encoding="utf-8"?>
<d:multistatus xmlns:d="DAV:">
  <d:response>
    <d:href>/dav/</d:href>
    <d:propstat><d:prop>
      <d:resourcetype><d:collection/></d:resourcetype>
    </d:prop></d:propstat>
  </d:response>
  <d:response>
    <d:href>/dav/ada.vcf</d:href>
    <d:propstat><d:prop>
      <d:getetag>"etag-ada-1"</d:getetag>
      <d:resourcetype/>
    </d:prop></d:propstat>
  </d:response>
  <d:response>
    <d:href>/dav/grace.vcf</d:href>
    <d:propstat><d:prop>
      <d:getetag>"etag-grace-1"</d:getetag>
      <d:resourcetype/>
    </d:prop></d:propstat>
  </d:response>
</d:multistatus>`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Basic ") {
			w.Header().Set("WWW-Authenticate", `Basic realm="contacts"`)
			http.Error(w, "auth required", http.StatusUnauthorized)
			return
		}
		if u, p, ok := r.BasicAuth(); !ok || u != user || p != password {
			http.Error(w, "auth required", http.StatusUnauthorized)
			return
		}

		switch {
		case r.Method == "PROPFIND":
			if depth := r.Header.Get("Depth"); depth != "1" {
				t.Errorf("PROPFIND Depth = %q, want 1", depth)
			}
			w.Header().Set("Content-Type", `application/xml; charset="utf-8"`)
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = w.Write([]byte(listing))
		case r.Method == "GET":
			body, ok := cards[r.URL.Path]
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "text/vcard")
			_, _ = w.Write([]byte(body))
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

// One read of the book must return both cards, with the href and the etag the
// server gave, and it must not treat the collection itself as a card.
func TestCardDAVBook(t *testing.T) {
	server := carddavServer(t, "ada", "engine")

	client := &Client{
		BookURL:  server.URL + "/dav/",
		Username: "ada",
		Password: "engine",
	}
	resources, err := client.Book(context.Background())
	if err != nil {
		t.Fatalf("book: %v", err)
	}
	if len(resources) != 2 {
		t.Fatalf("resources = %d, want 2", len(resources))
	}

	byName := map[string]Resource{}
	for _, r := range resources {
		if r.Href == "" || r.Href == server.URL+"/dav/" {
			t.Fatalf("href %q: the collection must not be listed as a card", r.Href)
		}
		card, err := ParseCard(r.Raw)
		if err != nil {
			t.Fatalf("parse %s: %v", r.Href, err)
		}
		byName[card.DisplayName] = r
	}
	if _, ok := byName["Ada Lovelace"]; !ok {
		t.Errorf("ada.vcf was not read; got %v", keys(byName))
	}
	if got := byName["Grace Hopper"]; got.ETag != "etag-grace-1" {
		t.Errorf("etag = %q, want etag-grace-1", got.ETag)
	}
	if !strings.HasSuffix(byName["Ada Lovelace"].Href, "/dav/ada.vcf") {
		t.Errorf("href = %q, want the absolute card url", byName["Ada Lovelace"].Href)
	}
}

// A wrong password is the ordinary failure of a real book, and it must say so
// rather than answer an empty book: an empty answer would look like a book with
// no contacts and the importer would report success.
func TestCardDAVBadPassword(t *testing.T) {
	server := carddavServer(t, "ada", "engine")

	client := &Client{BookURL: server.URL + "/dav/", Username: "ada", Password: "wrong"}
	if _, err := client.List(context.Background()); err == nil {
		t.Fatal("List succeeded with a wrong password")
	}
}

// Every request goes to a card address the caller named. A URL that is not http
// or https is refused before a request exists, so a book url cannot read a local
// file through the importer.
func TestCardDAVRefusesOtherSchemes(t *testing.T) {
	client := &Client{BookURL: "file:///etc/passwd"}
	if _, err := client.List(context.Background()); err == nil {
		t.Fatal("List accepted a file url")
	}
}

func keys(m map[string]Resource) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
