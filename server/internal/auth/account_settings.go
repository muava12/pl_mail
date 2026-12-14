// Settings → Accounts (#93).
//
// One person, one mail account was the shape every route assumed, and the only
// thing a screen could change was that account's IMAP host (#83). A self test that
// needs a second mailbox, another provider or a clean removal had no way in. This
// file is the list, the add, the edit, the removal, and the connection test that
// runs before a save.
//
// Two rules run through it. A password is sealed with server/internal/enc and is
// never a field of anything this file answers: HasPassword is what a screen masks
// with. And an empty password on the form keeps the sealed one already stored, so
// editing a host does not forget the secret.
package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	stdSync "sync"
	"time"

	"github.com/muava12/pl_mail/server/internal/enc"
	"github.com/muava12/pl_mail/server/internal/imap"
	"github.com/muava12/pl_mail/server/internal/smtp"
	"github.com/muava12/pl_mail/server/internal/store"
)

// ErrNoSuchAccount means the id names no account this person owns.
var ErrNoSuchAccount = errors.New("no such account")

// ErrLastAccount means the removal would leave the person with no mail account at
// all: every view route, the importer and the calendar read one.
var ErrLastAccount = errors.New("the last account cannot be removed")

// The ports a field left at zero becomes: the ones an IMAP and a submission
// server answer on.
const (
	DefaultIMAPPort = 993
	DefaultSMTPPort = 587
)

// checkTimeout bounds one login attempt. A host that blackholes the packet would
// otherwise hold the button for as long as the request is allowed to live.
const checkTimeout = 20 * time.Second

// AccountServer is one side of an account as the list reads it. The password is
// not a field, on purpose: no route can open it. Encryption is how that half's
// socket is opened: the screen offers it, the importer and the queue dial it.
type AccountServer struct {
	Host        string
	Port        int
	Encryption  string
	Username    string
	HasPassword bool
}

// AccountSettings is one row of the settings list: what the screen shows and what
// the edit form starts from (#206). The list is more than a name and a host: the
// row draws a status dot from the service flags, a badge from the sign-in type, its
// own order, its colour, and the interval it is checked at.
type AccountSettings struct {
	ID          int32
	Label       string
	Nickname    string
	Email       string
	IsPrimary   bool
	SortOrder   int
	AuthType    string
	OAuthName   string
	Protocol    string
	ColorIndex  int
	CustomColor string
	Interval    int
	Flags       AccountFlags
	IMAP        AccountServer
	SMTP        AccountServer
}

// AccountFlags is what an account is switched on for. The list's status dot is on
// while any of them is, and the services menu writes them one at a time.
type AccountFlags struct {
	Receive  bool
	Send     bool
	Calendar bool
	Contacts bool
	Tasks    bool
}

// AnyOn is whether the account does anything at all.
func (f AccountFlags) AnyOn() bool {
	return f.Receive || f.Send || f.Calendar || f.Contacts || f.Tasks
}

// AccountInput is the add form and the edit form. An empty password keeps the
// sealed one already stored.
//
// The outgoing password falls back to the incoming one, because a provider that
// wants no separate submission password is the common case and the form must not
// ask for the same secret twice. The fallback is written into smtp_password on a
// save, so what the Test connection button proved is what the queue will use.
type AccountInput struct {
	Label          string
	Email          string
	Protocol       string
	IMAPHost       string
	IMAPPort       int
	IMAPEncryption string
	IMAPUser       string
	IMAPPass       string
	SMTPHost       string
	SMTPPort       int
	SMTPEncryption string
	SMTPUser       string
	SMTPPass       string
	Flags          AccountFlags
	// FlagsSet says the form carried the switches. A body that predates them — a
	// caller inside this package, a client written before #206 — is read with the
	// column's own defaults instead of as "every service switched off".
	FlagsSet bool
	// Labels is where labels live: "local" for plMail only, "keywords" for the
	// server too. GmailFrom is the account a Gmail address is also collected by,
	// zero when it is nobody's. Both are kept in the row's settings bag, as the
	// reference keeps them.
	Labels    string
	GmailFrom int32
}

// CheckOutcome is one server's answer: whether the login worked, and the server's
// own sentence when it did not.
type CheckOutcome struct {
	OK    bool
	Error string
}

