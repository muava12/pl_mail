package webui

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/muava12/pl_mail/server/internal/auth"
	"github.com/muava12/pl_mail/server/internal/rules"
	"github.com/muava12/pl_mail/server/internal/store"
	"github.com/muava12/pl_mail/server/internal/vacation"
)

// MailSettings serves the two screens #89 adds: the filters a person writes and
// the vacation responder their correspondents get.
//
// They are routes of their own rather than JMAP methods because the browser holds
// no app password: the account comes from the session cookie, never from a
// parameter, so a signed-in person can only change their own rules and their own
// account's responder.
//
// The rule rows live in the frozen schema's mail_rule table, which is what makes
// them the reference's rules and not a second kind: same conditions AST, same
// action names, evaluated by internal/rules during the import.
type MailSettings struct {
	Store    *store.Store
	Sessions *auth.Sessions
}

// Register puts the two screens' routes on the server's mux.
func (m *MailSettings) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/filters", m.readFilters)
	mux.HandleFunc("PUT /api/filters", m.writeFilter)
	mux.HandleFunc("DELETE /api/filters/{id}", m.deleteFilter)
	mux.HandleFunc("GET /api/vacation", m.readVacation)
	mux.HandleFunc("PUT /api/vacation", m.writeVacation)
}

// filterView is one rule as the screen draws it. The conditions and actions are
// passed through as the JSON the row holds, because that is what the same screen
// posts back: no translation between a stored rule and a posted one.
type filterView struct {
	ID             int32           `json:"id"`
	Name           string          `json:"name"`
	AccountID      int32           `json:"accountId"`
	Enabled        bool            `json:"enabled"`
	StopProcessing bool            `json:"stopProcessing"`
	SortOrder      int32           `json:"sortOrder"`
	Conditions     json.RawMessage `json:"conditions"`
	Actions        json.RawMessage `json:"actions"`
}

type folderView struct {
	ID   int32  `json:"id"`
	Name string `json:"name"`
	Path string `json:"path"`
}

type labelView struct {
	ID    int32  `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color"`
}

// filtersBody is one read for one screen: the rules, and the two vocabularies a
// rule is written in (the folders it can file into and the labels it can apply).
type filtersBody struct {
	Rules     []filterView `json:"rules"`
	Mailboxes []folderView `json:"mailboxes"`
	Labels    []labelView  `json:"labels"`
}

type filterRequest struct {
	ID             int32           `json:"id"`
	Name           string          `json:"name"`
	AccountID      int32           `json:"accountId"`
	Enabled        bool            `json:"enabled"`
	StopProcessing bool            `json:"stopProcessing"`
	SortOrder      int32           `json:"sortOrder"`
	Conditions     json.RawMessage `json:"conditions"`
	Actions        json.RawMessage `json:"actions"`
}

type vacationBody struct {
	Enabled    bool   `json:"enabled"`
	Subject    string `json:"subject"`
	Body       string `json:"body"`
	PeriodDays int    `json:"periodDays"`
}

