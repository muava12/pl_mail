package mail

import (
	"context"
	"encoding/json"
	"errors"

	jmapserver "github.com/yno9/go-jmapserver"

	"github.com/muava12/pl_mail/server/internal/jmap/query"
	"github.com/muava12/pl_mail/server/internal/store"
)

// emailQuery answers Email/query: ids of the Emails matching a filter, in sort
// order, windowed by position and limit.
func (h *Handler) emailQuery(ctx context.Context, account jmapserver.Account, number int32, args json.RawMessage) (any, error) {
	// The envelope owns the argument checks and their order
	// (EmailQueryMethod.php:41-86), so it is the only parser used here.
	parsed, err := query.ParseQueryArgs(args)
	if err != nil {
		return nil, methodErrorOf(err)
	}
	normalized := parsed.Normalize()

	sorts := make([]store.MessageSort, 0, len(normalized.Sort))
	for _, clause := range normalized.Sort {
		sorts = append(sorts, store.MessageSort{Property: clause.Property, Descending: !clause.IsAscending})
	}

	page, err := h.Store.QueryMessages(ctx, number, store.MessageQueryArgs{
		Filter:          normalized.Filter,
		Sort:            sorts,
		CollapseThreads: normalized.CollapseThreads,
		Position:        normalized.Position,
		Limit:           normalized.Limit,
		CountTotal:      normalized.CalculateTotal,
	})
	if err != nil {
		return nil, storeErrorOf("Email/query", err)
	}

	state, err := h.Store.EmailState(ctx, number)
	if err != nil {
		return nil, unexpected("Email/query", err)
	}

	response := map[string]any{
		"accountId":  string(account.ID),
		"queryState": state,
		// No Email/queryChanges yet, so a client must re-run the query rather
		// than ask for a delta against queryState (EmailQueryMethod.php:93-95).
		"canCalculateChanges": false,
		"position":            normalized.Position,
		"ids":                 page.IDs,
		"limit":               normalized.Limit,
	}

	if page.Total != nil {
		// Absent, not null, when the client declined to have it counted
		// (EmailQueryMethod.php:100-102).
		response["total"] = *page.Total
	}

	return response, nil
}

// methodErrorOf converts an error from the envelope parser into the JMAP error
// the client reads. Anything else is unexpected and its text stays off the wire.
func methodErrorOf(err error) *MethodError {
	var envelope *query.Error
	if errors.As(err, &envelope) {
		return &MethodError{Type: envelope.Code, Description: envelope.Message}
	}

	return unexpected("Email/query", err)
}

// storeErrorOf converts a store error into the JMAP error it carries.
func storeErrorOf(method string, err error) *MethodError {
	var queryErr *store.QueryError
	if errors.As(err, &queryErr) {
		return &MethodError{Type: queryErr.Code, Description: queryErr.Message}
	}

	return unexpected(method, err)
}
