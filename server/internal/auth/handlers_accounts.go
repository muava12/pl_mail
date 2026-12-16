package auth

import (
	"errors"
	"log"
	"net/http"
	"strconv"
)

type accountServerPayload struct {
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Encryption  string `json:"encryption"`
	Username    string `json:"username"`
	HasPassword bool   `json:"hasPassword"`
}

// accountPayload is one row of the list. `primary` says which account the rest of
// the app reads as the person's own.

type accountPayload struct {
	ID          int32                `json:"id"`
	Label       string               `json:"label"`
	Nickname    string               `json:"nickname,omitempty"`
	Email       string               `json:"email"`
	Primary     bool                 `json:"primary"`
	SortOrder   int                  `json:"sortOrder"`
	AuthType    string               `json:"authType"`
	OAuthName   string               `json:"oauthProvider,omitempty"`
	Protocol    string               `json:"protocol"`
	ColorIndex  int                  `json:"colorIndex"`
	CustomColor string               `json:"customColor,omitempty"`
	Interval    int                  `json:"syncIntervalMinutes"`
	Services    accountFlagsPayload  `json:"services"`
	IMAP        accountServerPayload `json:"imap"`
	SMTP        accountServerPayload `json:"smtp"`
}

// accountFlagsPayload is what the account is switched on for, in the words the
// row's services menu and its status dot read.

type accountFlagsPayload struct {
	Receive  bool `json:"receive"`
	Send     bool `json:"send"`
	Calendar bool `json:"calendar"`
	Contacts bool `json:"contacts"`
	Tasks    bool `json:"tasks"`
}

func toAccountPayload(a AccountSettings) accountPayload {
	return accountPayload{
		ID: a.ID, Label: a.Label, Nickname: a.Nickname, Email: a.Email, Primary: a.IsPrimary,
		SortOrder: a.SortOrder, AuthType: a.AuthType, OAuthName: a.OAuthName, Protocol: a.Protocol,
		ColorIndex: a.ColorIndex, CustomColor: a.CustomColor, Interval: a.Interval,
		Services: accountFlagsPayload{
			Receive: a.Flags.Receive, Send: a.Flags.Send, Calendar: a.Flags.Calendar,
			Contacts: a.Flags.Contacts, Tasks: a.Flags.Tasks,
		},
		IMAP: accountServerPayload(a.IMAP),
		SMTP: accountServerPayload(a.SMTP),
	}
}

// twoFactorStatusPayload is Settings → Security's answer: whether the second step
// is on, and how many recovery codes the account can still use.

type checkPayload struct {
	IMAP checkOutcomePayload `json:"imap"`
	SMTP checkOutcomePayload `json:"smtp"`
}

type checkOutcomePayload struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

func (h *Handler) listAccounts(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	accounts, err := h.svc.Accounts(r.Context(), user.ID)
	if err != nil {
		h.serverError(w, "list accounts", err)
		return
	}
	out := make([]accountPayload, 0, len(accounts))
	for _, a := range accounts {
		out = append(out, toAccountPayload(a))
	}
	writeJSON(w, http.StatusOK, map[string]any{"accounts": out})
}

// accountForm is the add, the edit and the check body. It carries no stored
// secret: an empty password means "keep the one already sealed", and the screen
// only ever sends what a person typed.

type accountForm struct {
	Label    string `json:"label"`
	Email    string `json:"email"`
	IMAPHost string `json:"imapHost"`
	IMAPPort int    `json:"imapPort"`
	// The transport each half asks for: "ssl", "starttls" or "none". Blank is the
	// default for the port, which is what a form saved before this field sent.
	IMAPEncryption string `json:"imapEncryption"`
	IMAPUser       string `json:"imapUsername"`
	IMAPPass       string `json:"imapPassword"`
	SMTPHost       string `json:"smtpHost"`
	SMTPPort       int    `json:"smtpPort"`
	SMTPEncryption string `json:"smtpEncryption"`
	SMTPUser       string `json:"smtpUsername"`
	SMTPPass       string `json:"smtpPassword"`
}

// input maps the form onto the service's own type.

