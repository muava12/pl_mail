// The step that turns a stored HTML body into the one a reader is shown.
//
// It is one function because two paths land a message: the IMAP importer, and
// Email/import for bytes a client uploaded. The reference sanitises on the
// message-saved event, so neither path can skip it without leaving body_html_safe
// empty and every cid: image in the mail unresolved.
package sanitize

import (
	"context"
	"fmt"
)

// PartResolver is the one thing this step needs from storage: the content ids of
// one message's parts, mapped to their row ids. It is an interface rather than the
// store type so the sanitiser keeps no dependency on the database package.
type PartResolver interface {
	PartIDs(ctx context.Context, messageID int32) (map[string]int64, error)
}

// MessageBody resolves a message's own cid: references and sanitises the result,
// in the reference's order (MailBodySanitizer.php:124-138).
//
// The parts must already be stored, because a cid: reference is rewritten to
// `/mail/attachment/<part id>` and the id exists only after the rows are written.
func MessageBody(ctx context.Context, parts PartResolver, messageID int32, html string) (string, error) {
	ids, err := parts.PartIDs(ctx, messageID)
	if err != nil {
		return "", fmt.Errorf("read part ids: %w", err)
	}
	resolved := ResolveCID(html, func(contentID string) (int64, bool) {
		id, ok := ids[contentID]
		return id, ok
	})
	return BodyWithInline(resolved, Options{})
}
