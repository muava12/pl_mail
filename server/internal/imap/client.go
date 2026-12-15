// Package imap is the IMAP transport behind sync.Source.
//
// It talks to a real server through emersion/go-imap v2 and answers only what the
// importer needs: the mailbox top, its UIDVALIDITY, a page of UIDs, and one
// message. Storing the message body into the frozen schema is P02's job; Fetch
// here proves the bytes arrive and hands them on.
package imap

import (
	"context"
	"fmt"

	goimap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"github.com/muava12/pl_mail/server/internal/sync"
)

// Client is one authenticated IMAP connection to one mailbox.
type Client struct {
	c       *imapclient.Client
	mailbox string
}

// Dial connects without TLS. Production mailboxes use DialTLS; this exists for a
// local server and for tests.
func Dial(addr, username, password, mailbox string) (*Client, error) {
	return dial(addr, username, password, mailbox, EncryptionNone)
}

// DialTLS is Dial over implicit TLS, which is what port 993 means.
func DialTLS(addr, username, password, mailbox string) (*Client, error) {
	return dial(addr, username, password, mailbox, EncryptionTLS)
}

// DialStored is Dial for the mode the account row holds ("ssl", "starttls" or
// "none"). The importer dials with the value the settings screen saved, so a
// mailbox reached over STARTTLS imports the way the connection test proved it.
func DialStored(addr, username, password, mailbox, encryption string) (*Client, error) {
	return dial(addr, username, password, mailbox, EncryptionOf(encryption))
}

func dial(addr, username, password, mailbox string, enc Encryption) (*Client, error) {
	c, err := connect(addr, enc)
	if err != nil {
		return nil, err
	}
	if err := c.Login(username, password).Wait(); err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("login %s: %w", username, err)
	}
	if mailbox == "" {
		mailbox = "INBOX"
	}
	// SEARCH and FETCH are only valid in the selected state; STATUS is what gives
	// the top UID and UIDVALIDITY without selecting, and that stays available.
	if _, err := c.Select(mailbox, nil).Wait(); err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("select %s: %w", mailbox, err)
	}
	return &Client{c: c, mailbox: mailbox}, nil
}

// Close logs out and drops the connection.
func (c *Client) Close() error {
	if c == nil || c.c == nil {
		return nil
	}
	_ = c.c.Logout().Wait()
	return c.c.Close()
}

func (c *Client) status(opts *goimap.StatusOptions) (*goimap.StatusData, error) {
	data, err := c.c.Status(c.mailbox, opts).Wait()
	if err != nil {
		return nil, fmt.Errorf("status %s: %w", c.mailbox, err)
	}
	return data, nil
}

// HighestUID is the top UID in the mailbox, or zero when it is empty.
func (c *Client) HighestUID(context.Context) (uint32, error) {
	data, err := c.status(&goimap.StatusOptions{UIDNext: true})
	if err != nil {
		return 0, err
	}
	if data.UIDNext == 0 {
		return 0, nil
	}
	return uint32(data.UIDNext) - 1, nil
}

// Count is the number of messages, used for the ledger's total.
func (c *Client) Count(context.Context) (int, error) {
	data, err := c.status(&goimap.StatusOptions{NumMessages: true})
	if err != nil {
		return 0, err
	}
	if data.NumMessages == nil {
		return 0, nil
	}
	return int(*data.NumMessages), nil
}

// UIDValidity identifies one generation of the mailbox. When it changes, every
// stored UID is meaningless and the import restarts.
func (c *Client) UIDValidity(context.Context) (uint32, error) {
	data, err := c.status(&goimap.StatusOptions{UIDValidity: true})
	if err != nil {
		return 0, err
	}
	return uint32(data.UIDValidity), nil
}