func (f accountForm) input() AccountInput {
	return AccountInput{
		Label: f.Label, Email: f.Email,
		IMAPHost: f.IMAPHost, IMAPPort: f.IMAPPort, IMAPEncryption: f.IMAPEncryption,
		IMAPUser: f.IMAPUser, IMAPPass: f.IMAPPass,
		SMTPHost: f.SMTPHost, SMTPPort: f.SMTPPort, SMTPEncryption: f.SMTPEncryption,
		SMTPUser: f.SMTPUser, SMTPPass: f.SMTPPass,
	}
}

// accountInput reads the add and the edit form.

func (h *Handler) accountInput(w http.ResponseWriter, r *http.Request) (AccountInput, bool) {
	var body accountForm
	if !h.decode(w, r, &body) {
		return AccountInput{}, false
	}
	return body.input(), true
}

// createAccount adds one, then starts the import: a new host is the moment it can
// fetch, and the account being added is the row about to fill (#218). The call
// starts every account, and each one's run is joined rather than started twice,
// so the account that already had one is not imported again.

func (h *Handler) createAccount(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	in, ok := h.accountInput(w, r)
	if !ok {
		return
	}

	account, err := h.svc.CreateAccount(r.Context(), user.ID, in)
	if err != nil {
		h.accountError(w, "create account", err)
		return
	}
	h.startImport(r, user.ID)
	writeJSON(w, http.StatusOK, map[string]any{"account": toAccountPayload(account)})
}

// updateAccount saves the form onto one account this person owns, and starts the
// import the way the IMAP settings save did (#83). A host or a password that just
// changed is the reason the next page is worth fetching, whichever account it is
// (#218): the runs are joined, so the other accounts keep the one they had.

func (h *Handler) updateAccount(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	id, ok := h.accountID(w, r)
	if !ok {
		return
	}
	in, ok := h.accountInput(w, r)
	if !ok {
		return
	}

	account, err := h.svc.UpdateAccount(r.Context(), user.ID, id, in)
	if err != nil {
		h.accountError(w, "update account", err)
		return
	}
	h.startImport(r, user.ID)
	writeJSON(w, http.StatusOK, map[string]any{"account": toAccountPayload(account)})
}

// deleteAccount removes one. The screen asks for confirmation before it calls
// this; the server refuses the last account whatever the screen said.

