package store

import (
	"encoding/json"
	"errors"
	"testing"
)

// These cases pin the SQL text and the bound values, because that text is the
// behaviour: the rows a query returns are decided by the predicate and the
// ORDER BY, not by anything Go does with them afterwards.

func compile(t *testing.T, filter string) (string, []any) {
	t.Helper()

	bound := &placeholders{}
	predicate, err := messageFilterSQL(json.RawMessage(filter), bound)
	if err != nil {
		t.Fatalf("messageFilterSQL(%s) errored: %v", filter, err)
	}

	return predicate, bound.values
}

func TestMessageFilterSQLCompilesText(t *testing.T) {
	cases := []struct {
		name    string
		filter  string
		want    string
		wantArg []any
	}{
		{
			name:    "one text condition",
			filter:  `{"text":"invoice 2026"}`,
			want:    `(m.search_vector @@ websearch_to_tsquery('english', $1))`,
			wantArg: []any{"invoice 2026"},
		},
		{
			name:    "an empty condition matches everything",
			filter:  `{}`,
			want:    "TRUE",
			wantArg: nil,
		},
		{
			name:    "two text conditions in one object are ANDed",
			filter:  `{"text":"invoice"}`,
			want:    `(m.search_vector @@ websearch_to_tsquery('english', $1))`,
			wantArg: []any{"invoice"},
		},
		{
			name:    "an AND group",
			filter:  `{"operator":"AND","conditions":[{"text":"invoice"},{"text":"2026"}]}`,
			want:    `((m.search_vector @@ websearch_to_tsquery('english', $1)) AND (m.search_vector @@ websearch_to_tsquery('english', $2)))`,
			wantArg: []any{"invoice", "2026"},
		},
		{
			name:    "an OR group",
			filter:  `{"operator":"OR","conditions":[{"text":"invoice"},{"text":"receipt"}]}`,
			want:    `((m.search_vector @@ websearch_to_tsquery('english', $1)) OR (m.search_vector @@ websearch_to_tsquery('english', $2)))`,
			wantArg: []any{"invoice", "receipt"},
		},
		{
			name:    "NOT negates the OR of its group, not each condition",
			filter:  `{"operator":"NOT","conditions":[{"text":"invoice"},{"text":"receipt"}]}`,
			want:    `NOT ((m.search_vector @@ websearch_to_tsquery('english', $1)) OR (m.search_vector @@ websearch_to_tsquery('english', $2)))`,
			wantArg: []any{"invoice", "receipt"},
		},
		{
			name:    "a nested group keeps its shape",
			filter:  `{"operator":"AND","conditions":[{"text":"invoice"},{"operator":"NOT","conditions":[{"text":"draft"}]}]}`,
			want:    `((m.search_vector @@ websearch_to_tsquery('english', $1)) AND NOT ((m.search_vector @@ websearch_to_tsquery('english', $2))))`,
			wantArg: []any{"invoice", "draft"},
		},
		{
			name:    "the text is bound as sent, surrounding space included",
			filter:  `{"text":"  invoice  "}`,
			want:    `(m.search_vector @@ websearch_to_tsquery('english', $1))`,
			wantArg: []any{"  invoice  "},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			predicate, values := compile(t, tc.filter)

			if predicate != tc.want {
				t.Errorf("predicate = %s, want %s", predicate, tc.want)
			}
			if len(values) != len(tc.wantArg) {
				t.Fatalf("bounds = %v, want %v", values, tc.wantArg)
			}
			for i := range values {
				if values[i] != tc.wantArg[i] {
					t.Errorf("bound %d = %v, want %v", i, values[i], tc.wantArg[i])
				}
			}
		})
	}
}

