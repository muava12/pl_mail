package attach

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// The JMAP library accepts an app password three ways; the attachment routes have
// to accept the same three, or a client that can call Email/get cannot fetch the
// image that body refers to.
func TestCredentialsAcceptsEveryShapeTheJMAPSurfaceDoes(t *testing.T) {
	for _, tc := range []struct {
		name     string
		build    func(r *http.Request)
		wantUser string
		wantTok  string
	}{
		{
			name: "bearer with a username",
			build: func(r *http.Request) {
				r.Header.Set("Authorization", "Bearer me@plmail.test:secret")
			},
			wantUser: "me@plmail.test", wantTok: "secret",
		},
		{
			name:     "bearer with a bare token",
			build:    func(r *http.Request) { r.Header.Set("Authorization", "Bearer secret") },
			wantTok:  "secret",
			wantUser: "",
		},
		{
			name:     "basic auth",
			build:    func(r *http.Request) { r.SetBasicAuth("me@plmail.test", "secret") },
			wantUser: "me@plmail.test", wantTok: "secret",
		},
		{
			name:     "access_token query parameter",
			build:    func(r *http.Request) { r.URL.RawQuery = "access_token=me%40plmail.test%3Asecret" },
			wantUser: "me@plmail.test", wantTok: "secret",
		},
		{
			name:  "no credential at all",
			build: func(r *http.Request) {},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/jmap/download/1/p1/logo.png", nil)
			tc.build(r)
			user, token := credentials(r)
			if user != tc.wantUser || token != tc.wantTok {
				t.Fatalf("credentials = (%q, %q), want (%q, %q)", user, token, tc.wantUser, tc.wantTok)
			}
		})
	}
}

// A part is served with the type the sender declared, never sniffed by the
// browser, and the sender's filename is quoted into the header rather than pasted.
func TestWriteBytesNamesTheTypeAndQuotesTheFilename(t *testing.T) {
	rec := httptest.NewRecorder()
	writeBytes(rec, "image/png", `we"ird name.png`, "attachment", []byte("\x89PNG"))

	if got := rec.Header().Get("Content-Type"); got != "image/png" {
		t.Fatalf("Content-Type = %q, want image/png", got)
	}
	if got := rec.Header().Get("Content-Length"); got != "4" {
		t.Fatalf("Content-Length = %q, want 4", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if got := rec.Header().Get("Content-Disposition"); got == "" || got[:10] != "attachment" {
		t.Fatalf("Content-Disposition = %q, want an attachment", got)
	}
	if got := rec.Body.String(); got != "\x89PNG" {
		t.Fatalf("body = %q, want the bytes unchanged", got)
	}
}

func TestWriteBytesFallsBackToOctetStream(t *testing.T) {
	rec := httptest.NewRecorder()
	writeBytes(rec, "", "", "inline", nil)
	if got := rec.Header().Get("Content-Type"); got != "application/octet-stream" {
		t.Fatalf("Content-Type = %q, want application/octet-stream", got)
	}
	if got := rec.Header().Get("Content-Disposition"); got != "" {
		t.Fatalf("Content-Disposition = %q, want none without a filename", got)
	}
}
