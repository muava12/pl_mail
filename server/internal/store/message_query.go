package store

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Email/query over the frozen schema.
//
// Three PHP classes own this behaviour and are ported together, because their
// split (compiler, sort whitelist, window) is the split between the JMAP answer
// and the SQL that produces it:
//
//   - src/Jmap/Query/EmailFilterCompiler.php:42-126 (filter tree to a predicate),
//     :127-173 (one condition to a predicate, the nine conditions ported here)
//   - src/Jmap/Query/EmailQueryRunner.php:26-37 (sort whitelist), :84-124 (order
//     by, including the m.id DESC tiebreaker)
//   - src/Repository/Mail/Message/MessageJmapRepository.php:52-127 (window,
//     thread collapse, count)
//
// What a JMAP filter means is Postgres semantics here, exactly as in the
// reference: `text` is the search_vector the plmail_message_search_vector()
// trigger fills, matched with the same 'english' configuration. A Go-side
// matcher would disagree with the index and return other rows.

// Codes of the method-level errors the reference raises while compiling and
// running a query (MethodException "type" strings). The protocol layer copies
// them into its own error; the description text is built here because the text
// and the SQL that provoked it belong together.
const (
	CodeInvalidArguments  = "invalidArguments"
	CodeUnsupportedFilter = "unsupportedFilter"
	CodeUnsupportedSort   = "unsupportedSort"
)

// QueryError is one JMAP method error raised inside the store. Code is the JMAP
// "type" the reference sends, Message its "description".
type QueryError struct {
	Code    string
	Message string
}

func (e *QueryError) Error() string { return e.Code + ": " + e.Message }

// MessageSort is one Comparator of "sort". Descending is true only when the
// client said so: an absent "isAscending" means ascending
// (EmailQueryRunner.php:111), so the zero value is the default direction.
type MessageSort struct {
	Property   string
	Descending bool
}

// MessageQueryArgs is the SQL-facing half of an Email/query: everything the
// protocol layer has already validated, with the defaults resolved.
type MessageQueryArgs struct {
	// Filter is the client's filter tree as sent, or nil for "every message in
	// the account". It is compiled here, not by the caller, so there is one
	// place that knows how a condition becomes a predicate.
	Filter json.RawMessage

	// Sort is empty for the reference's default order.
	Sort []MessageSort

	// CollapseThreads keeps one message per conversation, the newest received
	// in the requested order, and windows over those rows.
	CollapseThreads bool

	// Position is a non-negative offset into the (collapsed) result.
	Position int

	// Limit caps the page. The reference always sends one: the envelope
	// replaced a missing limit with MAX_LIMIT before the runner ran
	// (EmailQueryMethod.php:66-68).
	Limit int

	// CountTotal asks for Total. False leaves Total nil, because the reference
	// then omits the key rather than answering null
	// (EmailQueryMethod.php:100-102).
	CountTotal bool
}

// MessageQueryResult is one page of Email/query.
type MessageQueryResult struct {
	// IDs are message ids as strings, in the requested order: JMAP ids are
	// strings, and the reference maps every row through strval
	// (MessageJmapRepository.php:91).
	IDs []string

	// Total is the size of the whole matching list, or nil when the client
	// declined to have it counted.
	Total *int
}

