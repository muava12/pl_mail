// Package query parses and validates the arguments of "Email/query"
// (RFC 8621 §4.4) the way plMail's reference method does. It owns the envelope
// only: no SQL, no ids. The sort whitelist and the filter tree belong to later
// units.
//
// Reference: src/Jmap/Method/Mail/EmailQueryMethod.php:36-86 (argument order and
// error text) and src/Jmap/Query/EmailQueryRunner.php:92-95 (default sort).
package query

import (
	"bytes"
	"encoding/json"
	"strconv"
)

// MaxLimit caps "limit" the way EmailQueryMethod::MAX_LIMIT does
// (EmailQueryMethod.php:22). A larger value is silently clamped; it is not an
// error.
const MaxLimit = 500

// Error codes the reference raises while reading the envelope. Values are the
// JMAP "type" strings clients switch on.
const (
	// CodeInvalidArguments marks a badly typed argument.
	CodeInvalidArguments = "invalidArguments"
	// CodeUnsupportedFilter marks a filter this server cannot honour. The
	// reference reuses it for "anchor", although an anchor is not a filter.
	CodeUnsupportedFilter = "unsupportedFilter"
)

// Error is one method-level JMAP error. The reference throws MethodException
// with the same two fields, and the protocol layer turns it into an
// error response whose "type" is Code.
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// SortClause is one comparator of "sort". Missing "isAscending" means true
// (EmailQueryRunner.php:115).
type SortClause struct {
	Property    string
	IsAscending bool
}

// QueryArgs holds the arguments as the client sent them, with absent and null
// collapsed into nil. It is not ready for SQL: call Normalize first, which
// resolves the defaults the reference applies (EmailQueryMethod.php:53-86).
type QueryArgs struct {
	// Filter is the raw filter tree, or nil when the client sent null or
	// nothing. A present filter is carried unparsed: filter shape is a later
	// unit, so only the "object or null" check is done here.
	Filter json.RawMessage

	// Sort is empty when "sort" was absent, null, or an empty array. The
	// reference treats all three as "use the default order"
	// (EmailQueryRunner.php:92).
	Sort []SortClause

	// CollapseThreads defaults false.
	CollapseThreads bool

	// Position is a non-negative offset into the result, defaulting to 0. The
	// reference rejects negative positions even though RFC 8621 allows paging
	// from the end (EmailQueryMethod.php:53-58).
	Position int

	// Limit is nil when "limit" was absent or null; the reference then applies
	// MaxLimit (EmailQueryMethod.php:66).
	Limit *int

	// CalculateTotal is nil when "calculateTotal" was absent or null; the
	// reference then counts (EmailQueryMethod.php:82).
	CalculateTotal *bool
}

// Normalized is QueryArgs with every default resolved, so no caller has to
// remember that nil means "the reference's default".
type Normalized struct {
	// Filter is nil when the query matches every message in the account.
	Filter json.RawMessage

	// Sort is never empty: the default order fills in.
	Sort []SortClause

	CollapseThreads bool
	Position        int
	// Limit is in [0, MaxLimit].
	Limit int
	// CalculateTotal reports whether the response must carry "total". When it
	// is false the key is absent, not null (EmailQueryMethod.php:100-102).
	CalculateTotal bool
}

// DefaultSort is the order EmailQueryRunner picks when the client sends no
// sort: newest received first (EmailQueryRunner.php:92-95). The reference also
// appends a "m.id DESC" tiebreaker for stable paging (EmailQueryRunner.php:123);
// that is SQL, so it is not modelled here.
func DefaultSort() []SortClause {
	return []SortClause{{Property: "receivedAt", IsAscending: false}}
}

// Normalize resolves the defaults and clamps the limit. It is pure, so calling
// it twice gives the same value.
func (a QueryArgs) Normalize() Normalized {
	limit := MaxLimit
	if a.Limit != nil && *a.Limit < MaxLimit {
		limit = *a.Limit
	}

	calculateTotal := true
	if a.CalculateTotal != nil {
		calculateTotal = *a.CalculateTotal
	}

	sort := a.Sort
	if len(sort) == 0 {
		sort = DefaultSort()
	}

	return Normalized{
		Filter:          a.Filter,
		Sort:            sort,
		CollapseThreads: a.CollapseThreads,
		Position:        a.Position,
		Limit:           limit,
		CalculateTotal:  calculateTotal,
	}
}