// CheckResult is what the Test connection button shows. Both halves run, because
// a screen that stops at the first failure hides the second problem behind the
// first one.
type CheckResult struct {
	IMAP CheckOutcome
	SMTP CheckOutcome
}

// accountOf maps a store row onto the settings row. A port that was never stored
// is the port the screen offers, not zero.
func accountOf(row store.AccountSettings) AccountSettings {
	out := AccountSettings{
		ID:          row.ID,
		Label:       row.Label,
		Nickname:    row.Nickname,
		Email:       row.Email,
		IsPrimary:   row.IsPrimary,
		SortOrder:   row.SortOrder,
		AuthType:    row.AuthType,
		OAuthName:   row.OAuthName,
		Protocol:    row.Protocol,
		ColorIndex:  row.ColorIndex,
		CustomColor: row.CustomColor,
		Interval:    row.Interval,
		Flags: AccountFlags{
			Receive: row.Flags.Receive, Send: row.Flags.Send, Calendar: row.Flags.Calendar,
			Contacts: row.Flags.Contacts, Tasks: row.Flags.Tasks,
		},
		IMAP: AccountServer{
			Host: row.IMAP.Host, Port: row.IMAP.Port, Encryption: encryptionOr(row.IMAP.Encryption, EncryptionSSL),
			Username: row.IMAP.Username, HasPassword: row.IMAP.HasPassword,
		},
		SMTP: AccountServer{
			Host: row.SMTP.Host, Port: row.SMTP.Port, Encryption: encryptionOr(row.SMTP.Encryption, EncryptionStartTLS),
			Username: row.SMTP.Username, HasPassword: row.SMTP.HasPassword,
		},
	}
	if out.IMAP.Port == 0 {
		out.IMAP.Port = DefaultIMAPPort
	}
	if out.SMTP.Port == 0 {
		out.SMTP.Port = DefaultSMTPPort
	}
	return out
}

// Accounts lists every mail account this person owns, the primary one first.
func (s *Service) Accounts(ctx context.Context, userID int32) ([]AccountSettings, error) {
	rows, err := s.src.SettingsAccounts(ctx, userID)
	if err != nil {
		return nil, err
	}

	out := make([]AccountSettings, 0, len(rows))
	for _, row := range rows {
		out = append(out, accountOf(row))
	}
	return out, nil
}

// Account reads one account this person owns. An id belonging to somebody else is
// ErrNoSuchAccount, never a row.
func (s *Service) Account(ctx context.Context, userID, id int32) (AccountSettings, error) {
	row, err := s.src.SettingsAccount(ctx, userID, id)
	if errors.Is(err, store.ErrNoSuchAccount) {
		return AccountSettings{}, ErrNoSuchAccount
	}
	if err != nil {
		return AccountSettings{}, err
	}
	return accountOf(row), nil
}

