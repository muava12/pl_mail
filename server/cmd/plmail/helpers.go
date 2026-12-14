package main

import (
	"encoding/json"
	"net/http"
	"os"
)

// The small helpers every file in this package shares: the environment fallback, and
// the two response writers a route and the JMAP surface both answer with.

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeProblem answers with the problem document RFC 8620 asks for: a JMAP
// client parses the type and the detail, and cannot parse a text/plain body.
func writeProblem(w http.ResponseWriter, status int, typ, detail string) {
	w.Header().Set("Content-Type", "application/problem+json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"type":   typ,
		"status": status,
		"detail": detail,
	})
}