// ParseQueryArgs validates the "arguments" object of an "Email/query" call. raw
// may be nil or JSON null, which the reference treats as an empty argument
// object.
//
// Checks run in the reference's order, because the server stops at the first
// error and clients compare the message (EmailQueryMethod.php:41-86):
// filter, sort, position, limit, collapseThreads, anchor, calculateTotal, then
// the entries of "sort" (EmailQueryRunner.php:97-121, i.e. after the envelope).
func ParseQueryArgs(raw json.RawMessage) (QueryArgs, error) {
	var args QueryArgs

	fields, err := objectFields(raw)
	if err != nil {
		return args, err
	}

	if err := parseFilter(fields, &args); err != nil {
		return QueryArgs{}, err
	}

	rawSort := field(fields, "sort")
	if err := parseSortArray(rawSort); err != nil {
		return QueryArgs{}, err
	}

	position, err := parsePosition(fields)
	if err != nil {
		return QueryArgs{}, err
	}
	args.Position = position

	limit, err := parseLimit(fields)
	if err != nil {
		return QueryArgs{}, err
	}
	args.Limit = limit

	collapse, err := parseBoolField(fields, "collapseThreads", false, `"collapseThreads" must be a boolean.`)
	if err != nil {
		return QueryArgs{}, err
	}
	args.CollapseThreads = collapse

	// Any anchor at all is refused. RFC 8621 would accept one, but the
	// reference never implemented it and tells the client to page by position
	// (EmailQueryMethod.php:76-80).
	if anchor := field(fields, "anchor"); !isNull(anchor) {
		return QueryArgs{}, &Error{
			Code:    CodeUnsupportedFilter,
			Message: `Anchor-based paging is not supported; use "position".`,
		}
	}

	calculateTotal, err := parseBoolField(fields, "calculateTotal", true, `"calculateTotal" must be a boolean.`)
	if err != nil {
		return QueryArgs{}, err
	}
	args.CalculateTotal = &calculateTotal

	sort, err := parseSortClauses(rawSort)
	if err != nil {
		return QueryArgs{}, err
	}
	args.Sort = sort

	return args, nil
}