// clean trims the form and refuses what cannot work, with a sentence a person
// reads. It runs before anything is sealed or dialled, so a half-filled form
// never reaches a server.
func (in *AccountInput) clean() error {
	in.Label = strings.TrimSpace(in.Label)
	in.Email = strings.TrimSpace(in.Email)
	in.IMAPHost = strings.TrimSpace(in.IMAPHost)
	in.IMAPUser = strings.TrimSpace(in.IMAPUser)
	in.SMTPHost = strings.TrimSpace(in.SMTPHost)
	in.SMTPUser = strings.TrimSpace(in.SMTPUser)

	if !in.FlagsSet {
		in.Flags = AccountFlags{Receive: true, Send: true, Calendar: true, Contacts: true, Tasks: false}
	}

	// Which half is required follows its switch (#628): an account kept only to
	// send has no incoming server to name, and one that only receives has none
	// going out.
	switch {
	case in.Email == "" || !strings.Contains(in.Email, "@"):
		return &BadInput{"Enter the email address of the account, for example you@example.com."}
	case in.Flags.Receive && in.IMAPHost == "":
		return &BadInput{"Enter the address of the incoming mail server, for example mail.example.com."}
	case in.Flags.Receive && in.IMAPUser == "":
		return &BadInput{"Enter the username the incoming mail server knows you by."}
	case in.Flags.Send && in.SMTPHost == "":
		return &BadInput{"Enter the address of the outgoing mail server, for example mail.example.com."}
	case !in.Flags.Receive && !in.Flags.Send:
		return &BadInput{"Switch on receiving, sending, or both. An account that does neither has nothing to check."}
	}

	// This server reads mail over IMAP. POP3 and JMAP are on the reference's form
	// because it speaks all three; here the two are named and refused, rather than
	// saved into a column the importer would then stop on.
	switch in.Protocol {
	case "", "imap":
		in.Protocol = "imap"
	case "pop3", "jmap":
		return &BadInput{"This server reads incoming mail over IMAP only. POP3 and JMAP accounts are not supported yet."}
	default:
		return &BadInput{"The incoming protocol must be IMAP. POP3 and JMAP accounts are not supported yet."}
	}

	// Where labels live: plMail's own store, or the server's keywords too. https://
	switch in.Labels {
	case "":
		in.Labels = "local"
	case "local", "keywords":
	default:
		return &BadInput{"The labels choice must be \"Only in plMail\" or \"On the server too\"."}
	}

	switch {
	case in.IMAPPort == 0:
		in.IMAPPort = DefaultIMAPPort
	case in.IMAPPort < 1 || in.IMAPPort > 65535:
		return &BadInput{"The incoming port must be a number between 1 and 65535."}
	}
	switch {
	case in.SMTPPort == 0:
		in.SMTPPort = DefaultSMTPPort
	case in.SMTPPort < 1 || in.SMTPPort > 65535:
		return &BadInput{"The outgoing port must be a number between 1 and 65535."}
	}

	mode, err := encryptionMode(in.IMAPEncryption, EncryptionSSL, incomingTLSRefusal)
	if err != nil {
		return err
	}
	in.IMAPEncryption = mode

	mode, err = encryptionMode(in.SMTPEncryption, submissionEncryption(in.SMTPPort), outgoingTLSRefusal)
	if err != nil {
		return err
	}
	in.SMTPEncryption = mode

	if in.Label == "" {
		in.Label = in.Email
	}
	// The column is varchar(255), so a label cut here is better than a save that
	// fails on a word nobody would have read to the end anyway.
	if len(in.Label) > 255 {
		in.Label = in.Label[:255]
	}
	return nil
}

// sealPasswords answers the two values the write stores: the incoming secret the
// person typed, and the outgoing one, which falls back to it.
func sealPasswords(in AccountInput) (sealedIMAP, sealedSMTP string, err error) {
	if in.IMAPPass != "" {
		if sealedIMAP, err = sealAccountPassword(in.IMAPPass); err != nil {
			return "", "", err
		}
	}
	switch {
	case in.SMTPPass != "":
		sealedSMTP, err = sealAccountPassword(in.SMTPPass)
	case in.IMAPPass != "":
		sealedSMTP, err = sealAccountPassword(in.IMAPPass)
	}
	if err != nil {
		return "", "", err
	}
	return sealedIMAP, sealedSMTP, nil
}

// CreateAccount adds one account. The first account a person makes is their
// primary one, which is what the view routes and the importer read.
func (s *Service) CreateAccount(ctx context.Context, userID int32, in AccountInput) (AccountSettings, error) {
	if err := in.clean(); err != nil {
		return AccountSettings{}, err
	}
	sealedIMAP, sealedSMTP, err := sealPasswords(in)
	if err != nil {
		return AccountSettings{}, err
	}

	id, err := s.src.InsertAccount(ctx, userID, accountWrite(in, sealedIMAP, sealedSMTP))
	if err != nil {
		return AccountSettings{}, err
	}
	return s.Account(ctx, userID, id)
}

// accountWrite is the form as the store writes it: the values a save stores, with
// the sealing already done and the submission's TLS mode settled from its port.
func accountWrite(in AccountInput, sealedIMAP, sealedSMTP string) store.AccountWrite {
	return store.AccountWrite{
		Label:              in.Label,
		Email:              in.Email,
		Username:           in.IMAPUser,
		SealedPassword:     sealedIMAP,
		IMAPHost:           in.IMAPHost,
		IMAPPort:           in.IMAPPort,
		IMAPEncryption:     in.IMAPEncryption,
		SMTPHost:           in.SMTPHost,
		SMTPPort:           in.SMTPPort,
		SMTPEncryption:     in.SMTPEncryption,
		SMTPUsername:       in.SMTPUser,
		SealedSMTPPassword: sealedSMTP,
		Protocol:           in.Protocol,
		Flags: store.AccountFlags{
			Receive: in.Flags.Receive, Send: in.Flags.Send, Calendar: in.Flags.Calendar,
			Contacts: in.Flags.Contacts, Tasks: in.Flags.Tasks,
		},
		Settings: settingsBag(in),
	}
}

