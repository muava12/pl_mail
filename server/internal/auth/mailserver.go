// The IMAP settings of an existing account.
//
// Setup writes the host, port, username and sealed password once, and refuses a
// second call. An account created before #77 therefore holds none of them, and
// nothing could ever write them: the inbox stayed empty for good. This file is the
// read and the save those accounts needed (#83).
//
// The password follows the same rule setup follows. It is sealed with
// server/internal/enc and written to the account row; nothing here reads it back,
// and no sentence this package logs carries it.
package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// ErrNoMailAccount means the signed-in person owns no mail account, so there is
// no IMAP side to show and none to save.
var ErrNoMailAccount = errors.New("no mail account for this user")

// DefaultIMAPPort is what a port left at zero becomes: the port an IMAP server
// with TLS answers on.
const DefaultIMAPPort = 993

// MailServer is one account's IMAP side as the settings screen reads it. The
// password is not a field, on purpose: HasPassword says whether one is stored,
// and no route can open it.
type MailServer struct {
	Host        string
	Port        int
	Username    string
	HasPassword bool
}

// MailServerInput is the settings form. An empty Password keeps the sealed one
// already stored, which is how a masked field says "unchanged".
type MailServerInput struct {
	Host     string
	Port     int
	Username string
	Password string
}

// MailServer reads the primary account's IMAP settings. A host that was never
// stored answers "", and that empty string is what tells the inbox to ask for one
// instead of drawing an empty list.
func (s *Service) MailServer(ctx context.Context, userID int32) (MailServer, error) {
	var (
		host     *string
		port     *int
		username string
		password *string
	)
	err := s.db.QueryRow(ctx, `
		SELECT imap_host, imap_port, username, password
		FROM account
		WHERE usr_id = $1
		ORDER BY is_primary DESC, id
		LIMIT 1`, userID).Scan(&host, &port, &username, &password)
	if errors.Is(err, pgx.ErrNoRows) {
		return MailServer{}, ErrNoMailAccount
	}
	if err != nil {
		return MailServer{}, fmt.Errorf("read the mail server of user %d: %w", userID, err)
	}

	out := MailServer{Username: username, Port: DefaultIMAPPort, HasPassword: password != nil && *password != ""}
	if host != nil {
		out.Host = *host
	}
	if port != nil && *port > 0 {
		out.Port = *port
	}
	return out, nil
}

// SaveMailServer writes the form onto the primary account and answers the row as
// it now stands. A password that was typed is sealed; a field left empty keeps the
// stored secret, so saving the host twice does not forget the password.
func (s *Service) SaveMailServer(ctx context.Context, userID int32, in MailServerInput) (MailServer, error) {
	in.Host = strings.TrimSpace(in.Host)
	in.Username = strings.TrimSpace(in.Username)

	switch {
	case in.Host == "":
		return MailServer{}, &BadInput{"Enter the address of your mail server, for example mail.example.com."}
	case in.Username == "":
		return MailServer{}, &BadInput{"Enter the username the mail server knows you by."}
	case in.Port == 0:
		in.Port = DefaultIMAPPort
	case in.Port < 1 || in.Port > 65535:
		return MailServer{}, &BadInput{"The port must be a number between 1 and 65535."}
	}

	sealed := ""
	if in.Password != "" {
		var err error
		if sealed, err = sealAccountPassword(in.Password); err != nil {
			return MailServer{}, err
		}
	}

	// One account per person is the shape the port reads, so the update names the
	// same row MailServer reads. Rows affected says whether the account was there.
	tag, err := s.db.Exec(ctx, `
		UPDATE account
		SET imap_host = $2,
		    imap_port = $3,
		    username = $4,
		    password = CASE WHEN $5 = '' THEN password ELSE $5 END,
		    updated_at = now()
		WHERE usr_id = $1
		  AND id = (SELECT id FROM account WHERE usr_id = $1 ORDER BY is_primary DESC, id LIMIT 1)`,
		userID, in.Host, in.Port, in.Username, sealed)
	if err != nil {
		return MailServer{}, fmt.Errorf("save the mail server of user %d: %w", userID, err)
	}
	if tag.RowsAffected() == 0 {
		return MailServer{}, ErrNoMailAccount
	}
	return s.MailServer(ctx, userID)
}