// QueryMessages runs one Email/query: filter, order, optional thread collapse,
// then the window, all in SQL. It returns ids and, on request, the total size.
func (s *Store) QueryMessages(ctx context.Context, accountID int32, args MessageQueryArgs) (MessageQueryResult, error) {
	var result MessageQueryResult

	placeholders := &placeholders{}
	where := "m.account_id = " + placeholders.bind(accountID)

	if len(args.Filter) > 0 {
		predicate, err := messageFilterSQL(args.Filter, placeholders)
		if err != nil {
			return result, err
		}
		where += " AND " + predicate
	}

	orderBy, err := orderBySQL(args.Sort)
	if err != nil {
		return result, err
	}

	// The count reads the same WHERE and the same bound values, and none of
	// the window's.
	whereValues := len(placeholders.values)

	page := fmt.Sprintf("SELECT m.id FROM message m WHERE %s ORDER BY %s", where, orderBy)
	if args.CollapseThreads {
		// The window counts conversations, so the collapse runs first: the
		// inner DISTINCT ON keeps each thread's first message in the requested
		// order, and the outer query sorts and pages those. A message with no
		// thread is its own group, keyed by its negated id, so it can never
		// meet a real thread id (MessageJmapRepository.php:62-74).
		page = fmt.Sprintf(`SELECT m.id FROM message m WHERE m.id IN (
			SELECT DISTINCT ON (COALESCE(m.thread_id, -m.id)) m.id
			  FROM message m
			 WHERE %s
			 ORDER BY COALESCE(m.thread_id, -m.id), %s
		) ORDER BY %s`, where, orderBy, orderBy)
	}

	page += " OFFSET " + placeholders.bind(args.Position) + " LIMIT " + placeholders.bind(args.Limit)

	rows, err := s.pool.Query(ctx, page, placeholders.values...)
	if err != nil {
		return result, err
	}
	defer rows.Close()

	for rows.Next() {
		var id int32
		if err := rows.Scan(&id); err != nil {
			return result, err
		}
		result.IDs = append(result.IDs, strconv.FormatInt(int64(id), 10))
	}
	if err := rows.Err(); err != nil {
		return result, err
	}
	if result.IDs == nil {
		// A page with no rows is an empty JSON list, not null.
		result.IDs = []string{}
	}

	if !args.CountTotal {
		return result, nil
	}

	countQuery := "SELECT COUNT(*) FROM message m WHERE " + where
	if args.CollapseThreads {
		// The total counts the same rows the collapsed list has, not the rows
		// inside the conversations (MessageJmapRepository.php:103).
		countQuery = "SELECT COUNT(DISTINCT COALESCE(m.thread_id, -m.id)) FROM message m WHERE " + where
	}

	var total int
	if err := s.pool.QueryRow(ctx, countQuery, placeholders.values[:whereValues]...).Scan(&total); err != nil {
		return result, err
	}
	result.Total = &total

	return result, nil
}

// placeholders numbers the bound values of one statement in the order they were
// added. The reference does the same with its f0..fN parameter names
// (EmailFilterCompiler.php:757-765); pgx wants $1..$N.
type placeholders struct{ values []any }

func (p *placeholders) bind(value any) string {
	p.values = append(p.values, value)
	return "$" + strconv.Itoa(len(p.values))
}

// isNullish reports an absent or JSON null argument. The reference's `??` and
// its null checks treat the two the same.
func isNullish(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	return trimmed == "" || trimmed == "null"
}

// messageFilterSQL compiles the client's filter into a predicate over `message
// m`. An absent filter, or an empty object, matches every message: an absent
// filter is itself a filter (EmailFilterCompiler.php:33-35, :117-119).
func messageFilterSQL(raw json.RawMessage, p *placeholders) (string, error) {
	var node map[string]json.RawMessage
	if err := json.Unmarshal(raw, &node); err != nil {
		// The envelope lets a JSON array through, because PHP's is_array
		// accepts one (EmailQueryMethod.php:43). A filter tree is an object, so
		// this answers with the envelope's own text rather than compiling
		// array indices as condition names.
		return "", &QueryError{Code: CodeInvalidArguments, Message: `"filter" must be an object or null.`}
	}
	if len(node) == 0 {
		return "TRUE", nil
	}

	return filterNode(node, p)
}

// filterNode compiles one node of the tree. A node is an operator when it names
// one, and a condition otherwise (EmailFilterCompiler.php:46-53).
func filterNode(node map[string]json.RawMessage, p *placeholders) (string, error) {
	if operator, ok := node["operator"]; ok {
		return filterOperator(operator, node["conditions"], p)
	}

	return filterCondition(node, p)
}

