// Package query tests the envelope against the argument sets the reference
// server answers differently, not against this parser's own internals.
package query

import (
	"encoding/json"
	"errors"
	"testing"
)

// parse normalises for the assertions, so a case can state the effective
// window instead of the pointer plumbing.
func parse(t *testing.T, body string) Normalized {
	t.Helper()

	args, err := ParseQueryArgs(json.RawMessage(body))
	if err != nil {
		t.Fatalf("ParseQueryArgs(%s) errored: %v", body, err)
	}

	return args.Normalize()
}

func TestParseQueryArgsAcceptsAWindow(t *testing.T) {
	cases := []struct {
		name string
		body string
		want Normalized
	}{
		{
			name: "empty arguments match every message with the default order",
			body: `{}`,
			want: Normalized{Sort: DefaultSort(), Limit: MaxLimit, CalculateTotal: true},
		},
		{
			name: "a full window is carried through",
			body: `{"filter":{"inMailbox":"mb1"},"sort":[{"property":"subject","isAscending":true}],"collapseThreads":true,"position":2,"limit":10}`,
			want: Normalized{
				Filter:          json.RawMessage(`{"inMailbox":"mb1"}`),
				Sort:            []SortClause{{Property: "subject", IsAscending: true}},
				CollapseThreads: true,
				Position:        2,
				Limit:           10,
				CalculateTotal:  true,
			},
		},
		{
			name: "a sort comparator without isAscending sorts ascending",
			body: `{"sort":[{"property":"receivedAt"}]}`,
			want: Normalized{Sort: []SortClause{{Property: "receivedAt", IsAscending: true}}, Limit: MaxLimit, CalculateTotal: true},
		},
		{
			name: "an empty sort array falls back to the default order",
			body: `{"sort":[]}`,
			want: Normalized{Sort: DefaultSort(), Limit: MaxLimit, CalculateTotal: true},
		},
		{
			name: "a null sort falls back to the default order",
			body: `{"sort":null}`,
			want: Normalized{Sort: DefaultSort(), Limit: MaxLimit, CalculateTotal: true},
		},
		{
			name: "sort entries keep their order",
			body: `{"sort":[{"property":"pinned","isAscending":false},{"property":"receivedAt","isAscending":false}]}`,
			want: Normalized{
				Sort: []SortClause{
					{Property: "pinned", IsAscending: false},
					{Property: "receivedAt", IsAscending: false},
				},
				Limit:          MaxLimit,
				CalculateTotal: true,
			},
		},
		{
			name: "an offset position is kept",
			body: `{"position":1}`,
			want: Normalized{Sort: DefaultSort(), Position: 1, Limit: MaxLimit, CalculateTotal: true},
		},
		{
			name: "limit 0 is honoured, not replaced by the default",
			body: `{"limit":0}`,
			want: Normalized{Sort: DefaultSort(), Limit: 0, CalculateTotal: true},
		},
		{
			name: "limit 500 is kept",
			body: `{"limit":500}`,
			want: Normalized{Sort: DefaultSort(), Limit: 500, CalculateTotal: true},
		},
		{
			name: "limit above the cap is clamped to 500",
			body: `{"limit":5000}`,
			want: Normalized{Sort: DefaultSort(), Limit: 500, CalculateTotal: true},
		},
		{
			name: "a null limit means the cap",
			body: `{"limit":null}`,
			want: Normalized{Sort: DefaultSort(), Limit: MaxLimit, CalculateTotal: true},
		},
		{
			name: "calculateTotal false is kept",
			body: `{"calculateTotal":false}`,
			want: Normalized{Sort: DefaultSort(), Limit: MaxLimit, CalculateTotal: false},
		},
		{
			name: "a null anchor is accepted",
			body: `{"anchor":null}`,
			want: Normalized{Sort: DefaultSort(), Limit: MaxLimit, CalculateTotal: true},
		},
		{
			name: "an empty filter array passes the envelope, as PHP's is_array does",
			body: `{"filter":[]}`,
			want: Normalized{Filter: json.RawMessage(`[]`), Sort: DefaultSort(), Limit: MaxLimit, CalculateTotal: true},
		},
		{
			name: "an unknown comparator key is ignored",
			body: `{"sort":[{"property":"subject","collation":"i;ascii-numeric"}]}`,
			want: Normalized{Sort: []SortClause{{Property: "subject", IsAscending: true}}, Limit: MaxLimit, CalculateTotal: true},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parse(t, tc.body)

			if got.Position != tc.want.Position {
				t.Errorf("position = %d, want %d", got.Position, tc.want.Position)
			}
			if got.Limit != tc.want.Limit {
				t.Errorf("limit = %d, want %d", got.Limit, tc.want.Limit)
			}
			if got.CollapseThreads != tc.want.CollapseThreads {
				t.Errorf("collapseThreads = %v, want %v", got.CollapseThreads, tc.want.CollapseThreads)
			}
			if got.CalculateTotal != tc.want.CalculateTotal {
				t.Errorf("calculateTotal = %v, want %v", got.CalculateTotal, tc.want.CalculateTotal)
			}
			if string(got.Filter) != string(tc.want.Filter) {
				t.Errorf("filter = %s, want %s", got.Filter, tc.want.Filter)
			}
			if len(got.Sort) != len(tc.want.Sort) {
				t.Fatalf("sort = %v, want %v", got.Sort, tc.want.Sort)
			}
			for i := range got.Sort {
				if got.Sort[i] != tc.want.Sort[i] {
					t.Errorf("sort[%d] = %v, want %v", i, got.Sort[i], tc.want.Sort[i])
				}
			}
		})
	}
}

