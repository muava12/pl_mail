// The middlewares every route sits behind (issue #170). The order is the one a
// failure needs: the access log is outermost, so its line carries the status the
// recover writes; the recover sits inside it, so a panic becomes an answer
// instead of a closed socket; the security headers are set innermost, which still
// leaves them on the panic's answer.
package main

import (
	"log"
	"net/http"
	"runtime/debug"
	"time"
)

// withMiddleware is the whole chain, in the one order above.
func withMiddleware(next http.Handler) http.Handler {
	return accessLog(recoverPanic(securityHeaders(next)))
}

// securityHeaders sets the three headers a browser honours with no bundle to
// match. Content-Security-Policy is not one of them: its value has to agree with
// what Vite emits, which is a change of its own.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := w.Header()
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		header.Set("X-Frame-Options", "SAMEORIGIN")
		next.ServeHTTP(w, r)
	})
}

// recoverPanic answers a panic with the body every other route writes, instead of
// the dropped connection the stdlib leaves behind. The stack goes to the log,
// where an operator reads it; the client gets one sentence.
func recoverPanic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if recovered := recover(); recovered != nil {
				log.Printf("panic: %s %s: %v\n%s", r.Method, r.URL.Path, recovered, debug.Stack())
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "The server could not finish that. Try again."})
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// accessLog writes one line per request: method, path, status, milliseconds. The
// path, never the request URI: a query string can carry a credential, and this
// line outlives the request in the operator's ring.
func accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		recorder := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(recorder, r)
		log.Printf("%s %s %d %dms", r.Method, r.URL.Path, recorder.status, time.Since(started).Milliseconds())
	})
}

// statusRecorder keeps the code the handler wrote. The event stream asks for a
// Flusher, so the wrap forwards it rather than hiding it.
type statusRecorder struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (s *statusRecorder) WriteHeader(code int) {
	if !s.wrote {
		s.status = code
		s.wrote = true
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(body []byte) (int, error) {
	s.wrote = true
	return s.ResponseWriter.Write(body)
}

func (s *statusRecorder) Flush() {
	if flusher, ok := s.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}