// filterOperator compiles AND, OR and NOT over a non-empty condition list.
// NOT negates the OR of its group, not each condition on its own
// (EmailFilterCompiler.php:78-83).
func filterOperator(operator json.RawMessage, conditions json.RawMessage, p *placeholders) (string, error) {
	var entries []json.RawMessage
	if isNullish(conditions) || json.Unmarshal(conditions, &entries) != nil || len(entries) == 0 {
		return "", &QueryError{
			Code:    CodeInvalidArguments,
			Message: `A FilterOperator requires a non-empty "conditions" array.`,
		}
	}

	parts := make([]string, 0, len(entries))
	for _, entry := range entries {
		var child map[string]json.RawMessage
		if isNullish(entry) || json.Unmarshal(entry, &child) != nil {
			return "", &QueryError{
				Code:    CodeInvalidArguments,
				Message: `Each entry in "conditions" must be an object.`,
			}
		}

		part, err := filterNode(child, p)
		if err != nil {
			return "", err
		}
		parts = append(parts, part)
	}

	// The children are compiled before the operator name is judged, so a tree
	// with both faults reports the child one. This is the reference's order:
	// operator() walks $conditions first and matches the name afterwards.
	var name string
	_ = json.Unmarshal(operator, &name) // a non-string name stays "" and falls through to the default

	switch name {
	case "AND":
		return "(" + strings.Join(parts, " AND ") + ")", nil
	case "OR":
		return "(" + strings.Join(parts, " OR ") + ")", nil
	case "NOT":
		return "NOT (" + strings.Join(parts, " OR ") + ")", nil
	default:
		return "", &QueryError{Code: CodeInvalidArguments, Message: `FilterOperator must be AND, OR or NOT.`}
	}
}

// filterCondition ANDs every property of one condition object into a single
// group (EmailFilterCompiler.php:90-103).
func filterCondition(node map[string]json.RawMessage, p *placeholders) (string, error) {
	if len(node) == 0 {
		return "TRUE", nil
	}

	// The properties are ANDed, so their order cannot change which rows match;
	// it is fixed here only so the statement text is the same on every run.
	properties := make([]string, 0, len(node))
	for property := range node {
		properties = append(properties, property)
	}
	sort.Strings(properties)

	parts := make([]string, 0, len(properties))
	for _, property := range properties {
		part, err := filterProperty(property, node[property], p)
		if err != nil {
			return "", err
		}
		parts = append(parts, part)
	}

	return "(" + strings.Join(parts, " AND ") + ")", nil
}

// filterProperty compiles one condition, or refuses it. A condition the port
// cannot honour is refused rather than dropped, because a filter that is
// quietly ignored returns too many Emails and a client cannot tell
// (EmailFilterCompiler.php:127-173).
//
// Every column named here is one the frozen schema has:
//
//   - inMailbox reads message_location, the table this port files a message
//     into, with message.mailbox_id as the arrival fallback for a row the
//     importer wrote without a location (folder_membership.go:14-22). PHP
//     reads message_label there instead, and the two agree because
//     LabelChangePropagator keeps them in step.
//   - hasKeyword reads the two keyword columns and the flags mirror, the same
//     split Email/set writes (EmailFilterCompiler.php:509-551).
//   - from, to, subject and body are ILIKE, as in the reference
//     (EmailFilterCompiler.php:592-606, :725-734).
func filterProperty(property string, value json.RawMessage, p *placeholders) (string, error) {
	switch property {
	case "text":
		// A non-empty string, matched against the column by a real stemmed
		// search: websearch_to_tsquery and the 'english' configuration have to
		// be the ones the trigger used, or the tokens never line up
		// (EmailFilterCompiler.php:585-587).
		var text string
		if isNullish(value) || json.Unmarshal(value, &text) != nil || strings.TrimSpace(text) == "" {
			return "", &QueryError{Code: CodeInvalidArguments, Message: `"text" must be a non-empty string.`}
		}

		return "m.search_vector @@ websearch_to_tsquery('english', " + p.bind(text) + ")", nil
	case "inMailbox":
		mailboxID, ok := intish(value)
		if !ok {
			return "", &QueryError{Code: CodeInvalidArguments, Message: `"inMailbox" must be a Mailbox id.`}
		}

		name := p.bind(mailboxID)
		return fmt.Sprintf(`((EXISTS (SELECT 1 FROM message_location ml WHERE ml.message_id = m.id AND ml.mailbox_id = %[1]s)) OR (m.mailbox_id = %[1]s AND NOT EXISTS (SELECT 1 FROM message_location ml2 WHERE ml2.message_id = m.id)))`, name), nil
	case "hasKeyword":
		return keywordSQL("hasKeyword", value, true, p)
	case "notKeyword":
		return keywordSQL("notKeyword", value, false, p)
	case "before":
		return dateBoundSQL("before", "<", value, p)
	case "after":
		return dateBoundSQL("after", ">=", value, p)
	case "minSize":
		return sizeBoundSQL("minSize", ">=", value, p)
	case "maxSize":
		return sizeBoundSQL("maxSize", "<", value, p)
	case "from":
		// The sender's address or the name they chose: a client searching for
		// "alice" means both (EmailFilterCompiler.php:592-606).
		return likeSQL("Text", value, p, "m.from_address", "m.from_name")
	case "subject":
		return likeSQL("Text", value, p, "m.subject")
	case "body":
		// Both: an HTML-only message's words are in body_html_text (#477).
		return likeSQL("Text", value, p, "m.body_text", "m.body_html_text")
	case "to":
		return likeSQL("Address", value, p, "m.to_addresses::text")
	case "cc":
		return likeSQL("Address", value, p, "m.cc_addresses::text")
	case "bcc":
		return likeSQL("Address", value, p, "m.bcc_addresses::text")
	default:
		return "", &QueryError{
			Code:    CodeUnsupportedFilter,
			Message: `Filter condition "` + property + `" is not supported.`,
		}
	}
}

