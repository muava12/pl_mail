package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"

	"github.com/muava12/pl_mail/server/internal/auth"
	"github.com/muava12/pl_mail/server/internal/store"
)

// The sidebar's account list: the two routes the browser needs to draw one row per
// account and to remember which rows are open (#246).
//
// This is the reference's ACCOUNTS section, whose partial is
// templates/_partials/_account_list.html.twig. Two things in it are not the mail
// routes' business: which accounts the person has (they read account rows, never
// mail), and which of them are expanded (a preference on the person's own row, not
// on the account). Both live here, so GET /api/mail/list keeps answering only the
// account it was asked for.
//
// What the row draws comes from the account row itself: the reference's label is
// the nickname when there is one and the address otherwise, and the identity dot
// reads colorIndex — never sortOrder, because reordering accounts must not
// re-colour them (the partial says why at length). mailEnabled is the account's
// receive switch, which is the flag the reference dims the dot for.

// sidebarStore is the two reads and the one write these routes make. An interface
// rather than *store.Store so the rules below — which account may be named, what a
// refused write answers — are proved without a database (sidebar_view_test.go).
type sidebarStore interface {
	SettingsAccounts(ctx context.Context, userID int32) ([]store.AccountSettings, error)
	SettingsAccount(ctx context.Context, userID, id int32) (store.AccountSettings, error)
	ExpandedSidebarAccounts(ctx context.Context, userID int32) ([]int32, error)
	SetSidebarAccountExpanded(ctx context.Context, userID, accountID int32, expanded bool) error
}

// sidebarAccount is one row of the list: what the name, the dot and the chevron
// read. The label is answered beside the address rather than resolved here, so the
// browser decides what to draw when an account has no name of its own (the same
// fallback the settings list makes).
type sidebarAccount struct {
	ID          int32  `json:"id"`
	Label       string `json:"label"`
	Address     string `json:"address"`
	Primary     bool   `json:"primary"`
	ColorIndex  int    `json:"colorIndex"`
	CustomColor string `json:"customColor,omitempty"`
	MailEnabled bool   `json:"mailEnabled"`
	Expanded    bool   `json:"expanded"`
}

// handleSidebarAccounts answers GET /api/mail/sidebar/accounts: every account this
// person owns, in the order the settings list puts them (primary first, then
// sort_order), each with the expanded flag the sidebar renders instead of applying
// after the first paint.
func handleSidebarAccounts(st sidebarStore, user auth.User) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		accounts, err := st.SettingsAccounts(r.Context(), user.ID)
		if err != nil {
			log.Printf("sidebar: list accounts of user %d: %v", user.ID, err)
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "The accounts could not be read."})
			return
		}
		expanded, err := st.ExpandedSidebarAccounts(r.Context(), user.ID)
		if err != nil {
			// The rows are still worth drawing: an unreadable preference is every
			// account closed, not an empty sidebar.
			log.Printf("sidebar: expanded accounts of user %d: %v", user.ID, err)
			expanded = nil
		}
		open := make(map[int32]bool, len(expanded))
		for _, id := range expanded {
			open[id] = true
		}

		out := make([]sidebarAccount, 0, len(accounts))
		for _, account := range accounts {
			out = append(out, sidebarAccount{
				ID:          account.ID,
				Label:       account.Label,
				Address:     account.Email,
				Primary:     account.IsPrimary,
				ColorIndex:  account.ColorIndex,
				CustomColor: account.CustomColor,
				MailEnabled: account.Flags.Receive,
				Expanded:    open[account.ID],
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{"accounts": out})
	}
}

// sidebarExpandedBody is the one write these routes accept:
// `{account: N, expanded: true|false}`. The reference also takes `{all: bool}` for
// the section heading's Open all, which the port's sidebar does not have yet; an
// unknown field is ignored, as it is there.
type sidebarExpandedBody struct {
	Account  *int32 `json:"account"`
	Expanded *bool  `json:"expanded"`
}

// handleSidebarAccountExpanded answers POST /api/mail/sidebar/account-expanded. A
// missing `expanded` opens the account, which is the shape the reference still
// accepts from a page loaded before the change; a missing `account` is refused,
// because the reference reads it as "close them all" and this route has no such
// button behind it.
//
// An account belonging to somebody else is 404, not a quiet 200: the reference
// ignores it, and this port's rule for a foreign account id is the one ADR 0005
// states for every view route, so a bug that names the wrong account is visible
// instead of silent.
func handleSidebarAccountExpanded(st sidebarStore, user auth.User) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body sidebarExpandedBody
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "The request could not be read."})
			return
		}
		if body.Account == nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "account is required."})
			return
		}
		expanded := true
		if body.Expanded != nil {
			expanded = *body.Expanded
		}

		if _, err := st.SettingsAccount(r.Context(), user.ID, *body.Account); err != nil {
			if errors.Is(err, store.ErrNoSuchAccount) {
				writeJSON(w, http.StatusNotFound, map[string]string{"error": "No such account."})
				return
			}
			log.Printf("sidebar: read account %d of user %d: %v", *body.Account, user.ID, err)
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "The account could not be read."})
			return
		}
		if err := st.SetSidebarAccountExpanded(r.Context(), user.ID, *body.Account, expanded); err != nil {
			log.Printf("sidebar: store expanded account %d of user %d: %v", *body.Account, user.ID, err)
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "The sidebar could not be saved."})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "account": *body.Account, "expanded": expanded})
	}
}
