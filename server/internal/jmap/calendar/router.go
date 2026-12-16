package calendar

import (
	"context"
	"encoding/json"
	"strings"

	jmap "git.sr.ht/~rockorager/go-jmap"
	jmapserver "github.com/yno9/go-jmapserver"
)

// methodPrefix is what decides which handler answers a call. JMAP method names
// are namespaced by their data type, so the prefix is the whole routing rule.
const methodPrefix = "CalendarEvent/"

// pushMethodPrefix routes the push subscription methods, which are core rather
// than mail ones (RFC 8620 §7.2) and live in their own package (#217).
const pushMethodPrefix = "PushSubscription/"

// Router hands one JMAP request to the handler that owns the method.
//
// go-jmapserver@v0.1.4 takes exactly one Handler for every method (server.go:66),
// so a second package that answers methods has to be reachable from the first
// one. Wrapping the mail handler here rather than reaching into it keeps the
// mail package unchanged and the split explicit.
//
// BlobHandler is forwarded because the framework type-asserts the registered
// handler to it (server.go:110-113). A router that dropped the assertion would
// silently remove /jmap/upload/ and break Email/import, which is the kind of
// breakage a wrapper must not cause.
type Router struct {
	// Mail answers every method that is not a calendar or push one.
	Mail MailHandler

	// Calendar answers CalendarEvent/*.
	Calendar *Handler

	// Push answers PushSubscription/*. Nil leaves those methods to the mail
	// handler, which refuses them as unknownMethod, which is the answer a server
	// that does not deliver push should give.
	Push PushHandler
}

// PushHandler answers PushSubscription/*: only the contextual call, because these
// methods take no accountId and advertise no capability of their own — push is
// part of the core capability (RFC 8620 §7.2), so there is nothing to add to the
// session document.
type PushHandler interface {
	HandleContext(ctx context.Context, method string, args json.RawMessage) (any, error)
}

// MailHandler is what the router forwards to: a Handler that also takes the
// request's context, which is what the /jmap/api/ route in cmd/plmail has and
// what the library's Handler interface cannot carry (#188).
type MailHandler interface {
	jmapserver.Handler
	HandleContext(ctx context.Context, method string, args json.RawMessage) (any, error)
}

// Capabilities is the mail capabilities plus the calendar capability.
func (r *Router) Capabilities() []jmap.URI {
	out := make([]jmap.URI, 0, 2)
	for _, uri := range r.Mail.Capabilities() {
		if uri == CapabilityURI {
			continue
		}
		out = append(out, uri)
	}
	return append(out, CapabilityURI)
}

// Accounts is the mail handler's account list: one server, one account list.
func (r *Router) Accounts() []jmapserver.Account { return r.Mail.Accounts() }

// Handle routes one method call on the background context, for a caller that has
// none.
func (r *Router) Handle(method string, args json.RawMessage) (any, error) {
	return r.HandleContext(context.Background(), method, args)
}

// HandleContext routes one method call on ctx, which every handler underneath
// takes.
func (r *Router) HandleContext(ctx context.Context, method string, args json.RawMessage) (any, error) {
	if strings.HasPrefix(method, methodPrefix) {
		return r.Calendar.HandleContext(ctx, method, args)
	}
	if r.Push != nil && strings.HasPrefix(method, pushMethodPrefix) {
		return r.Push.HandleContext(ctx, method, args)
	}
	return r.Mail.HandleContext(ctx, method, args)
}

// UploadBlob forwards to the mail handler, which owns the blob store.
func (r *Router) UploadBlob(contentType string, data []byte) string {
	if blobs, ok := r.Mail.(jmapserver.BlobHandler); ok {
		return blobs.UploadBlob(contentType, data)
	}
	return ""
}

// DownloadBlob forwards to the mail handler, which owns the blob store.
func (r *Router) DownloadBlob(blobID string) ([]byte, bool) {
	if blobs, ok := r.Mail.(jmapserver.BlobHandler); ok {
		return blobs.DownloadBlob(blobID)
	}
	return nil, false
}