// UIDs returns up to limit UIDs in [low, high], highest first.
func (c *Client) UIDs(_ context.Context, low, high uint32, limit int) ([]uint32, error) {
	var set goimap.UIDSet
	set.AddRange(goimap.UID(low), goimap.UID(high))

	data, err := c.c.UIDSearch(&goimap.SearchCriteria{UID: []goimap.UIDSet{set}}, nil).Wait()
	if err != nil {
		return nil, fmt.Errorf("uid search %d:%d: %w", low, high, err)
	}

	uids, err := expand(data.All)
	if err != nil {
		return nil, err
	}
	if limit > 0 && len(uids) > limit {
		uids = uids[len(uids)-limit:] // search answers ascending; keep the top
	}
	out := make([]uint32, 0, len(uids))
	for i := len(uids) - 1; i >= 0; i-- {
		out = append(out, uint32(uids[i]))
	}
	return out, nil
}

func expand(set goimap.NumSet) ([]goimap.UID, error) {
	switch s := set.(type) {
	case goimap.UIDSet:
		var out []goimap.UID
		for _, r := range s {
			for uid := r.Start; uid <= r.Stop; uid++ {
				out = append(out, uid)
			}
		}
		return out, nil
	case goimap.SeqSet:
		return nil, fmt.Errorf("server answered with sequence numbers, not UIDs")
	default:
		return nil, fmt.Errorf("unsupported num set %T", set)
	}
}

// Fetch pulls one message body. It is idempotent: the reference schema keys a
// message by (mailbox_id, imap_uid), so a refetched page stores the same row.
func (c *Client) Fetch(_ context.Context, uid uint32) (sync.Fetched, error) {
	var set goimap.UIDSet
	set.AddNum(goimap.UID(uid))

	// Peek on purpose: a BODY[] without it sets \Seen on the server, so importing
	// a mailbox would mark every message in it read for every other client. The
	// read state this port stores has to come from the flags the server reports,
	// not from the act of reading.
	cmd := c.c.Fetch(set, &goimap.FetchOptions{
		UID:         true,
		Flags:       true,
		BodySection: []*goimap.FetchItemBodySection{{Peek: true}},
	})

	var raw []byte
	var flags []string
	seen := false
	for {
		msg := cmd.Next()
		if msg == nil {
			break
		}
		buf, err := msg.Collect()
		if err != nil {
			_ = cmd.Close()
			return sync.Fetched{}, fmt.Errorf("collect uid %d: %w", uid, err)
		}
		if len(buf.BodySection) == 0 {
			_ = cmd.Close()
			return sync.Fetched{}, fmt.Errorf("uid %d returned no body", uid)
		}
		raw = append(raw, buf.BodySection[0].Bytes...)
		flags = flags[:0]
		for _, f := range buf.Flags {
			flags = append(flags, string(f))
		}
		seen = true
	}
	if err := cmd.Close(); err != nil {
		return sync.Fetched{}, fmt.Errorf("fetch uid %d: %w", uid, err)
	}
	if !seen {
		return sync.Fetched{}, fmt.Errorf("uid %d not found in %s", uid, c.mailbox)
	}
	return sync.Fetched{UID: uid, Raw: raw, Flags: flags}, nil
}

// DeleteUID removes one message from the server. It flags the message \Deleted
// and expunges, which is the only way to make it disappear for every client.
func (c *Client) DeleteUID(_ context.Context, uid uint32) error {
	var set goimap.UIDSet
	set.AddNum(goimap.UID(uid))

	if err := c.c.Store(set, &goimap.StoreFlags{
		Op:    goimap.StoreFlagsAdd,
		Flags: []goimap.Flag{goimap.FlagDeleted},
	}, nil).Close(); err != nil {
		return fmt.Errorf("flag deleted uid %d: %w", uid, err)
	}
	if err := c.c.Expunge().Close(); err != nil {
		return fmt.Errorf("expunge after uid %d: %w", uid, err)
	}
	return nil
}