func (h *Handler) deleteAccount(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	id, ok := h.accountID(w, r)
	if !ok {
		return
	}

	switch err := h.svc.DeleteAccount(r.Context(), user.ID, id); {
	case errors.Is(err, ErrLastAccount):
		writeError(w, http.StatusConflict, "This is your only account. Add another before removing this one.")
	case errors.Is(err, ErrNoSuchAccount):
		writeError(w, http.StatusNotFound, "No such account.")
	case err != nil:
		h.serverError(w, "remove account", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// checkAccount is the Test connection button: it proves the IMAP login and the
// SMTP login against the servers that were typed, before anything is saved. The
// id lets an edit borrow the passwords already stored behind the masked fields.

func (h *Handler) checkAccount(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		accountForm
		// ID names the account an edit is testing, so the check can borrow the
		// passwords already stored behind the masked fields. Zero means a new one.
		ID int32 `json:"id"`
	}
	if !h.decode(w, r, &body) {
		return
	}

	result, err := h.svc.CheckAccount(r.Context(), user.ID, body.ID, body.input())
	if err != nil {
		h.accountError(w, "check account", err)
		return
	}
	writeJSON(w, http.StatusOK, checkPayload{
		IMAP: checkOutcomePayload(result.IMAP),
		SMTP: checkOutcomePayload(result.SMTP),
	})
}

// reorderAccounts is the list's drag, and the two buttons that do the same thing
// from a keyboard (#206). The body is the accounts in the order they now read;
// nothing else about them changes.

func (h *Handler) reorderAccounts(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		IDs []int32 `json:"ids"`
	}
	if !h.decode(w, r, &body) {
		return
	}
	if err := h.svc.ReorderAccounts(r.Context(), user.ID, body.IDs); err != nil {
		h.accountError(w, "reorder accounts", err)
		return
	}
	h.listAccounts(w, r)
}

// setPrimaryAccount makes one account the one new mail is sent from (#206). The
// badge follows this flag and never the position in the list, which is the bug the
// reference's own comment describes: dragging a row used to change the From
// address.

func (h *Handler) setPrimaryAccount(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	id, ok := h.accountID(w, r)
	if !ok {
		return
	}
	account, err := h.svc.SetPrimaryAccount(r.Context(), user.ID, id)
	if err != nil {
		h.accountError(w, "set the primary account", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"account": toAccountPayload(account)})
}

// accountPreferencesForm is the row menus' body (#206): the colour menu, the
// interval menu, the services menu, or several at once. Every field is a pointer,
// so a menu that was not used is a field that was not sent.

type accountPreferencesForm struct {
	ColorIndex  *int    `json:"colorIndex"`
	CustomColor *string `json:"customColor"`
	Interval    *int    `json:"syncIntervalMinutes"`
	Services    *struct {
		Receive  bool `json:"receive"`
		Send     bool `json:"send"`
		Calendar bool `json:"calendar"`
		Contacts bool `json:"contacts"`
		Tasks    bool `json:"tasks"`
	} `json:"services"`
}

// saveAccountPreferences writes the row menus. It answers the account as it now
// reads, so the row repaints from one answer rather than from what it hoped.

func (h *Handler) saveAccountPreferences(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	id, ok := h.accountID(w, r)
	if !ok {
		return
	}
	var body accountPreferencesForm
	if !h.decode(w, r, &body) {
		return
	}
	in := AccountPreferences{ColorIndex: body.ColorIndex, CustomColor: body.CustomColor, Interval: body.Interval}
	if body.Services != nil {
		in.Flags = &AccountFlags{
			Receive: body.Services.Receive, Send: body.Services.Send, Calendar: body.Services.Calendar,
			Contacts: body.Services.Contacts, Tasks: body.Services.Tasks,
		}
	}
	account, err := h.svc.SavePreferences(r.Context(), user.ID, id, in)
	if err != nil {
		h.accountError(w, "save the account's preferences", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"account": toAccountPayload(account)})
}

// aliasPayload is one row of the Aliases subpage.

type aliasPayload struct {
	ID        int32  `json:"id"`
	AccountID int32  `json:"accountId"`
	Address   string `json:"address"`
	Name      string `json:"name,omitempty"`
	Status    string `json:"status"`
}

// listAliases is the Aliases subpage under Mail accounts (#206): every address the
// person's accounts answer as. The reference's page also adds, enables and removes
// them; this server has the read, so the page lists and says what it cannot do yet.

func (h *Handler) listAliases(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	aliases, err := h.svc.Aliases(r.Context(), user.ID)
	if err != nil {
		h.serverError(w, "list the aliases", err)
		return
	}
	out := make([]aliasPayload, 0, len(aliases))
	for _, alias := range aliases {
		out = append(out, aliasPayload{
			ID: alias.ID, AccountID: alias.AccountID, Address: alias.Address,
			Name: alias.Name, Status: alias.Status,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"aliases": out})
}

// accountID reads the {id} of an account route. The path value is a number or the
// route is not one this server answers.

func (h *Handler) accountID(w http.ResponseWriter, r *http.Request) (int32, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 32)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "That is not an account id.")
		return 0, false
	}
	return int32(id), true
}

// accountError maps the sentences the account methods answer with onto statuses.

func (h *Handler) accountError(w http.ResponseWriter, what string, err error) {
	switch {
	case errors.Is(err, ErrNoSuchAccount):
		writeError(w, http.StatusNotFound, "No such account.")
	case errors.Is(err, ErrLastAccount):
		writeError(w, http.StatusConflict, "This is your only account. Add another before removing this one.")
	default:
		var bad *BadInput
		if errors.As(err, &bad) {
			writeError(w, http.StatusBadRequest, bad.Message)
			return
		}
		h.serverError(w, what, err)
	}
}

// startImport asks the server to fill the mailbox, the way setup does. A mail
// server that is down is a retry button, not a failed save.

func (h *Handler) startImport(r *http.Request, userID int32) {
	if h.Import == nil {
		return
	}
	if err := h.Import(r.Context(), userID); err != nil {
		log.Printf("auth: start the import after saving an account for user %d: %v", userID, err)
	}
}

// --- helpers ---

// session reads the cookie and loads the user it names. A cookie for a user that
// no longer exists is no session: the address may have been removed since. A
// cookie minted for a password that has since been replaced is no session either,
// which is what ends every browser session at a reset.