func (m *MailSettings) readFilters(w http.ResponseWriter, r *http.Request) {
	sess, account, ok := m.session(r)
	if !ok {
		writeAppearanceError(w, http.StatusUnauthorized, "Sign in first.")
		return
	}

	rows, err := m.Store.Rules(r.Context(), sess.UserID)
	if err != nil {
		writeAppearanceError(w, http.StatusInternalServerError, "The server could not read your filters.")
		return
	}
	// Every list in the body is an array even when it is empty. A nil slice
	// marshals as null, and the screen maps over it: a person with no labels and
	// no folders got a blank page instead of their settings (#104).
	out := filtersBody{
		Rules:     make([]filterView, 0, len(rows)),
		Mailboxes: make([]folderView, 0),
		Labels:    make([]labelView, 0),
	}
	for _, row := range rows {
		out.Rules = append(out.Rules, filterView{
			ID: row.ID, Name: row.Name, AccountID: row.AccountID, Enabled: row.IsEnabled,
			StopProcessing: row.StopProcessing, SortOrder: row.SortOrder,
			Conditions: row.Conditions, Actions: row.Actions,
		})
	}

	if account != 0 {
		mailboxes, err := m.Store.Mailboxes(r.Context(), account)
		if err != nil {
			writeAppearanceError(w, http.StatusInternalServerError, "The server could not read your folders.")
			return
		}
		for _, box := range mailboxes {
			out.Mailboxes = append(out.Mailboxes, folderView{ID: box.ID, Name: box.Name, Path: box.Path})
		}
	}
	labels, err := m.Store.Labels(r.Context(), sess.UserID)
	if err != nil {
		writeAppearanceError(w, http.StatusInternalServerError, "The server could not read your labels.")
		return
	}
	for _, l := range labels {
		out.Labels = append(out.Labels, labelView{ID: l.ID, Name: l.Name, Color: l.Color})
	}
	writeJSONBody(w, http.StatusOK, out)
}

func (m *MailSettings) writeFilter(w http.ResponseWriter, r *http.Request) {
	sess, _, ok := m.session(r)
	if !ok {
		writeAppearanceError(w, http.StatusUnauthorized, "Sign in first.")
		return
	}

	var body filterRequest
	if err := decodeJSON(w, r, &body, 64<<10); err != nil {
		writeAppearanceError(w, http.StatusBadRequest, err.Error())
		return
	}

	row := store.MailRule{
		ID: body.ID, UserID: sess.UserID, AccountID: body.AccountID, Name: strings.TrimSpace(body.Name),
		Conditions: body.Conditions, Actions: body.Actions, IsEnabled: body.Enabled,
		SortOrder: body.SortOrder, StopProcessing: body.StopProcessing,
	}
	if len(row.Conditions) == 0 {
		row.Conditions = json.RawMessage(`{}`)
	}
	if len(row.Actions) == 0 {
		row.Actions = json.RawMessage(`[]`)
	}
	if err := rules.Validate(r.Context(), m.Store, sess.UserID, row); err != nil {
		writeAppearanceError(w, http.StatusBadRequest, err.Error())
		return
	}

	if row.ID == 0 {
		created, err := m.Store.CreateRule(r.Context(), sess.UserID, row)
		if err != nil {
			writeAppearanceError(w, http.StatusInternalServerError, "The server could not save this filter.")
			return
		}
		row = created
	} else if err := m.Store.UpdateRule(r.Context(), sess.UserID, row); err != nil {
		if errors.Is(err, store.ErrNoRule) {
			writeAppearanceError(w, http.StatusNotFound, "That filter is gone.")
			return
		}
		writeAppearanceError(w, http.StatusInternalServerError, "The server could not save this filter.")
		return
	}

	writeJSONBody(w, http.StatusOK, filterView{
		ID: row.ID, Name: row.Name, AccountID: row.AccountID, Enabled: row.IsEnabled,
		StopProcessing: row.StopProcessing, SortOrder: row.SortOrder,
		Conditions: row.Conditions, Actions: row.Actions,
	})
}

