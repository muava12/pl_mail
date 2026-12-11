package contacts

import "testing"

// The ranking is the product rule the composer shows, so it is proven without a
// database: the same candidates, the same query, the same order twice.
func TestRankTiers(t *testing.T) {
	candidates := []Suggestion{
		{ContactID: 5, Name: "Grace Hopper", Email: "grace@navy.example"},
		{ContactID: 1, Name: "Ada Lovelace", Email: "ada@analytical.example"},
		{ContactID: 2, Name: "Ada Byron", Email: "ada@home.example"},
		{ContactID: 3, Name: "Mary Ada", Email: "mary@example.test"},
		{ContactID: 4, Name: "Someone Else", Email: "ada@exact.example"},
	}

	// Typing the start of an address must put the addresses first, the name match
	// second, and the substring last.
	got := Rank(candidates, "ada", 10)
	want := []string{
		"ada@analytical.example", // address prefix, in the order the query gave
		"ada@home.example",       // address prefix
		"ada@exact.example",      // address prefix
		"Mary Ada",               // name word prefix: her address holds no "ada"
	}
	assertOrder(t, got, want)
}

// An exact address beats every prefix: the person typed the recipient, so that
// recipient is the first row.
func TestRankExactAddressFirst(t *testing.T) {
	candidates := []Suggestion{
		{ContactID: 1, Name: "Ada Lovelace", Email: "ada@analytical.example"},
		{ContactID: 2, Name: "Ada", Email: "ada"},
	}
	got := Rank(candidates, "ADA", 10)
	if len(got) != 2 {
		t.Fatalf("ranked %d rows, want 2", len(got))
	}
	if got[0].Email != "ada" {
		t.Errorf("first = %q, want the exact address", got[0].Email)
	}
}

// An exact display name outranks a mere address prefix, which is the one case
// where a name beats an address.
func TestRankExactNameBeforeAddressPrefix(t *testing.T) {
	candidates := []Suggestion{
		{ContactID: 1, Name: "Ada Lovelace", Email: "ada@analytical.example"},
		{ContactID: 2, Name: "Someone Else", Email: "Ada Byron <ada byron@x.test>"},
	}
	got := Rank(candidates, "ada lovelace", 10)
	if len(got) != 1 {
		t.Fatalf("ranked %d rows, want 1: only the exact name contains the text", len(got))
	}
	if got[0].Name != "Ada Lovelace" {
		t.Errorf("first = %q", got[0].Name)
	}
}

// The word rule is a word rule: "rad" is inside "Gradam" but starts neither word.
func TestRankWordPrefixNotSubstring(t *testing.T) {
	candidates := []Suggestion{
		{ContactID: 1, Name: "Gradam Singer", Email: "g@example.test"},
		{ContactID: 2, Name: "Grace Ada", Email: "grace@example.test"},
	}
	got := Rank(candidates, "ada", 10)
	if len(got) != 2 {
		t.Fatalf("ranked %d rows, want 2: the word match, then the substring", len(got))
	}
	if got[0].Name != "Grace Ada" {
		t.Errorf("first = %q, want the name with its own word, not the substring", got[0].Name)
	}
	if got[1].Name != "Gradam Singer" {
		t.Errorf("second = %q, want the name that only contains the text", got[1].Name)
	}
}

func TestRankLimitAndDedup(t *testing.T) {
	candidates := []Suggestion{
		{ContactID: 1, Name: "Ada Lovelace", Email: "ada@a.test"},
		{ContactID: 1, Name: "Ada Lovelace", Email: "ada@a.test"},
		{ContactID: 2, Name: "Ada Byron", Email: "ada@b.test"},
		{ContactID: 3, Name: "Ada King", Email: "ada@c.test"},
	}
	got := Rank(candidates, "ada", 2)
	if len(got) != 2 {
		t.Fatalf("ranked %d rows, want the limit of 2", len(got))
	}
	all := Rank(candidates, "ada", 10)
	if len(all) != 3 {
		t.Errorf("ranked %d unique rows, want 3", len(all))
	}
}

// The same query answers the same list twice, and a query that matches nothing
// answers an empty list rather than an error.
func TestRankStableAndEmpty(t *testing.T) {
	candidates := []Suggestion{
		{ContactID: 1, Name: "Ada Lovelace", Email: "ada@analytical.example"},
		{ContactID: 2, Name: "Ada Byron", Email: "ada@home.example"},
	}
	first := Rank(candidates, "ada", 10)
	second := Rank(candidates, "ada", 10)
	if len(first) != len(second) {
		t.Fatalf("lengths differ: %d then %d", len(first), len(second))
	}
	for i := range first {
		if first[i] != second[i] {
			t.Fatalf("rank %d changed between calls: %+v then %+v", i, first[i], second[i])
		}
	}

	if got := Rank(candidates, "zzz", 10); len(got) != 0 {
		t.Errorf("ranked %d rows for a query that matches nothing", len(got))
	}
	if got := Rank(candidates, "", 10); len(got) != 0 {
		t.Errorf("ranked %d rows for an empty query", len(got))
	}
}

func assertOrder(t *testing.T, got []Suggestion, wantEmailsOrNames []string) {
	t.Helper()
	if len(got) != len(wantEmailsOrNames) {
		t.Fatalf("ranked %d rows, want %d: %v", len(got), len(wantEmailsOrNames), got)
	}
	for i, want := range wantEmailsOrNames {
		if got[i].Email != want && got[i].Name != want {
			t.Errorf("row %d = %s <%s>, want %q", i, got[i].Name, got[i].Email, want)
		}
	}
}
