package mail

import (
	"context"
	"encoding/json"
)

// CodeUnsupportedMethod is the type this server answers when a standard method
// is registered and deliberately not implemented. It is not an RFC 8620 error
// type: RFC 8620 has no "this method exists but is not answered" code, and a
// client that reads unknownMethod would conclude it may never call the method at
// all. The description always says what to do instead, so a person reading a log
// is not left with a bare code.
const CodeUnsupportedMethod = "unsupportedMethod"

// queryChanges answers Email/queryChanges.
//
// Email/query is answered with "canCalculateChanges": false (email.go), which is
// the signal that says "re-run the query". A client that calls this anyway gets
// the standard answer for a delta the server cannot compute, so it re-runs the
// query instead of believing it holds the current result.
func (h *Handler) queryChanges(context.Context, int32, json.RawMessage) (any, error) {
	return nil, &MethodError{
		Type:        "cannotCalculateChanges",
		Description: "This server cannot calculate changes for a query; re-run Email/query.",
	}
}

// emailCopy answers Email/copy.
//
// A copy needs the message's raw bytes, a new row, its parts and its
// attachments, which is the import path. This port has no such write, so the
// method says so and names the one that exists rather than answering an empty
// failure a client cannot act on.
func (h *Handler) emailCopy(context.Context, int32, json.RawMessage) (any, error) {
	return nil, &MethodError{
		Type:        CodeUnsupportedMethod,
		Description: "Email/copy is not supported by this server; upload the message and call Email/import.",
	}
}