// keywordColumns are the keywords the frozen schema gives a timestamp of their
// own (EmailFilterCompiler.php:32-35).
var keywordColumns = map[string]string{
	"$seen":    "m.seen_at",
	"$flagged": "m.starred_at",
}

// keywordFlags are the keywords the flags mirror holds, spelled as the IMAP
// server sends them (src/Domain/Enum/Mail/MessageFlag.php). Each value is a
// JSON array of one flag, which is what the containment test binds.
var keywordFlags = map[string]string{
	"$draft":    `["\\Draft"]`,
	"$answered": `["\\Answered"]`,
}

// keywordSQL compiles hasKeyword and notKeyword. A keyword the port cannot
// answer is unsupportedFilter: the client asked for a condition this server has
// no column for, which is not the same as a bad value.
func keywordSQL(property string, value json.RawMessage, present bool, p *placeholders) (string, error) {
	var keyword string
	if isNullish(value) || json.Unmarshal(value, &keyword) != nil || keyword == "" {
		return "", &QueryError{Code: CodeInvalidArguments, Message: `"` + property + `" must be a non-empty string.`}
	}

	if column, ok := keywordColumns[keyword]; ok {
		if present {
			return column + " IS NOT NULL", nil
		}
		return column + " IS NULL", nil
	}

	flags, ok := keywordFlags[keyword]
	if !ok {
		return "", &QueryError{Code: CodeUnsupportedFilter, Message: `Keyword "` + keyword + `" is not supported.`}
	}

	// Bound as text rather than built into the statement: the keyword comes
	// from the client, and the cast is what makes it a jsonb containment.
	containment := "m.flags::jsonb @> " + p.bind(flags) + "::jsonb"
	if present {
		return containment, nil
	}
	return "NOT " + containment, nil
}

// dateBoundSQL compiles before and after over received_at, which is the column
// the reference compares (EmailFilterCompiler.php:478-493). A UTCDate is
// RFC 3339, and a bare date is the same thing at midnight.
func dateBoundSQL(property, comparison string, value json.RawMessage, p *placeholders) (string, error) {
	var text string
	if isNullish(value) || json.Unmarshal(value, &text) != nil {
		return "", &QueryError{Code: CodeInvalidArguments, Message: `Date filters must be UTCDate strings.`}
	}

	when, ok := parseUTCDate(text)
	if !ok {
		return "", &QueryError{Code: CodeInvalidArguments, Message: `"` + text + `" is not a valid UTCDate.`}
	}

	return "m.received_at " + comparison + " " + p.bind(when), nil
}

// dateLayouts are the UTCDate spellings this port accepts: the RFC 8621 form
// with and without fractional seconds, and a bare date, which is what a client
// sends for "before today".
var dateLayouts = []string{time.RFC3339, "2006-01-02T15:04:05.999999999Z07:00", "2006-01-02"}