func (m *MailSettings) deleteFilter(w http.ResponseWriter, r *http.Request) {
	sess, _, ok := m.session(r)
	if !ok {
		writeAppearanceError(w, http.StatusUnauthorized, "Sign in first.")
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 32)
	if err != nil {
		writeAppearanceError(w, http.StatusBadRequest, "That is not a filter.")
		return
	}
	if err := m.Store.DeleteRule(r.Context(), sess.UserID, int32(id)); err != nil {
		if errors.Is(err, store.ErrNoRule) {
			writeAppearanceError(w, http.StatusNotFound, "That filter is gone.")
			return
		}
		writeAppearanceError(w, http.StatusInternalServerError, "The server could not delete this filter.")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (m *MailSettings) readVacation(w http.ResponseWriter, r *http.Request) {
	sess, account, ok := m.session(r)
	if !ok {
		writeAppearanceError(w, http.StatusUnauthorized, "Sign in first.")
		return
	}
	if account == 0 {
		writeAppearanceError(w, http.StatusServiceUnavailable, "This account has no mailbox yet.")
		return
	}
	settings, err := m.Store.VacationSettingsOf(r.Context(), sess.UserID, account)
	if err != nil {
		if errors.Is(err, store.ErrNoAccountSetting) {
			writeAppearanceError(w, http.StatusUnauthorized, "Sign in first.")
			return
		}
		writeAppearanceError(w, http.StatusInternalServerError, "The server could not read the responder.")
		return
	}
	writeJSONBody(w, http.StatusOK, vacationBody{
		Enabled: settings.Enabled, Subject: settings.Subject, Body: settings.Body,
		PeriodDays: settings.PeriodDays,
	})
}

func (m *MailSettings) writeVacation(w http.ResponseWriter, r *http.Request) {
	sess, account, ok := m.session(r)
	if !ok {
		writeAppearanceError(w, http.StatusUnauthorized, "Sign in first.")
		return
	}
	if account == 0 {
		writeAppearanceError(w, http.StatusServiceUnavailable, "This account has no mailbox yet.")
		return
	}
	var body vacationBody
	if err := decodeJSON(w, r, &body, 32<<10); err != nil {
		writeAppearanceError(w, http.StatusBadRequest, err.Error())
		return
	}
	settings := store.VacationSettings{
		Enabled: body.Enabled, Subject: strings.TrimSpace(body.Subject),
		Body: body.Body, PeriodDays: body.PeriodDays,
	}.Normalise()
	if err := vacation.Validate(settings); err != nil {
		writeAppearanceError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := m.Store.SaveVacationSettings(r.Context(), sess.UserID, account, settings); err != nil {
		if errors.Is(err, store.ErrNoAccountSetting) {
			writeAppearanceError(w, http.StatusUnauthorized, "Sign in first.")
			return
		}
		writeAppearanceError(w, http.StatusInternalServerError, "The server could not save the responder.")
		return
	}
	writeJSONBody(w, http.StatusOK, vacationBody{
		Enabled: settings.Enabled, Subject: settings.Subject, Body: settings.Body,
		PeriodDays: settings.PeriodDays,
	})
}

// session resolves the cookie and the account both screens write to: the one the
// request names in `?account=N`, or the primary one when it names none (#218).
//
// A named account this person does not own is false, never the primary: a filter
// built against another account's folders would file mail into a mailbox its
// author cannot see, and the vocabulary the screen offers would be somebody
// else's.
func (m *MailSettings) session(r *http.Request) (auth.Session, int32, bool) {
	sess, ok := sessionOf(m.Store, m.Sessions, r)
	if !ok {
		return auth.Session{}, 0, false
	}
	named := strings.TrimSpace(r.URL.Query().Get("account"))
	if named != "" {
		id, err := strconv.ParseInt(named, 10, 32)
		if err != nil || id <= 0 {
			return auth.Session{}, 0, false
		}
		if _, err := m.Store.AccountOfUser(r.Context(), sess.UserID, int32(id)); err != nil {
			return auth.Session{}, 0, false
		}
		return sess, int32(id), true
	}
	account, err := m.Store.PrimaryAccount(r.Context(), sess.UserID)
	if err != nil && !errors.Is(err, store.ErrNoAccountSetting) {
		return auth.Session{}, 0, false
	}
	return sess, account, true
}

// writeJSONBody answers a screen's read or write. Same headers as the appearance
// route, so the shell's fetch treats both the same way.
func writeJSONBody(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// decodeJSON reads a bounded JSON body. Every screen's write goes through it, so
// the size a client may post is one number and not one per handler.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any, limit int64) error {
	if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		return errors.New("Send application/json.")
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		return errors.New("That request is too large.")
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return fmt.Errorf("That request is not JSON this server reads.")
	}
	return nil
}
