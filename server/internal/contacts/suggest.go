package contacts

import (
	"context"
	"sort"
	"strings"

	"github.com/muava12/pl_mail/server/internal/store"
)

// Suggestion is one address the composer may offer: who it is and which address
// it is. It is what /api/contacts/autocomplete answers with.
type Suggestion struct {
	ContactID int32  `json:"contactId"`
	Name      string `json:"name"`
	Email     string `json:"email"`
}

// SuggestStore is the one read this type needs: the contact family of the frozen
// schema, read by internal/store.
type SuggestStore interface {
	ContactSuggestions(ctx context.Context, owner int32, needle string, limit int) ([]store.ContactAddress, error)
}

// Reader answers the composer's autocomplete from the frozen contact tables.
type Reader struct {
	store SuggestStore
}

// NewReader wraps a store.
func NewReader(s SuggestStore) *Reader { return &Reader{store: s} }

// suggestLimit is what one keystroke returns. The menu is short by design; the
// composer never shows more than a handful of rows.
const suggestLimit = 8

// Suggest returns the addresses that match q, best first.
//
// The store answers a superset: every email or name containing the typed text,
// capped so a broad query cannot read a whole address book. Rank then orders that
// superset, because the ordering rules (exact address, then name, then prefix,
// then substring) belong to the product and not to the index.
func (r *Reader) Suggest(ctx context.Context, owner int32, q string) ([]Suggestion, error) {
	q = strings.TrimSpace(q)
	if q == "" || owner == 0 {
		return []Suggestion{}, nil
	}

	found, err := r.store.ContactSuggestions(ctx, owner, q, suggestLimit*8)
	if err != nil {
		return nil, err
	}
	candidates := make([]Suggestion, 0, len(found))
	for _, a := range found {
		candidates = append(candidates, Suggestion{ContactID: a.ContactID, Name: a.Name, Email: a.Email})
	}
	return Rank(candidates, q, suggestLimit), nil
}

// Rank orders the candidates by how well each answers the typed text and cuts the
// list to limit. It is pure, so a unit test proves the ordering without a
// database.
//
// The tiers are the product's rule, not a heuristic:
//
//	0  the whole address typed (the person means that exact recipient)
//	1  the whole display name typed
//	2  the address starts with the text
//	3  a word of the name starts with the text
//	4  the address or the name contains the text somewhere
//
// Ties keep the order the query gave, which is by name, so the same query answers
// the same list twice.
func Rank(candidates []Suggestion, q string, limit int) []Suggestion {
	type scored struct {
		suggestion Suggestion
		tier       int
	}
	needle := strings.ToLower(strings.TrimSpace(q))
	if needle == "" {
		// An empty prefix would match every row, which is not a suggestion.
		return []Suggestion{}
	}
	out := make([]scored, 0, len(candidates))
	seen := map[string]bool{}

	for _, c := range candidates {
		email := strings.ToLower(c.Email)
		name := strings.ToLower(c.Name)
		key := email + "\x00" + name
		if seen[key] {
			continue
		}

		tier, ok := tierOf(email, name, needle)
		if !ok {
			continue
		}
		seen[key] = true
		out = append(out, scored{suggestion: c, tier: tier})
	}

	sort.SliceStable(out, func(i, j int) bool { return out[i].tier < out[j].tier })

	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	ranked := make([]Suggestion, len(out))
	for i, s := range out {
		ranked[i] = s.suggestion
	}
	return ranked
}

// tierOf places one candidate. ok is false when neither field contains the text,
// which the database already ruled out but a caller of Rank may not have.
func tierOf(email, name, needle string) (tier int, ok bool) {
	switch {
	case email == needle:
		return 0, true
	case name == needle:
		return 1, true
	case strings.HasPrefix(email, needle):
		return 2, true
	case wordPrefix(name, needle):
		return 3, true
	case strings.Contains(email, needle), strings.Contains(name, needle):
		return 4, true
	}
	return 0, false
}

// wordPrefix reports whether any word of name starts with needle. The reference
// matches the start of a name word, so typing "ada" finds "Ada Lovelace" and
// "Grace Ada" but not "Gradam".
func wordPrefix(name, needle string) bool {
	if needle == "" {
		return false
	}
	for _, field := range strings.FieldsFunc(name, func(r rune) bool {
		return !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9')
	}) {
		if strings.HasPrefix(field, needle) {
			return true
		}
	}
	return false
}
