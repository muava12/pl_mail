package contacts

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Resource is one address object a book lists: where it lives, which version the
// server holds, and the vCard bytes it answered with.
type Resource struct {
	// Href is the object's path, made absolute against the book URL, so the
	// contact's href column holds something a later sync can fetch.
	Href string
	ETag string
	Raw  string
}

// Client reads one CardDAV collection over HTTP with Basic auth. It is the only
// part of this package that touches the network, and the only part a test has to
// replace: an httptest server that answers PROPFIND and GET is a complete book.
type Client struct {
	// BookURL is the collection, which is also the address book's remote_id.
	BookURL  string
	Username string
	Password string
	// HTTP is optional. It defaults to a client with the timeout below, so a
	// server that accepts the connection and then says nothing cannot hang an
	// import.
	HTTP *http.Client

	// MaxObjects caps one listing. A book larger than this is imported in the
	// order the server listed it and the rest waits for a later pass, rather than
	// holding every card of a huge book in memory.
	MaxObjects int
}

// DefaultTimeout bounds one CardDAV request.
const DefaultTimeout = 30 * time.Second

const defaultMaxObjects = 2000

// propfindBody asks for the two dead properties a listing needs: the resource
// type, to tell a card from a nested collection, and the etag, to tell a card
// that changed from one that did not.
const propfindBody = `<?xml version="1.0" encoding="utf-8"?>
<d:propfind xmlns:d="DAV:"><d:prop><d:getetag/><d:resourcetype/></d:prop></d:propfind>`

// List answers the hrefs in the book. Depth: 1 means the collection and its
// members, never their members, which is what CardDAV requires of a listing.
func (c *Client) List(ctx context.Context) (listed []Resource, err error) {
	body, status, err := c.do(ctx, "PROPFIND", c.BookURL, propfindBody, "1")
	if err != nil {
		return nil, err
	}
	if status != http.StatusMultiStatus {
		return nil, fmt.Errorf("carddav: PROPFIND %s: status %d", c.BookURL, status)
	}

	var multi multistatus
	if err := xml.Unmarshal(body, &multi); err != nil {
		return nil, fmt.Errorf("carddav: PROPFIND answer: %w", err)
	}

	base, err := url.Parse(c.BookURL)
	if err != nil {
		return nil, fmt.Errorf("carddav: book url: %w", err)
	}

	limit := c.MaxObjects
	if limit <= 0 {
		limit = defaultMaxObjects
	}
	for _, response := range multi.Responses {
		// The collection answers its own PROPFIND. Its resourcetype holds a
		// collection element and its href is the book itself; taking it would GET a
		// directory listing as if it were a card.
		if response.Propstat.Prop.ResourceType.Collection != nil {
			continue
		}
		ref, err := base.Parse(strings.TrimSpace(response.Href))
		if err != nil {
			continue
		}
		listed = append(listed, Resource{Href: ref.String(), ETag: strings.Trim(response.Propstat.Prop.ETag, `"`)})
		if len(listed) >= limit {
			break
		}
	}
	return listed, nil
}

// Fetch reads the cards the listing named. A member that fails is reported, not
// silently dropped: an import that quietly loses half a book is worse than one
// that says which half.
func (c *Client) Fetch(ctx context.Context, listed []Resource) ([]Resource, error) {
	out := make([]Resource, 0, len(listed))
	var failed []string
	for _, item := range listed {
		body, status, err := c.do(ctx, "GET", item.Href, "", "")
		if err != nil {
			failed = append(failed, item.Href+": "+err.Error())
			continue
		}
		if status != http.StatusOK {
			failed = append(failed, fmt.Sprintf("%s: status %d", item.Href, status))
			continue
		}
		item.Raw = string(body)
		out = append(out, item)
	}
	if len(failed) > 0 {
		return out, fmt.Errorf("carddav: %d of %d objects failed: %s",
			len(failed), len(listed), strings.Join(failed, "; "))
	}
	return out, nil
}

// Book reads the whole collection in one call: the listing, then every card.
func (c *Client) Book(ctx context.Context) ([]Resource, error) {
	listed, err := c.List(ctx)
	if err != nil {
		return nil, err
	}
	return c.Fetch(ctx, listed)
}

func (c *Client) do(ctx context.Context, method, target, body, depth string) ([]byte, int, error) {
	if c.BookURL == "" {
		return nil, 0, errors.New("carddav: no book url")
	}
	parsed, err := url.Parse(target)
	if err != nil {
		return nil, 0, err
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, 0, fmt.Errorf("carddav: refusing scheme %q", parsed.Scheme)
	}

	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return nil, 0, err
	}
	// Basic auth is CardDAV's floor (RFC 6350 is silent on transport; RFC 4791
	// §6 leaves it to HTTP). The credentials come from the caller's environment
	// and never appear in a log line here.
	req.SetBasicAuth(c.Username, c.Password)
	if body != "" {
		req.Header.Set("Content-Type", `application/xml; charset="utf-8"`)
	}
	if depth != "" {
		req.Header.Set("Depth", depth)
	}
	req.Header.Set("Accept", "text/vcard, application/xml, text/xml")

	resp, err := c.client().Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("carddav: %s %s: %w", method, target, err)
	}
	defer resp.Body.Close()

	// A book is bounded by MaxObjects, so the read is bounded too: 8 MiB is far
	// more than a listing of that many cards and stops a hostile answer from
	// filling the process.
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return data, resp.StatusCode, nil
}

func (c *Client) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: DefaultTimeout}
}

// multistatus is the DAV answer to PROPFIND, narrowed to the two properties
// propfindBody asked for. Namespaces are matched by local name: servers disagree
// on prefixes, and none of them matter here.
type multistatus struct {
	Responses []struct {
		Href     string `xml:"href"`
		Propstat struct {
			Prop struct {
				ETag         string `xml:"getetag"`
				ResourceType struct {
					// A pointer that is non-nil when the element is present: a
					// collection has an empty <d:collection/> child.
					Collection *struct{} `xml:"collection"`
				} `xml:"resourcetype"`
			} `xml:"prop"`
		} `xml:"propstat"`
	} `xml:"response"`
}