// objectFields decodes the top-level arguments. Duplicate keys keep the last
// value, as PHP's json_decode does.
func objectFields(raw json.RawMessage) (map[string]json.RawMessage, error) {
	if isNull(raw) {
		return nil, nil
	}

	b := bytes.TrimSpace(raw)
	if len(b) == 0 || b[0] != '{' {
		return nil, &Error{Code: CodeInvalidArguments, Message: "Arguments must be an object."}
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(b, &fields); err != nil {
		return nil, &Error{Code: CodeInvalidArguments, Message: "Arguments must be an object."}
	}

	return fields, nil
}

// field reads one key. A nil map is an empty argument object.
func field(fields map[string]json.RawMessage, key string) json.RawMessage {
	if fields == nil {
		return nil
	}
	return fields[key]
}

func isNull(raw json.RawMessage) bool {
	b := bytes.TrimSpace(raw)
	return len(b) == 0 || bytes.Equal(b, []byte("null"))
}

// parseFilter enforces the reference's "object or null" rule
// (EmailQueryMethod.php:41-45). A JSON array passes here because PHP's is_array
// accepts both shapes; rejecting it would answer a different error than the
// reference does. The filter tree itself is a later unit.
func parseFilter(fields map[string]json.RawMessage, args *QueryArgs) error {
	filter := field(fields, "filter")
	if isNull(filter) {
		return nil
	}

	b := bytes.TrimSpace(filter)
	if b[0] != '{' && b[0] != '[' {
		return &Error{Code: CodeInvalidArguments, Message: `"filter" must be an object or null.`}
	}

	args.Filter = filter
	return nil
}

// parseSortArray checks only that "sort" is an array or null
// (EmailQueryMethod.php:47-51). Its entries are validated later, in the
// reference's own order.
func parseSortArray(raw json.RawMessage) error {
	if isNull(raw) {
		return nil
	}

	if b := bytes.TrimSpace(raw); len(b) == 0 || b[0] != '[' {
		return &Error{Code: CodeInvalidArguments, Message: `"sort" must be an array or null.`}
	}

	return nil
}

// parseSortClauses builds the comparators. The reference walks "sort" inside
// the runner, so these errors come after every envelope error
// (EmailQueryRunner.php:102-121). Unknown keys in a comparator are ignored, as
// there, because RFC 8621 lets a client send "collation".
//
// The set of sortable properties is not checked here: it is a SQL mapping, so
// the runner unit owns it, together with "unsupportedSort".
func parseSortClauses(raw json.RawMessage) ([]SortClause, error) {
	if isNull(raw) {
		return nil, nil
	}

	var entries []json.RawMessage
	if err := json.Unmarshal(bytes.TrimSpace(raw), &entries); err != nil {
		return nil, &Error{Code: CodeInvalidArguments, Message: `"sort" must be an array or null.`}
	}

	clauses := make([]SortClause, 0, len(entries))
	for _, entry := range entries {
		b := bytes.TrimSpace(entry)
		if len(b) == 0 || b[0] != '{' {
			return nil, &Error{Code: CodeInvalidArguments, Message: `Each "sort" entry must be a Comparator object.`}
		}

		var fields map[string]json.RawMessage
		if err := json.Unmarshal(b, &fields); err != nil {
			return nil, &Error{Code: CodeInvalidArguments, Message: `Each "sort" entry must be a Comparator object.`}
		}

		var property string
		prop := field(fields, "property")
		if isNull(prop) {
			return nil, &Error{Code: CodeInvalidArguments, Message: `A Comparator requires a string "property".`}
		}
		if err := json.Unmarshal(prop, &property); err != nil {
			return nil, &Error{Code: CodeInvalidArguments, Message: `A Comparator requires a string "property".`}
		}

		ascending, err := parseBoolField(fields, "isAscending", true, `"isAscending" must be a boolean.`)
		if err != nil {
			return nil, err
		}

		clauses = append(clauses, SortClause{Property: property, IsAscending: ascending})
	}

	return clauses, nil
}

// parsePosition defaults to 0 and rejects negative values
// (EmailQueryMethod.php:53-58). An explicit null falls to the default, as PHP's
// "??" does.
func parsePosition(fields map[string]json.RawMessage) (int, error) {
	raw := field(fields, "position")
	if isNull(raw) {
		return 0, nil
	}

	value, ok := integerLiteral(raw)
	if !ok || value < 0 {
		return 0, &Error{Code: CodeInvalidArguments, Message: `"position" must be a non-negative integer.`}
	}

	return value, nil
}

// parseLimit returns nil for absent or null and rejects negative values
// (EmailQueryMethod.php:60-64). Clamping to MaxLimit happens in Normalize.
func parseLimit(fields map[string]json.RawMessage) (*int, error) {
	raw := field(fields, "limit")
	if isNull(raw) {
		return nil, nil
	}

	value, ok := integerLiteral(raw)
	if !ok || value < 0 {
		return nil, &Error{Code: CodeInvalidArguments, Message: `"limit" must be a non-negative integer or null.`}
	}

	return &value, nil
}

// parseBoolField reads an optional boolean. Absent or null gives the default,
// as PHP's "??" does.
func parseBoolField(fields map[string]json.RawMessage, key string, fallback bool, message string) (bool, error) {
	raw := field(fields, key)
	if isNull(raw) {
		return fallback, nil
	}

	var value bool
	if err := json.Unmarshal(raw, &value); err != nil {
		return false, &Error{Code: CodeInvalidArguments, Message: message}
	}

	return value, nil
}

// integerLiteral decodes a JSON integer. PHP's json_decode yields an int only
// for a plain integer literal: "1.0" and "1e3" become floats, which the
// reference rejects with is_int(), so they are rejected here too.
func integerLiteral(raw json.RawMessage) (int, bool) {
	// json.Number is a string type, so a quoted "1" would decode into it. A
	// JSON number always starts with a digit or a minus sign.
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || (trimmed[0] != '-' && (trimmed[0] < '0' || trimmed[0] > '9')) {
		return 0, false
	}

	var number json.Number
	if err := json.Unmarshal(trimmed, &number); err != nil {
		return 0, false
	}

	digits := number.String()
	if len(digits) == 0 {
		return 0, false
	}

	start := 0
	if digits[0] == '-' {
		start = 1
	}
	if start == len(digits) {
		return 0, false
	}

	for _, r := range digits[start:] {
		if r < '0' || r > '9' {
			return 0, false
		}
	}

	value, err := strconv.Atoi(digits)
	if err != nil {
		return 0, false
	}

	return value, true
}