func TestParseQueryArgsRejects(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		code    string
		message string
	}{
		{
			name:    "an anchor",
			body:    `{"anchor":"abc"}`,
			code:    CodeUnsupportedFilter,
			message: `Anchor-based paging is not supported; use "position".`,
		},
		{
			name:    "a negative position",
			body:    `{"position":-1}`,
			code:    CodeInvalidArguments,
			message: `"position" must be a non-negative integer.`,
		},
		{
			name:    "a string position",
			body:    `{"position":"1"}`,
			code:    CodeInvalidArguments,
			message: `"position" must be a non-negative integer.`,
		},
		{
			name:    "a fractional position",
			body:    `{"position":1.0}`,
			code:    CodeInvalidArguments,
			message: `"position" must be a non-negative integer.`,
		},
		{
			name:    "a negative limit",
			body:    `{"limit":-1}`,
			code:    CodeInvalidArguments,
			message: `"limit" must be a non-negative integer or null.`,
		},
		{
			name:    "an exponent limit, which PHP decodes as a float",
			body:    `{"limit":1e3}`,
			code:    CodeInvalidArguments,
			message: `"limit" must be a non-negative integer or null.`,
		},
		{
			name:    "a string filter",
			body:    `{"filter":"inMailbox"}`,
			code:    CodeInvalidArguments,
			message: `"filter" must be an object or null.`,
		},
		{
			name:    "an object sort",
			body:    `{"sort":{"property":"subject"}}`,
			code:    CodeInvalidArguments,
			message: `"sort" must be an array or null.`,
		},
		{
			name:    "a non-boolean collapseThreads",
			body:    `{"collapseThreads":"true"}`,
			code:    CodeInvalidArguments,
			message: `"collapseThreads" must be a boolean.`,
		},
		{
			name:    "a non-boolean calculateTotal",
			body:    `{"calculateTotal":1}`,
			code:    CodeInvalidArguments,
			message: `"calculateTotal" must be a boolean.`,
		},
		{
			name:    "a sort entry that is not an object",
			body:    `{"sort":["subject"]}`,
			code:    CodeInvalidArguments,
			message: `Each "sort" entry must be a Comparator object.`,
		},
		{
			name:    "a comparator without a property",
			body:    `{"sort":[{"isAscending":false}]}`,
			code:    CodeInvalidArguments,
			message: `A Comparator requires a string "property".`,
		},
		{
			name:    "a non-boolean isAscending",
			body:    `{"sort":[{"property":"subject","isAscending":"no"}]}`,
			code:    CodeInvalidArguments,
			message: `"isAscending" must be a boolean.`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseQueryArgs(json.RawMessage(tc.body))
			if err == nil {
				t.Fatalf("ParseQueryArgs(%s) accepted the arguments, want %s", tc.body, tc.code)
			}

			var jmapErr *Error
			if !errors.As(err, &jmapErr) {
				t.Fatalf("error %v is not a *query.Error", err)
			}
			if jmapErr.Code != tc.code {
				t.Errorf("code = %q, want %q", jmapErr.Code, tc.code)
			}
			if jmapErr.Message != tc.message {
				t.Errorf("message = %q, want %q", jmapErr.Message, tc.message)
			}
		})
	}
}

