// Command plmail is the Go server for the plMail port.
//
// This is the P00 scaffold: it answers /healthz, the JMAP session discovery
// routes, the React shell and the built assets. It serves no JMAP methods yet
// and does not touch Postgres yet; both arrive in P01 to P03.
package main

import (
	"encoding/base64"
	"encoding/json"
	"flag"
	"log"
	"net/http"
	"os"
	"strings"

	"github.com/muava12/pl_mail/server/internal/webui"
)

func main() {
	addr := flag.String("addr", envOr("PLMAIL_ADDR", ":8099"), "listen address")
	webroot := flag.String("webroot", envOr("PLMAIL_WEBROOT", "web/dist"), "directory holding the built React bundle")
	flag.Parse()

	ui, err := webui.New(*webroot)
	if err != nil {
		log.Fatalf("web ui: %v", err)
	}

	log.Printf("plmail listening on %s (web root %s)", *addr, *webroot)
	if err := http.ListenAndServe(*addr, newMux(ui)); err != nil {
		log.Fatalf("listen: %v", err)
	}
}

func newMux(ui *webui.Handler) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", handleHealthz)
	mux.HandleFunc("GET /.well-known/jmap", handleSession)
	mux.HandleFunc("GET /jmap/session", handleSession)
	mux.Handle("GET /assets/", http.StripPrefix("/assets/", ui.Assets()))
	mux.HandleFunc("GET /", ui.Shell)
	return mux
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func handleHealthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("ok"))
}

// jmapSession is the subset of RFC 8620 section 2 that a client reads to find
// the API. Accounts and capabilities stay minimal until P03 fills them.
type jmapSession struct {
	Capabilities    map[string]any    `json:"capabilities"`
	Accounts        map[string]any    `json:"accounts"`
	PrimaryAccounts map[string]string `json:"primaryAccounts"`
	Username        string            `json:"username"`
	APIURL          string            `json:"apiUrl"`
	DownloadURL     string            `json:"downloadUrl"`
	UploadURL       string            `json:"uploadUrl"`
	EventSourceURL  string            `json:"eventSourceUrl"`
	State           string            `json:"state"`
}

func handleSession(w http.ResponseWriter, r *http.Request) {
	if !hasAppPassword(r) {
		w.Header().Set("WWW-Authenticate", `Basic realm="plMail JMAP"`)
		writeProblem(w, http.StatusUnauthorized, "urn:ietf:params:jmap:error:unauthorized", "Invalid or revoked app password.")
		return
	}
	session := jmapSession{
		Capabilities: map[string]any{
			"urn:ietf:params:jmap:core": map[string]any{
				"maxSizeUpload":      50_000_000,
				"maxSizeRequest":     262_144,
				"maxConcurrentCalls": 20,
				"maxRequestSize":     1_048_576,
				"maxUploadSize":      50_000_000,
			},
		},
		Accounts:        map[string]any{},
		PrimaryAccounts: map[string]string{},
		Username:        "scaffold",
		APIURL:          "/jmap/api",
		DownloadURL:     "/jmap/download/{accountId}/{blobId}/{name}?accept={type}",
		UploadURL:       "/jmap/upload/{accountId}/",
		EventSourceURL:  "/jmap/eventsource/?types={types}&closeafter={closeafter}&ping={ping}",
		State:           "0",
	}
	writeJSON(w, http.StatusOK, session)
}

// hasAppPassword accepts a Bearer token or a Basic credential whose password
// starts with plmail_, the shape of an app password. P03 verifies it against
// the SHA-256 digest stored per user.
func hasAppPassword(r *http.Request) bool {
	auth := r.Header.Get("Authorization")
	if strings.HasPrefix(auth, "Bearer ") {
		return strings.HasPrefix(strings.TrimPrefix(auth, "Bearer "), "plmail_")
	}
	if strings.HasPrefix(auth, "Basic ") {
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(auth, "Basic "))
		if err != nil {
			return false
		}
		_, password, found := strings.Cut(string(decoded), ":")
		return found && strings.HasPrefix(password, "plmail_")
	}
	return false
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeProblem(w http.ResponseWriter, status int, typ, detail string) {
	w.Header().Set("Content-Type", "application/problem+json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"type":   typ,
		"status": status,
		"detail": detail,
	})
}