// ---- The outbound direction (#141) --------------------------------------
//
// Everything above reads. These four writes are what carries a change made here
// to the server, and they are the only places this package speaks a command that
// alters mail. sync.Pusher is their one caller, so the retry and the refusal
// rule live there rather than here: a transport reports what the server said and
// lets the caller decide what it means.

// Select points the connection at another folder. A no-op when it is already
// selected, because SEARCH, FETCH and STORE are only valid in the selected
// state and reselecting the same folder costs a round trip for nothing.
func (c *Client) Select(mailbox string) error {
	if mailbox == "" {
		mailbox = "INBOX"
	}
	if c.mailbox == mailbox {
		return nil
	}
	if _, err := c.c.Select(mailbox, nil).Wait(); err != nil {
		return fmt.Errorf("select %s: %w", mailbox, err)
	}
	c.mailbox = mailbox
	return nil
}

// StoreFlags makes the server's flags for one message match what local state
// says: add is what the message must carry and remove is what it must not.
//
// It asserts instead of comparing, and that is what makes it idempotent: adding
// \Seen to a message that already carries it is a no-op for the server, so a
// pass that crashed before recording its success can run again and converge.
// SILENT is deliberate: the answer is not read back because a STORE either
// succeeded or answered NO, and NO is the refusal the caller shows.
func (c *Client) StoreFlags(uid uint32, add, remove []string) error {
	var set goimap.UIDSet
	set.AddNum(goimap.UID(uid))

	if len(add) > 0 {
		if err := c.c.Store(set, &goimap.StoreFlags{
			Op:     goimap.StoreFlagsAdd,
			Silent: true,
			Flags:  asFlags(add),
		}, nil).Close(); err != nil {
			return fmt.Errorf("add %v to uid %d in %s: %w", add, uid, c.mailbox, err)
		}
	}
	if len(remove) > 0 {
		if err := c.c.Store(set, &goimap.StoreFlags{
			Op:     goimap.StoreFlagsDel,
			Silent: true,
			Flags:  asFlags(remove),
		}, nil).Close(); err != nil {
			return fmt.Errorf("remove %v from uid %d in %s: %w", remove, uid, c.mailbox, err)
		}
	}
	return nil
}

// Move takes one message out of the selected folder and puts it in destination,
// and answers the UID it holds there.
//
// The UID is not the one it had: RFC 6851 lets a server keep it and the
// in-memory server used by the tests does not, so the number is read from the
// COPYUID response rather than assumed. A server without UIDPLUS answers
// nothing, and there the copy is the highest UID the destination holds — it was
// just appended, so nothing later can be above it. That fallback is stated
// rather than hidden because it is an assumption about a server, and a wrong
// UID here means the next write lands on somebody else's message.
func (c *Client) Move(uid uint32, destination string) (uint32, error) {
	var set goimap.UIDSet
	set.AddNum(goimap.UID(uid))

	data, err := c.c.Move(set, destination).Wait()
	if err != nil {
		return 0, fmt.Errorf("move uid %d from %s to %s: %w", uid, c.mailbox, destination, err)
	}
	if data != nil && data.DestUIDs != nil {
		if uids, err := expand(data.DestUIDs); err == nil && len(uids) == 1 {
			return uint32(uids[0]), nil
		}
	}

	// No COPYUID: the copy sits in the destination under the number the server
	// assigned it, which is the highest one there.
	if err := c.Select(destination); err != nil {
		return 0, err
	}
	top, err := c.HighestUID(context.Background())
	if err != nil || top == 0 {
		return 0, fmt.Errorf("move uid %d to %s: the server named no uid and %s answers none: %w",
			uid, destination, destination, err)
	}
	return top, nil
}

// asFlags turns the wire names the schema stores into the type the library
// sends. The names are already the protocol's own (\Seen, \Flagged).
func asFlags(names []string) []goimap.Flag {
	out := make([]goimap.Flag, 0, len(names))
	for _, name := range names {
		out = append(out, goimap.Flag(name))
	}
	return out
}