// parseUTCDate reads a UTCDate and normalises it to UTC.
func parseUTCDate(text string) (time.Time, bool) {
	for _, layout := range dateLayouts {
		if parsed, err := time.Parse(layout, text); err == nil {
			return parsed.UTC(), true
		}
	}
	return time.Time{}, false
}

// sizeBoundSQL compiles minSize and maxSize. The value must be an integer
// literal, as PHP's is_int() requires (EmailFilterCompiler.php:498-507).
func sizeBoundSQL(property, comparison string, value json.RawMessage, p *placeholders) (string, error) {
	var size int
	if isNullish(value) || json.Unmarshal(value, &size) != nil {
		return "", &QueryError{Code: CodeInvalidArguments, Message: `Size filters must be integers.`}
	}

	return "m.size " + comparison + " " + p.bind(size), nil
}

// likeSQL compiles a case-insensitive contains over one or more columns, which
// is what the reference does for every text condition. The needle is escaped so
// a client searching for "50%" does not match every row.
func likeSQL(kind string, value json.RawMessage, p *placeholders, columns ...string) (string, error) {
	var text string
	if isNullish(value) || json.Unmarshal(value, &text) != nil || text == "" {
		return "", &QueryError{Code: CodeInvalidArguments, Message: kind + " filters must be non-empty strings."}
	}

	name := p.bind("%" + escapeLike(text) + "%")
	parts := make([]string, 0, len(columns))
	for _, column := range columns {
		parts = append(parts, column+" ILIKE "+name)
	}

	return "(" + strings.Join(parts, " OR ") + ")", nil
}

// escapeLike makes a search term literal: the three characters LIKE reads as
// wildcards are escaped with the default escape character, the backslash
// (EmailFilterCompiler.php:736-739).
func escapeLike(value string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(value)
}

// intish reads a JMAP id, which a client sends as a string, and a JSON integer,
// which a hand-written request may send instead (EmailFilterCompiler.php:741-752).
func intish(raw json.RawMessage) (int32, bool) {
	if isNullish(raw) {
		return 0, false
	}

	var text string
	if json.Unmarshal(raw, &text) == nil {
		number, err := strconv.ParseInt(text, 10, 32)
		if err != nil {
			return 0, false
		}
		return int32(number), true
	}

	var number json.Number
	if json.Unmarshal(raw, &number) != nil {
		return 0, false
	}
	value, err := strconv.ParseInt(number.String(), 10, 32)
	if err != nil {
		return 0, false
	}
	return int32(value), true
}

// sortable maps a JMAP sort property to its SQL expression
// (EmailQueryRunner.php:26-37). `pinned` is a plMail extension whose expression
// reaches into the conversation pin rules (MessageThreadPinRepository.php:48-51)
// and lands with the pins slice; until then it is refused like any other
// property this map does not name.
var sortable = map[string]string{
	"receivedAt": "m.received_at",
	"sentAt":     "m.sent_at",
	"size":       "m.size",
	"subject":    "m.subject",
	"from":       "m.from_address",
	"to":         "m.to_addresses::text",
}

// orderBySQL builds the ORDER BY. An absent or empty sort is the reference's
// own default, newest received first, and every order ends with m.id DESC so
// paging stays stable when the sort keys tie (EmailQueryRunner.php:84-124).
func orderBySQL(sorts []MessageSort) (string, error) {
	if len(sorts) == 0 {
		return "m.received_at DESC NULLS LAST, m.id DESC", nil
	}

	parts := make([]string, 0, len(sorts)+1)
	for _, clause := range sorts {
		column, ok := sortable[clause.Property]
		if !ok {
			return "", &QueryError{
				Code:    CodeUnsupportedSort,
				Message: `Cannot sort on "` + clause.Property + `".`,
			}
		}

		direction := "ASC"
		if clause.Descending {
			direction = "DESC"
		}
		parts = append(parts, column+" "+direction+" NULLS LAST")
	}
	parts = append(parts, "m.id DESC")

	return strings.Join(parts, ", "), nil
}
