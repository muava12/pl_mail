package auth

import (
	"errors"
	"net/http"
	"strconv"
	"time"
)

type appPasswordPayload struct {
	ID         int32      `json:"id"`
	Name       string     `json:"name"`
	Hint       string     `json:"hint"`
	CreatedAt  time.Time  `json:"createdAt"`
	LastUsedAt *time.Time `json:"lastUsedAt"`
	RevokedAt  *time.Time `json:"revokedAt"`
}

// accountServerPayload is one side of an account as the screen reads it. It never
// carries the password: hasPassword is what the field masks.

func (h *Handler) listAppPasswords(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	tokens, err := h.svc.AppPasswords(r.Context(), user.ID)
	if err != nil {
		h.serverError(w, "list app passwords", err)
		return
	}
	out := make([]appPasswordPayload, 0, len(tokens))
	for _, t := range tokens {
		out = append(out, appPasswordPayload(t))
	}
	writeJSON(w, http.StatusOK, map[string]any{"appPasswords": out})
}

// mintAppPassword answers with the secret exactly once. Nothing stores it, so the
// response is the only copy a person ever gets.

func (h *Handler) mintAppPassword(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if !h.decode(w, r, &body) {
		return
	}

	token, secret, err := h.svc.MintAppPassword(r.Context(), user.ID, body.Name)
	if err != nil {
		h.serverError(w, "mint app password", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"appPassword": appPasswordPayload(token),
		"secret":      secret,
	})
}

// revokeAppPassword ends one credential. A second revoke is a 404: the screen
// shows revoked rows, and revoking one again is not a state change.

func (h *Handler) revokeAppPassword(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 32)
	if err != nil {
		writeError(w, http.StatusBadRequest, "That is not an app password id.")
		return
	}

	switch err := h.svc.RevokeAppPassword(r.Context(), user.ID, int32(id)); {
	case errors.Is(err, ErrNoSuchToken):
		writeError(w, http.StatusNotFound, "No such app password, or already revoked.")
	case err != nil:
		h.serverError(w, "revoke app password", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// listAccounts is Settings → Accounts. Every account the signed-in person owns,
// primary first, with each server's host, port and username and whether a password
// is stored. No route answers a password.