// settingsBag is what the row's settings column holds beyond the columns: where
// labels live, and which account a Gmail address is also collected by. It is the
// bag the reference keeps them in, so an account written by either app reads the
// same.
func settingsBag(in AccountInput) string {
	bag := map[string]any{"labelsAsKeywords": in.Labels == "keywords"}
	if in.GmailFrom != 0 {
		bag["gmailCollectedBy"] = in.GmailFrom
	}
	encoded, err := json.Marshal(bag)
	if err != nil {
		// A map of a bool and an int cannot fail to encode; an empty bag is the
		// same answer the column's default gives.
		return "{}"
	}
	return string(encoded)
}

// UpdateAccount writes the form onto one account this person owns. A password left
// empty keeps the sealed one already there, which is how the masked field says
// "unchanged".
func (s *Service) UpdateAccount(ctx context.Context, userID, id int32, in AccountInput) (AccountSettings, error) {
	if err := in.clean(); err != nil {
		return AccountSettings{}, err
	}
	sealedIMAP, sealedSMTP, err := sealPasswords(in)
	if err != nil {
		return AccountSettings{}, err
	}

	updated, err := s.src.UpdateAccount(ctx, userID, id, accountWrite(in, sealedIMAP, sealedSMTP))
	if err != nil {
		return AccountSettings{}, err
	}
	if !updated {
		return AccountSettings{}, ErrNoSuchAccount
	}
	return s.Account(ctx, userID, id)
}

// DeleteAccount removes one account and everything hung off it, which the frozen
// schema cascades. The last account is refused: a person with none has no mailbox
// to show and no address to send from.
//
// A removed primary account promotes the oldest remaining one, so the routes that
// read "the primary account" keep answering a row.
func (s *Service) DeleteAccount(ctx context.Context, userID, id int32) error {
	err := s.src.DeleteAccount(ctx, userID, id)
	switch {
	case errors.Is(err, store.ErrNoSuchAccount):
		return ErrNoSuchAccount
	case errors.Is(err, store.ErrLastAccount):
		return ErrLastAccount
	}
	return err
}

// effectivePasswords answers the two secrets a check dials with: what was typed,
// or the sealed one already stored for this account, opened here and returned to
// nobody but the dial.
func (s *Service) effectivePasswords(ctx context.Context, userID, accountID int32, in AccountInput) (string, string, error) {
	var storedIMAP, storedSMTP *string
	if accountID != 0 {
		var err error
		storedIMAP, storedSMTP, err = s.src.AccountSecrets(ctx, userID, accountID)
		if errors.Is(err, store.ErrNoSuchAccount) {
			return "", "", ErrNoSuchAccount
		}
		if err != nil {
			return "", "", err
		}
	}

	stored := func(sealed *string) (string, error) {
		if sealed == nil || *sealed == "" {
			return "", nil
		}
		return enc.Open(*sealed)
	}

	imapPass := in.IMAPPass
	if imapPass == "" {
		var err error
		if imapPass, err = stored(storedIMAP); err != nil {
			return "", "", fmt.Errorf("open the stored incoming password: %w", err)
		}
	}

	smtpPass := in.SMTPPass
	if smtpPass == "" {
		smtpPass = in.IMAPPass
	}
	if smtpPass == "" {
		var err error
		if smtpPass, err = stored(storedSMTP); err != nil {
			return "", "", fmt.Errorf("open the stored outgoing password: %w", err)
		}
	}
	// The same fallback a save makes, so a check on an account saved before this
	// screen existed still dials with the credential the queue would use.
	if smtpPass == "" {
		smtpPass = imapPass
	}
	return imapPass, smtpPass, nil
}

