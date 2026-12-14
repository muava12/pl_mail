package store

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

// Email/query's filter conditions, one property at a time. What a client gets
// back is decided by this text and these bound values, so they are pinned here
// the way TestMessageFilterSQLCompilesText pins the tree around them.
//
// The reference is src/Jmap/Query/EmailFilterCompiler.php:127-173. Where the
// port differs it is because the schema it reads differs: inMailbox names a
// mailbox id here and a label-binding id there, and this port files a message in
// message_location (folder_membership.go:14-22).

func compileProperty(t *testing.T, property, value string) (string, []any) {
	t.Helper()

	bound := &placeholders{}
	predicate, err := filterProperty(property, json.RawMessage(value), bound)
	if err != nil {
		t.Fatalf("filterProperty(%s, %s) errored: %v", property, value, err)
	}
	return predicate, bound.values
}

func TestFilterPropertyCompilesEachCondition(t *testing.T) {
	cases := []struct {
		property string
		value    string
		want     string
		wantArgs []any
	}{
		{
			property: "inMailbox",
			value:    `"12"`,
			want: `((EXISTS (SELECT 1 FROM message_location ml WHERE ml.message_id = m.id AND ml.mailbox_id = $1)) OR` +
				` (m.mailbox_id = $1 AND NOT EXISTS (SELECT 1 FROM message_location ml2 WHERE ml2.message_id = m.id)))`,
			wantArgs: []any{int32(12)},
		},
		{
			// A hand-written request may send the id as a number.
			property: "inMailbox",
			value:    `12`,
			want: `((EXISTS (SELECT 1 FROM message_location ml WHERE ml.message_id = m.id AND ml.mailbox_id = $1)) OR` +
				` (m.mailbox_id = $1 AND NOT EXISTS (SELECT 1 FROM message_location ml2 WHERE ml2.message_id = m.id)))`,
			wantArgs: []any{int32(12)},
		},
		{
			property: "hasKeyword",
			value:    `"$seen"`,
			want:     "m.seen_at IS NOT NULL",
		},
		{
			property: "notKeyword",
			value:    `"$seen"`,
			want:     "m.seen_at IS NULL",
		},
		{
			property: "hasKeyword",
			value:    `"$flagged"`,
			want:     "m.starred_at IS NOT NULL",
		},
		{
			// $draft has no column of its own: it lives in the IMAP mirror.
			property: "hasKeyword",
			value:    `"$draft"`,
			want:     "m.flags::jsonb @> $1::jsonb",
			wantArgs: []any{`["\\Draft"]`},
		},
		{
			property: "notKeyword",
			value:    `"$answered"`,
			want:     "NOT m.flags::jsonb @> $1::jsonb",
			wantArgs: []any{`["\\Answered"]`},
		},
		{
			property: "before",
			value:    `"2026-10-02T00:00:00Z"`,
			want:     "m.received_at < $1",
			wantArgs: []any{time.Date(2026, 10, 2, 0, 0, 0, 0, time.UTC)},
		},
		{
			property: "after",
			value:    `"2026-10-02T09:30:00+02:00"`,
			want:     "m.received_at >= $1",
			wantArgs: []any{time.Date(2026, 10, 2, 7, 30, 0, 0, time.UTC)},
		},
		{
			// A bare date is midnight, which is what "before today" means.
			property: "before",
			value:    `"2026-10-02"`,
			want:     "m.received_at < $1",
			wantArgs: []any{time.Date(2026, 10, 2, 0, 0, 0, 0, time.UTC)},
		},
		{
			property: "minSize",
			value:    `3000`,
			want:     "m.size >= $1",
			wantArgs: []any{3000},
		},
		{
			property: "maxSize",
			value:    `3000`,
			want:     "m.size < $1",
			wantArgs: []any{3000},
		},
		{
			property: "from",
			value:    `"Alice"`,
			want:     "(m.from_address ILIKE $1 OR m.from_name ILIKE $1)",
			wantArgs: []any{"%Alice%"},
		},
		{
			property: "to",
			value:    `"bob@example.com"`,
			want:     "(m.to_addresses::text ILIKE $1)",
			wantArgs: []any{"%bob@example.com%"},
		},
		{
			property: "cc",
			value:    `"carol"`,
			want:     "(m.cc_addresses::text ILIKE $1)",
			wantArgs: []any{"%carol%"},
		},
		{
			property: "subject",
			value:    `"quarterly"`,
			want:     "(m.subject ILIKE $1)",
			wantArgs: []any{"%quarterly%"},
		},
		{
			// Both body columns: an HTML-only message's words are in the second.
			property: "body",
			value:    `"friday"`,
			want:     "(m.body_text ILIKE $1 OR m.body_html_text ILIKE $1)",
			wantArgs: []any{"%friday%"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.property+" "+tc.value, func(t *testing.T) {
			predicate, values := compileProperty(t, tc.property, tc.value)

			if predicate != tc.want {
				t.Errorf("predicate = %s, want %s", predicate, tc.want)
			}
			if len(values) != len(tc.wantArgs) {
				t.Fatalf("bounds = %v, want %v", values, tc.wantArgs)
			}
			for i := range values {
				if values[i] != tc.wantArgs[i] {
					t.Errorf("bound %d = %#v, want %#v", i, values[i], tc.wantArgs[i])
				}
			}
		})
	}
}

// A text condition escapes the three characters LIKE reads as wildcards, so a
// search for "50%" does not match every message.
func TestFilterPropertyEscapesTheWildcards(t *testing.T) {
	predicate, values := compileProperty(t, "subject", `"50%_off\\"`)

	if predicate != "(m.subject ILIKE $1)" {
		t.Errorf("predicate = %s", predicate)
	}
	if len(values) != 1 || values[0] != `%50\%\_off\\%` {
		t.Errorf("bound = %#v, want the escaped needle", values)
	}
}

func TestFilterPropertyRejects(t *testing.T) {
	cases := []struct {
		name     string
		property string
		value    string
		code     string
		message  string
	}{
		{
			name:     "a condition this port has no column for",
			property: "header",
			value:    `[{"name":"X-Spam"}]`,
			code:     CodeUnsupportedFilter,
			message:  `Filter condition "header" is not supported.`,
		},
		{
			name:     "a mailbox id that is not a number",
			property: "inMailbox",
			value:    `"inbox"`,
			code:     CodeInvalidArguments,
			message:  `"inMailbox" must be a Mailbox id.`,
		},
		{
			name:     "a mailbox id that is missing",
			property: "inMailbox",
			value:    `null`,
			code:     CodeInvalidArguments,
			message:  `"inMailbox" must be a Mailbox id.`,
		},
		{
			name:     "a keyword with no column and no flag",
			property: "hasKeyword",
			value:    `"$pinned"`,
			code:     CodeUnsupportedFilter,
			message:  `Keyword "$pinned" is not supported.`,
		},
		{
			name:     "a keyword that is not a string",
			property: "hasKeyword",
			value:    `7`,
			code:     CodeInvalidArguments,
			message:  `"hasKeyword" must be a non-empty string.`,
		},
		{
			name:     "a date that is not a date",
			property: "before",
			value:    `"yesterday"`,
			code:     CodeInvalidArguments,
			message:  `"yesterday" is not a valid UTCDate.`,
		},
		{
			name:     "a date that is not a string",
			property: "after",
			value:    `20261002`,
			code:     CodeInvalidArguments,
			message:  `Date filters must be UTCDate strings.`,
		},
		{
			name:     "a size that is not an integer",
			property: "minSize",
			value:    `"big"`,
			code:     CodeInvalidArguments,
			message:  `Size filters must be integers.`,
		},
		{
			name:     "a size with a fraction",
			property: "minSize",
			value:    `1.5`,
			code:     CodeInvalidArguments,
			message:  `Size filters must be integers.`,
		},
		{
			name:     "an empty text condition",
			property: "from",
			value:    `""`,
			code:     CodeInvalidArguments,
			message:  `Text filters must be non-empty strings.`,
		},
		{
			name:     "an address condition that is not a string",
			property: "to",
			value:    `7`,
			code:     CodeInvalidArguments,
			message:  `Address filters must be non-empty strings.`,
		},
		{
			name:     "an empty subject condition",
			property: "subject",
			value:    `""`,
			code:     CodeInvalidArguments,
			message:  `Text filters must be non-empty strings.`,
		},
		{
			name:     "an empty body condition",
			property: "body",
			value:    `""`,
			code:     CodeInvalidArguments,
			message:  `Text filters must be non-empty strings.`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := filterProperty(tc.property, json.RawMessage(tc.value), &placeholders{})
			if err == nil {
				t.Fatalf("filterProperty(%s, %s) accepted the condition", tc.property, tc.value)
			}

			var queryErr *QueryError
			if !errors.As(err, &queryErr) {
				t.Fatalf("error %v is not a *QueryError", err)
			}
			if queryErr.Code != tc.code {
				t.Errorf("code = %q, want %q", queryErr.Code, tc.code)
			}
			if queryErr.Message != tc.message {
				t.Errorf("message = %q, want %q", queryErr.Message, tc.message)
			}
		})
	}
}

// The nine conditions a client needs to list one folder, one keyword, one date
// range or one sender are the ones that are supported; everything else stays a
// refusal rather than a condition quietly dropped.
func TestFilterPropertySupportedConditionsAreTheNine(t *testing.T) {
	supported := []string{
		"text", "inMailbox", "hasKeyword", "before", "after",
		"from", "to", "subject", "body",
	}
	values := map[string]string{
		"text":       `"invoice"`,
		"inMailbox":  `"1"`,
		"hasKeyword": `"$seen"`,
		"before":     `"2026-10-02"`,
		"after":      `"2026-10-02"`,
		"from":       `"alice"`,
		"to":         `"bob"`,
		"subject":    `"invoice"`,
		"body":       `"invoice"`,
	}

	for _, property := range supported {
		if _, err := filterProperty(property, json.RawMessage(values[property]), &placeholders{}); err != nil {
			t.Errorf("filterProperty(%s) refused a supported condition: %v", property, err)
		}
	}
}
