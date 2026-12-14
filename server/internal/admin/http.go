package admin

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"

	"github.com/muava12/pl_mail/server/internal/auth"
	"github.com/muava12/pl_mail/server/internal/selftest"
)

// LogLines is how many ring lines one answer carries. The ring keeps more than it
// serves, so a page refresh does not change what the top of the list means.
const LogLines = 100

// Handler serves the operator routes. Every one of them demands a session whose
// user carries RoleAdmin; there is no route here that answers a password or an
// app password, because those belong to the mail API and not to the machine.
type Handler struct {
	// Source is where the role and the queue are read.
	Source Source
	// Sessions opens the browser cookie. The nil case answers 401 to everything,
	// which is the safe default for a route that watches the whole instance.
	Sessions *auth.Sessions
	// Logs is the ring the server's logger writes into.
	Logs *Ring
	// Push counts the connected push clients.
	Push *Push
	// SelfTest answers the self test's rows. main wires it to selftest.Run with
	// the running server's own probes; nil answers 503, because a report nobody
	// measured is worse than no screen at all.
	SelfTest func(ctx context.Context) selftest.Report
}

// Register puts the operator routes on the server's mux. They sit under /api/ so
// the shell's catch-all never answers them with HTML.
func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/admin/queue", h.guarded(h.readQueue))
	mux.HandleFunc("GET /api/admin/logs", h.guarded(h.readLogs))
	mux.HandleFunc("GET /api/admin/push", h.guarded(h.readPush))
	mux.HandleFunc("GET /api/admin/selftest", h.guarded(h.runSelfTest))
}

// guarded is the one place the admin question is asked, so no route can forget
// it. The two refusals are distinct on purpose: 401 means sign in, 403 means the
// session is real and this person is not an operator.
func (h *Handler) guarded(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := h.admit(w, r); !ok {
			return
		}
		next(w, r)
	}
}

func (h *Handler) admit(w http.ResponseWriter, r *http.Request) (int32, bool) {
	if h.Sessions == nil || h.Source == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "This server has no operator view."})
		return 0, false
	}
	cookie, err := r.Cookie(auth.CookieName)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Sign in first."})
		return 0, false
	}
	sess, err := h.Sessions.Open(cookie.Value)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Sign in first."})
		return 0, false
	}

	operator, hash, err := h.Source.UserCredential(r.Context(), sess.UserID)
	if errors.Is(err, ErrNoUser) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Sign in first."})
		return 0, false
	}
	if err != nil {
		log.Printf("admin: role check: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "The server could not read the roles."})
		return 0, false
	}
	// A real cookie minted for a password that has since been replaced is no
	// session, and says so before the role is judged.
	if !h.Sessions.Match(sess, hash) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Sign in first."})
		return 0, false
	}
	if !operator {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "This screen is for the server's operator."})
		return 0, false
	}
	return sess.UserID, true
}

func (h *Handler) readQueue(w http.ResponseWriter, r *http.Request) {
	queue, err := h.Source.LoadQueue(r.Context(), RecentLimit)
	if err != nil {
		log.Printf("admin: queue view: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "The server could not read the queue."})
		return
	}
	writeJSON(w, http.StatusOK, queue)
}

func (h *Handler) readLogs(w http.ResponseWriter, r *http.Request) {
	capacity, lines := 0, []string{}
	if h.Logs != nil {
		capacity, lines = h.Logs.Capacity(), h.Logs.Recent(LogLines)
	}
	writeJSON(w, http.StatusOK, map[string]any{"capacity": capacity, "lines": lines})
}

func (h *Handler) readPush(w http.ResponseWriter, r *http.Request) {
	open := 0
	if h.Push != nil {
		open = h.Push.Open()
	}
	writeJSON(w, http.StatusOK, map[string]any{"open": open})
}

// runSelfTest answers every health row in one document, so the screen draws one
// moment rather than five answers from five moments.
func (h *Handler) runSelfTest(w http.ResponseWriter, r *http.Request) {
	if h.SelfTest == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "This server has no self test."})
		return
	}
	writeJSON(w, http.StatusOK, h.SelfTest(r.Context()))
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