// CheckAccount proves both logins against the real servers, before anything is
// saved. An account id lets the check borrow the passwords already stored for an
// edit where the masked fields were left empty.
//
// It answers 200 with the two outcomes rather than an error status: a refused
// login is the answer this route exists to carry, not a failure of the route.
func (s *Service) CheckAccount(ctx context.Context, userID, accountID int32, in AccountInput) (CheckResult, error) {
	if err := in.clean(); err != nil {
		return CheckResult{}, err
	}
	imapPass, smtpPass, err := s.effectivePasswords(ctx, userID, accountID, in)
	if err != nil {
		return CheckResult{}, err
	}

	imapUser := in.IMAPUser
	smtpUser := in.SMTPUser
	if smtpUser == "" {
		smtpUser = imapUser
	}

	var (
		out  CheckResult
		wg   stdSync.WaitGroup
		addr = net.JoinHostPort(in.IMAPHost, strconv.Itoa(in.IMAPPort))
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		// A login attempt has its own deadline: a host that never answers must
		// not hold the button longer than a person would wait.
		dialCtx, cancel := context.WithTimeout(ctx, checkTimeout)
		defer cancel()
		err := s.imapLogin(dialCtx, addr, imapUser, imapPass, in.imapEncryption())
		out.IMAP = CheckOutcome{OK: err == nil}
		if err != nil {
			out.IMAP.Error = err.Error()
		}
	}()
	go func() {
		defer wg.Done()
		dialCtx, cancel := context.WithTimeout(ctx, checkTimeout)
		defer cancel()
		err := s.smtpLogin(dialCtx, smtp.Config{
			Host: in.SMTPHost, Port: in.SMTPPort, Username: smtpUser, Password: smtpPass,
			Encryption: in.SMTPEncryption,
		})
		out.SMTP = CheckOutcome{OK: err == nil}
		if err != nil {
			out.SMTP.Error = err.Error()
		}
	}()
	wg.Wait()
	return out, nil
}

// imapLogin is the incoming half of a check. A nil field means the real transport,
// so a test can answer without a mail server.
func (s *Service) imapLogin(ctx context.Context, addr, username, password string, enc imap.Encryption) error {
	if s.imapCheck != nil {
		return s.imapCheck(ctx, addr, username, password, enc)
	}
	// The dial is bounded already; the library's own dial has no context, so the
	// deadline is honoured by answering when it has passed.
	done := make(chan error, 1)
	go func() { done <- imap.Verify(addr, username, password, enc) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return fmt.Errorf("dial %s: %w", addr, ctx.Err())
	}
}

// smtpLogin is the outgoing half.
func (s *Service) smtpLogin(ctx context.Context, cfg smtp.Config) error {
	if s.smtpCheck != nil {
		return s.smtpCheck(ctx, cfg)
	}
	return smtp.Client{}.Verify(ctx, cfg)
}

// submissionEncryption is the TLS mode that goes with a submission port. 465 is
// implicit TLS; every other submission port upgrades with STARTTLS. It is the
// default the form leaves alone, not the only value it can store: the screen asks,
// and the queue, the importer and the connection test all dial what was saved.
func submissionEncryption(port int) string {
	if port == 465 {
		return EncryptionSSL
	}
	return EncryptionStartTLS
}

// The three transport modes the accounts screen offers. One spelling runs from the
// preset table through the form, the column and the socket.
const (
	EncryptionSSL      = "ssl"
	EncryptionStartTLS = "starttls"
	EncryptionNone     = "none"
)

// encryptionOr is what a stored row means. An empty or unrecognised column is the
// mode that side has always dialled, which is what every row written before the
// screen asked for one carries.
func encryptionOr(stored, fallback string) string {
	switch mode := strings.ToLower(strings.TrimSpace(stored)); mode {
	case EncryptionSSL, EncryptionStartTLS, EncryptionNone:
		return mode
	}
	return fallback
}

// The two refusals a TLS mode gets. They are whole sentences because the screen
// prints them under the field character for character (`web/src/settings/accounts.ts`
// carries the same two, and `accounts.test.mjs` fails when they part company).
const (
	incomingTLSRefusal = "The incoming TLS mode must be SSL/TLS, STARTTLS or None."
	outgoingTLSRefusal = "The outgoing TLS mode must be SSL/TLS, STARTTLS or None."
)

// encryptionMode reads one half's mode off the form. Blank is that half's default
// for the port; anything else must be one of the three, and the refusal is the
// sentence that half's field shows.
func encryptionMode(value, fallback, refusal string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "":
		return fallback, nil
	case EncryptionSSL, "tls", "implicit":
		return EncryptionSSL, nil
	case EncryptionStartTLS:
		return EncryptionStartTLS, nil
	case EncryptionNone, "plain", "insecure":
		return EncryptionNone, nil
	}
	return "", &BadInput{refusal}
}