func TestMessageFilterSQLRejects(t *testing.T) {
	cases := []struct {
		name    string
		filter  string
		code    string
		message string
	}{
		{
			name:    "a condition this port has no column for",
			filter:  `{"filename":"invoice.pdf"}`,
			code:    CodeUnsupportedFilter,
			message: `Filter condition "filename" is not supported.`,
		},
		{
			name:    "an empty text",
			filter:  `{"text":""}`,
			code:    CodeInvalidArguments,
			message: `"text" must be a non-empty string.`,
		},
		{
			name:    "a text that is only space",
			filter:  `{"text":"   "}`,
			code:    CodeInvalidArguments,
			message: `"text" must be a non-empty string.`,
		},
		{
			name:    "a text that is not a string",
			filter:  `{"text":7}`,
			code:    CodeInvalidArguments,
			message: `"text" must be a non-empty string.`,
		},
		{
			name:    "an operator with no conditions",
			filter:  `{"operator":"AND"}`,
			code:    CodeInvalidArguments,
			message: `A FilterOperator requires a non-empty "conditions" array.`,
		},
		{
			name:    "an operator with an empty conditions array",
			filter:  `{"operator":"AND","conditions":[]}`,
			code:    CodeInvalidArguments,
			message: `A FilterOperator requires a non-empty "conditions" array.`,
		},
		{
			name:    "a condition entry that is not an object",
			filter:  `{"operator":"AND","conditions":["invoice"]}`,
			code:    CodeInvalidArguments,
			message: `Each entry in "conditions" must be an object.`,
		},
		{
			name:    "an operator the reference does not have",
			filter:  `{"operator":"XOR","conditions":[{"text":"invoice"}]}`,
			code:    CodeInvalidArguments,
			message: `FilterOperator must be AND, OR or NOT.`,
		},
		{
			name:    "a filter that is a list, which the envelope let through",
			filter:  `[]`,
			code:    CodeInvalidArguments,
			message: `"filter" must be an object or null.`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := messageFilterSQL(json.RawMessage(tc.filter), &placeholders{})
			if err == nil {
				t.Fatalf("messageFilterSQL(%s) accepted the filter, want %s", tc.filter, tc.code)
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

// A group with two faults reports the child's fault first: the reference walks
// the conditions before it judges the operator name.
func TestMessageFilterSQLReportsTheChildFaultFirst(t *testing.T) {
	_, err := messageFilterSQL(json.RawMessage(`{"operator":"XOR","conditions":[{"filename":"a.pdf"}]}`), &placeholders{})
	if err == nil {
		t.Fatal("the filter was accepted")
	}

	var queryErr *QueryError
	if !errors.As(err, &queryErr) {
		t.Fatalf("error %v is not a *QueryError", err)
	}
	if queryErr.Code != CodeUnsupportedFilter {
		t.Errorf("code = %q, want %q", queryErr.Code, CodeUnsupportedFilter)
	}
}

func TestOrderBySQL(t *testing.T) {
	cases := []struct {
		name  string
		sorts []MessageSort
		want  string
	}{
		{
			name: "no sort uses the reference's default",
			want: "m.received_at DESC NULLS LAST, m.id DESC",
		},
		{
			name:  "a comparator without a direction sorts ascending",
			sorts: []MessageSort{{Property: "receivedAt"}},
			want:  "m.received_at ASC NULLS LAST, m.id DESC",
		},
		{
			name:  "a descending comparator",
			sorts: []MessageSort{{Property: "receivedAt", Descending: true}},
			want:  "m.received_at DESC NULLS LAST, m.id DESC",
		},
		{
			name:  "two comparators keep their order",
			sorts: []MessageSort{{Property: "subject"}, {Property: "size", Descending: true}},
			want:  "m.subject ASC NULLS LAST, m.size DESC NULLS LAST, m.id DESC",
		},
		{
			name:  "to compares the json column as text",
			sorts: []MessageSort{{Property: "to"}},
			want:  "m.to_addresses::text ASC NULLS LAST, m.id DESC",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := orderBySQL(tc.sorts)
			if err != nil {
				t.Fatalf("orderBySQL errored: %v", err)
			}
			if got != tc.want {
				t.Errorf("order by = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestOrderBySQLRejectsAnUnknownProperty(t *testing.T) {
	cases := []string{"pinned", "subjectPattern", ""}

	for _, property := range cases {
		t.Run(property, func(t *testing.T) {
			_, err := orderBySQL([]MessageSort{{Property: property}})
			if err == nil {
				t.Fatalf("orderBySQL(%q) accepted the property", property)
			}

			var queryErr *QueryError
			if !errors.As(err, &queryErr) {
				t.Fatalf("error %v is not a *QueryError", err)
			}
			if queryErr.Code != CodeUnsupportedSort {
				t.Errorf("code = %q, want %q", queryErr.Code, CodeUnsupportedSort)
			}
			if want := `Cannot sort on "` + property + `".`; queryErr.Message != want {
				t.Errorf("message = %q, want %q", queryErr.Message, want)
			}
		})
	}
}

// The WHERE and the COUNT share the account and filter placeholders; the window
// adds its own. Numbering them here keeps the two statements from drifting.
func TestPlaceholdersNumberInOrder(t *testing.T) {
	bound := &placeholders{}

	if got := bound.bind(3); got != "$1" {
		t.Errorf("first placeholder = %s, want $1", got)
	}
	if got := bound.bind("invoice"); got != "$2" {
		t.Errorf("second placeholder = %s, want $2", got)
	}

	predicate, err := messageFilterSQL(json.RawMessage(`{"text":"invoice"}`), bound)
	if err != nil {
		t.Fatalf("messageFilterSQL errored: %v", err)
	}
	if want := `(m.search_vector @@ websearch_to_tsquery('english', $3))`; predicate != want {
		t.Errorf("predicate = %s, want %s", predicate, want)
	}
}