// The envelope is checked before the sort entries, so a call with both faults
// reports the envelope one. This is the reference's order, and clients compare
// the message rather than the code alone.
func TestParseQueryArgsReportsTheFirstFaultInReferenceOrder(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		message string
	}{
		{name: "sort type before position", body: `{"sort":"receivedAt","position":-1}`, message: `"sort" must be an array or null.`},
		{name: "position before limit", body: `{"position":-1,"limit":-1}`, message: `"position" must be a non-negative integer.`},
		{name: "limit before collapseThreads", body: `{"limit":-1,"collapseThreads":1}`, message: `"limit" must be a non-negative integer or null.`},
		{name: "collapseThreads before anchor", body: `{"collapseThreads":1,"anchor":"abc"}`, message: `"collapseThreads" must be a boolean.`},
		{name: "anchor before calculateTotal", body: `{"anchor":"abc","calculateTotal":1}`, message: `Anchor-based paging is not supported; use "position".`},
		{name: "calculateTotal before the sort entries", body: `{"calculateTotal":1,"sort":[{}]}`, message: `"calculateTotal" must be a boolean.`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseQueryArgs(json.RawMessage(tc.body))
			if err == nil {
				t.Fatalf("ParseQueryArgs(%s) accepted the arguments", tc.body)
			}

			var jmapErr *Error
			if !errors.As(err, &jmapErr) {
				t.Fatalf("error %v is not a *query.Error", err)
			}
			if jmapErr.Message != tc.message {
				t.Errorf("message = %q, want %q", jmapErr.Message, tc.message)
			}
		})
	}
}

func TestParseQueryArgsAcceptsAnEmptyArgumentObject(t *testing.T) {
	for _, body := range []string{``, `null`} {
		args, err := ParseQueryArgs(json.RawMessage(body))
		if err != nil {
			t.Fatalf("ParseQueryArgs(%q) errored: %v", body, err)
		}

		got := args.Normalize()
		if got.Limit != MaxLimit || !got.CalculateTotal || len(got.Sort) != len(DefaultSort()) {
			t.Errorf("ParseQueryArgs(%q) normalised to %+v, want the defaults", body, got)
		}
	}
}

// Normalize is what callers rely on, so a second call must not shift the value.
func TestNormalizeIsIdempotent(t *testing.T) {
	args, err := ParseQueryArgs(json.RawMessage(`{"position":3}`))
	if err != nil {
		t.Fatalf("ParseQueryArgs errored: %v", err)
	}

	once := args.Normalize()
	twice := args.Normalize()

	if once.Position != twice.Position || once.Limit != twice.Limit || once.CalculateTotal != twice.CalculateTotal {
		t.Errorf("Normalize is not idempotent: %+v then %+v", once, twice)
	}
}