// imapEncryption is this form's incoming mode as the transport reads it.
func (in AccountInput) imapEncryption() imap.Encryption {
	return imap.EncryptionOf(in.IMAPEncryption)
}

// --- the row's menus and the list's order (#206) ---

// AccountPreferences is what the row's menus write. A nil field is a menu that was
// not used, so the colour menu never resets the interval and the services menu
// never resets the colour.
type AccountPreferences struct {
	ColorIndex  *int
	CustomColor *string
	Interval    *int
	Flags       *AccountFlags
}

// Alias is one address on the Aliases subpage: another address that lands in this
// account, and the state the provider reports for it.
type Alias struct {
	ID        int32
	AccountID int32
	Address   string
	Name      string
	Status    string
}

// ReorderAccounts writes the order the list was dragged into. An id that is not
// this person's is skipped by the statement, so a stale list cannot move somebody
// else's account.
func (s *Service) ReorderAccounts(ctx context.Context, userID int32, ids []int32) error {
	if len(ids) == 0 {
		return &BadInput{"Send the accounts in the order you want them."}
	}
	return s.src.ReorderAccounts(ctx, userID, ids)
}

// SetPrimaryAccount makes one account the one new mail is sent from. The screen
// offers it on a row that can send, and the server keeps exactly one flag set.
func (s *Service) SetPrimaryAccount(ctx context.Context, userID, id int32) (AccountSettings, error) {
	account, err := s.Account(ctx, userID, id)
	if errors.Is(err, ErrNoSuchAccount) {
		return AccountSettings{}, ErrNoSuchAccount
	}
	if err != nil {
		return AccountSettings{}, err
	}
	if !account.Flags.Send {
		return AccountSettings{}, &BadInput{"Sending is switched off for this account, so it cannot be the one new mail is sent from. Switch sending on first."}
	}
	switch err := s.src.SetPrimaryAccount(ctx, userID, id); {
	case errors.Is(err, store.ErrNoSuchAccount):
		return AccountSettings{}, ErrNoSuchAccount
	case err != nil:
		return AccountSettings{}, err
	}
	return s.Account(ctx, userID, id)
}

// SavePreferences writes the row's menus and answers the account as it now reads.
func (s *Service) SavePreferences(ctx context.Context, userID, id int32, in AccountPreferences) (AccountSettings, error) {
	if in.ColorIndex != nil && (*in.ColorIndex < 0 || *in.ColorIndex > 7) {
		return AccountSettings{}, &BadInput{"That is not a colour number."}
	}
	if in.Interval != nil {
		switch *in.Interval {
		case 1, 2, 5, 10, 15, 30, 60:
		default:
			return AccountSettings{}, &BadInput{"The check interval must be one of 1, 2, 5, 10, 15, 30 or 60 minutes."}
		}
	}
	updated, err := s.src.SaveAccountPreferences(ctx, userID, id, store.AccountPreferences{
		ColorIndex:  in.ColorIndex,
		CustomColor: in.CustomColor,
		Interval:    in.Interval,
		Flags:       storeFlags(in.Flags),
	})
	if err != nil {
		return AccountSettings{}, err
	}
	if !updated {
		return AccountSettings{}, ErrNoSuchAccount
	}
	return s.Account(ctx, userID, id)
}

// storeFlags maps the form's flags onto the store's, nil for nil.
func storeFlags(flags *AccountFlags) *store.AccountFlags {
	if flags == nil {
		return nil
	}
	return &store.AccountFlags{
		Receive: flags.Receive, Send: flags.Send, Calendar: flags.Calendar,
		Contacts: flags.Contacts, Tasks: flags.Tasks,
	}
}

// Aliases lists every address the person's accounts answer as.
func (s *Service) Aliases(ctx context.Context, userID int32) ([]Alias, error) {
	rows, err := s.src.SettingsAliases(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]Alias, 0, len(rows))
	for _, row := range rows {
		out = append(out, Alias{ID: row.ID, AccountID: row.AccountID, Address: row.Address, Name: row.Name, Status: row.Status})
	}
	return out, nil
}
