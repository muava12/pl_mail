// Proving one credential before it is stored (#93).
//
// The settings screen offers a Test connection button, and the answer it shows has
// to be the server's own: "imap: NO [AUTHENTICATIONFAILED] invalid credentials"
// tells a person what to fix, and "something went wrong" does not. So the test is
// a real dial and a real LOGIN against the host and port that were typed, not a
// check that the fields are non-empty.
//
// It logs in and out and selects no mailbox: a credential is what is being proved,
// and a server that refuses SELECT for this user has still answered the login.
package imap

import (
	"fmt"

	"github.com/emersion/go-imap/v2/imapclient"
)

// Encryption is how the socket is opened. It is not a field on the settings
// screen: the transport stays what the importer already uses, which is implicit
// TLS on the stored port.
type Encryption int

const (
	// EncryptionTLS is implicit TLS, which is what port 993 means.
	EncryptionTLS Encryption = iota
	// EncryptionNone is a plaintext socket, for a local server and for tests.
	EncryptionNone
)

// Verify dials, logs in and logs out. An error carries the transport's or the
// server's own words, so the screen can print them unchanged.
func Verify(addr, username, password string, enc Encryption) error {
	c, err := connect(addr, enc)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()

	if err := c.Login(username, password).Wait(); err != nil {
		return fmt.Errorf("login %s: %w", username, err)
	}
	// A failing LOGOUT is not a failed login: the credential has already been
	// answered, which is the whole question here.
	_ = c.Logout().Wait()
	return nil
}

// connect opens the socket. It is the one place the transport is chosen, so the
// importer and the connection test cannot drift onto different ones.
func connect(addr string, enc Encryption) (*imapclient.Client, error) {
	var (
		c   *imapclient.Client
		err error
	)
	switch enc {
	case EncryptionNone:
		c, err = imapclient.DialInsecure(addr, nil)
	default:
		c, err = imapclient.DialTLS(addr, nil)
	}
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", addr, err)
	}
	return c, nil
}
