package auth

import (
	"errors"
	"net/http"
)

type twoFactorStatusPayload struct {
	Enabled                bool `json:"enabled"`
	RecoveryCodesRemaining int  `json:"recoveryCodesRemaining"`
}

// checkPayload is the Test connection answer. A refused login is a 200 with the
// server's own sentence in it, because that answer is the point of the button.

func (h *Handler) beginTwoFactor(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}

	enrolment, err := h.svc.BeginTwoFactor(r.Context(), user.ID)
	if err != nil {
		h.formError(w, "begin two-factor enrolment", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"otpauthUrl": enrolment.URL,
		"qr":         enrolment.QR,
		"secret":     enrolment.Secret,
	})
}

// confirmTwoFactor turns the second factor on and answers the recovery codes. That
// answer is the only copy that exists in readable form.

func (h *Handler) confirmTwoFactor(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		Code string `json:"code"`
	}
	if !h.decode(w, r, &body) {
		return
	}

	codes, err := h.svc.ConfirmTwoFactor(r.Context(), user.ID, body.Code)
	if err != nil {
		h.formError(w, "confirm two-factor enrolment", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"recoveryCodes": codes})
}

// twoFactorStatus is what the Security screen draws on load. It never stages
// anything, so a page that asks cannot change the setting it is asking about.

func (h *Handler) twoFactorStatus(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}

	status, err := h.svc.TwoFactorStatus(r.Context(), user.ID)
	if err != nil {
		h.serverError(w, "read two-factor state", err)
		return
	}
	writeJSON(w, http.StatusOK, twoFactorStatusPayload(status))
}

// disableTwoFactor turns the second step off after a current code. It answers the
// state the server now has, so the screen draws an answer instead of assuming one.

func (h *Handler) disableTwoFactor(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		Code string `json:"code"`
	}
	if !h.decode(w, r, &body) {
		return
	}

	switch err := h.svc.DisableTwoFactor(r.Context(), user.ID, body.Code); {
	case errors.Is(err, ErrNoSecondFactor):
		writeError(w, http.StatusConflict, "Two-step sign-in is not on for this account.")
	case err != nil:
		h.formError(w, "disable two-step sign-in", err)
		return
	}
	writeJSON(w, http.StatusOK, twoFactorStatusPayload(TwoFactorStatus{Enabled: false}))
}

// changePassword is the signed-in person's own change. The new hash ends every
// cookie that was minted for the old one, this browser's included, so the route
// mints one for the hash it just wrote: the person stays signed in where they
// stand and every other session stops answering on its next request.

func (h *Handler) changePassword(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}
	if !h.decode(w, r, &body) {
		return
	}

	changed, err := h.svc.ChangePassword(r.Context(), user.ID, body.CurrentPassword, body.NewPassword)
	switch {
	case errors.Is(err, ErrWrongPassword):
		// A 400 and not a 401: the session is fine, the field is not. A 401 here
		// would tell the shell the person is signed out, and draw the login form
		// over a screen that is still signed in.
		writeError(w, http.StatusBadRequest, "That is not your current password.")
		return
	case err != nil:
		h.formError(w, "change password", err)
		return
	}

	if !h.signIn(w, r, changed) {
		return
	}
	writeJSON(w, http.StatusOK, sessionPayload{User: toUserPayload(changed)})
}

// logout clears the cookie. The cookie is the session, so there is no server
// side row to delete; a client that kept a copy still holds it until it expires,
// which is why the TTL is bounded. A reset is the one thing that reaches such a
// copy: the cookie carries a print of the password it was minted for, and the
// next request against a newer hash refuses it (see Sessions.Match).
