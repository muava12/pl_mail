// cid: resolution for mail bodies.
//
// The reference rewrites every `cid:` reference in the raw body to the attachment
// route before anything parses the HTML (MailBodySanitizer.php:125, resolveCids at
// MailBodySanitizer.php:333-362). What lands in body_html_safe is therefore
// `/mail/attachment/<id>`: an absolute PATH, not a URL, because the worker that
// builds it has no request and no host to make one from.
package sanitize

import (
	"regexp"
	"strconv"
	"strings"
)

// cidReference is the reference's `/cid:([^"'\)\s>]+)/i` (MailBodySanitizer.php:356).
// The match stops at a quote, a closing paren, whitespace or `>`, so the key ends
// where the attribute value or the CSS `url(...)` ends, and a bare `cid:` with
// nothing behind it matches nothing at all.
var cidReference = regexp.MustCompile(`(?i)cid:([^"'\)\s>]+)`)

// cidAttachmentPath is what the reference's urlGenerator produces for
// `app_mail_attachment` with UrlGeneratorInterface::ABSOLUTE_PATH: the route is
// `/mail/attachment/{id}` (AttachmentController.php:145), with no scheme and no host.
const cidAttachmentPath = "/mail/attachment/"

// ResolveCID rewrites `cid:<content-id>` references to `/mail/attachment/<id>`.
//
// lookup answers "which part carries this content id?". It is called only for a
// reference in the body, and it receives the content id lowercased, because the
// reference keys its map with strtolower($part->contentId) and looks it up with
// strtolower(trim($m[1])) (MailBodySanitizer.php:344, 358).
//
// A reference whose part the lookup does not know keeps its key exactly as
// written; only the `cid:` prefix comes back lowercased, because the reference
// hands back `'cid:' . $m[1]` and not the original match
// (MailBodySanitizer.php:360). So `CID:Foo@x` with no matching part becomes
// `cid:Foo@x`.
//
// A nil lookup means there is no part map at all: the reference returns the body
// byte for byte when the map it built is empty (MailBodySanitizer.php:353-355),
// so nothing is rewritten and no prefix is touched.
//
// The call is pure: no DB, no globals, no request. Every byte outside a rewritten
// reference — including every other attribute — is copied through unchanged.
func ResolveCID(html string, lookup func(contentID string) (int64, bool)) string {
	if lookup == nil {
		return html
	}

	return cidReference.ReplaceAllStringFunc(html, func(match string) string {
		// match is `cid:` or `CID:` plus the key; the prefix is ASCII, so its
		// length is the same however it was written.
		key := match[len("cid:"):]

		if id, ok := lookup(strings.ToLower(strings.TrimSpace(key))); ok {
			return cidAttachmentPath + strconv.FormatInt(id, 10)
		}

		return "cid:" + key
	})
}
