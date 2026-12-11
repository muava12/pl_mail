// Package contacts imports a CardDAV address book into the frozen contact
// tables and answers the composer's address autocomplete from them.
//
// Three facts about the frozen schema shape everything here:
//
//   - The import ledger is uniq_contacts_contact_book_uid, a unique index on
//     (address_book_id, uid). A second import of the same book therefore lands on
//     the same rows: the vCard's UID is the identity, and the collection URL is
//     the book. A card whose vCard bytes did not change is not written again.
//   - uniq_contacts_email_contact_email, a unique index on (contact_id, email),
//     is the only email identity the schema has. Nothing makes an email unique
//     across contacts, so two contacts may share one, and the importer must report
//     that rather than pick a winner. Merging is a separate, undoable action the
//     schema records in contacts_contact_merge_record; this package never touches
//     it.
//   - contacts_contact.tags is json NOT NULL with no default, and the four
//     phonetic columns and the dates/relations/urls/ims/custom_fields JSON
//     columns belong to surfaces this importer does not read. They are written
//     once, empty, so an insert satisfies NOT NULL without inventing data.
package contacts

import (
	"errors"
	"fmt"
	"strings"
)

// Email is one EMAIL property, which becomes one contacts_contact_email row.
type Email struct {
	Address string
	// Label is the schema's label column: work, home or other. The column is
	// varchar(32) NOT NULL, so there is always one.
	Label string
	// Primary marks the address the card offers first. The reference keeps one
	// primary per contact; the importer takes the card's PREF, else the first.
	Primary bool
}

// Card is the subset of a vCard the frozen contact tables keep. Nothing else is
// parsed, so a property this struct does not name is dropped, not guessed.
type Card struct {
	UID         string
	DisplayName string
	GivenName   string
	FamilyName  string
	MiddleName  string
	NamePrefix  string
	NameSuffix  string
	Nickname    string
	Company     string
	Department  string
	JobTitle    string
	Emails      []Email

	// Href and ETag are where the card lives and which version the server holds.
	// The importer copies them onto the row; a sync that later compares versions
	// needs them, and nothing else on the card can rebuild them.
	Href string
	ETag string

	// Raw is the vCard text the server sent, which the importer stores so a later
	// sync can compare bytes instead of re-deriving the row.
	Raw string
}

// Cards parses the objects a book answered with. A card that cannot be imported
// is reported instead of dropped, so an import says which objects it could not
// read rather than losing them silently.
func Cards(resources []Resource) (cards []Card, skipped []string) {
	for _, resource := range resources {
		card, err := ParseCard(resource.Raw)
		if err != nil {
			skipped = append(skipped, fmt.Sprintf("%s: %v", resource.Href, err))
			continue
		}
		card.Href = resource.Href
		card.ETag = resource.ETag
		cards = append(cards, card)
	}
	return cards, skipped
}

// ErrNoUID means the card cannot be imported: the schema's identity for a
// contact inside a book is its UID, and a row without one would collide with
// every other UID-less card in the same book.
var ErrNoUID = errors.New("vCard has no UID")

// ParseCard reads one vCard into a Card. It accepts vCard 3.0 and 4.0, which
// differ only in how groups and parameters are spelled for the properties read
// here.
//
// A card with no FN falls back to the assembled N, then to the first email
// address: contacts_contact.display_name is NOT NULL, and an empty label in a
// suggestion list is useless.
func ParseCard(raw string) (Card, error) {
	card := Card{Raw: raw}
	var n []string

	for _, line := range unfold(raw) {
		name, params, value := splitProperty(line)
		switch name {
		case "UID":
			card.UID = unescape(value)
		case "FN":
			card.DisplayName = unescape(value)
		case "N":
			n = splitEscaped(value, ';')
			if len(n) > 0 {
				card.FamilyName = n[0]
			}
			if len(n) > 1 {
				card.GivenName = n[1]
			}
			if len(n) > 2 {
				card.MiddleName = n[2]
			}
			if len(n) > 3 {
				card.NamePrefix = n[3]
			}
			if len(n) > 4 {
				card.NameSuffix = n[4]
			}
		case "NICKNAME":
			// vCard 4.0 allows a comma-separated list of nicknames. The column holds
			// one string, so the whole list is kept as the card wrote it.
			card.Nickname = unescape(value)
		case "ORG":
			org := splitEscaped(value, ';')
			if len(org) > 0 {
				card.Company = org[0]
			}
			if len(org) > 1 {
				card.Department = org[1]
			}
		case "TITLE":
			card.JobTitle = unescape(value)
		case "EMAIL":
			address := strings.TrimSpace(unescape(value))
			if address == "" {
				continue
			}
			card.Emails = append(card.Emails, Email{
				Address: address,
				Label:   labelOf(params),
				Primary: isPreferred(params),
			})
		}
	}

	card.UID = strings.TrimSpace(card.UID)
	if card.UID == "" {
		return Card{}, ErrNoUID
	}
	if strings.TrimSpace(card.DisplayName) == "" {
		card.DisplayName = strings.TrimSpace(strings.Join(strings.Fields(
			card.GivenName+" "+card.FamilyName), " "))
	}
	if card.DisplayName == "" && len(card.Emails) > 0 {
		card.DisplayName = card.Emails[0].Address
	}
	card.DisplayName = strings.TrimSpace(card.DisplayName)

	// Exactly one primary per contact, so a list can put it first without asking
	// the database which one it is.
	primary := -1
	for i, e := range card.Emails {
		if e.Primary {
			primary = i
			break
		}
	}
	if primary < 0 && len(card.Emails) > 0 {
		primary = 0
	}
	for i := range card.Emails {
		card.Emails[i].Primary = i == primary
	}

	return card, nil
}

// labelOf turns the card's TYPE parameter into the schema's label. An address
// with no TYPE, or a type the column has no word for, is "other" rather than an
// empty string the column would refuse.
func labelOf(params map[string]string) string {
	types := strings.ToLower(params["TYPE"])
	for _, want := range []string{"work", "home"} {
		for _, have := range strings.Split(types, ",") {
			if strings.TrimSpace(have) == want {
				return want
			}
		}
	}
	return "other"
}

// isPreferred reports whether the card marks this property as its first choice,
// in either dialect: vCard 3.0 spells it TYPE=PREF and 4.0 spells it PREF=1.
func isPreferred(params map[string]string) bool {
	if pref, ok := params["PREF"]; ok {
		return pref == "1" || pref == "2"
	}
	for _, have := range strings.Split(strings.ToLower(params["TYPE"]), ",") {
		if strings.TrimSpace(have) == "pref" {
			return true
		}
	}
	return false
}

// unfold joins the folded continuation lines of a vCard. A line that starts with
// a space or a tab continues the one before it (RFC 6350 §3.2, RFC 2426 §2.6),
// which is how long names and URLs arrive on the wire.
func unfold(raw string) []string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	var lines []string
	for _, line := range strings.Split(raw, "\n") {
		if line == "" {
			continue
		}
		if (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) && len(lines) > 0 {
			lines[len(lines)-1] += line[1:]
			continue
		}
		lines = append(lines, line)
	}
	return lines
}

// splitProperty returns the property name (upper case, group dropped), its
// parameters, and its unescaped value. The colon that separates them is the
// first one outside a quoted parameter value, so a parameter that carries a
// colon does not split the line early.
func splitProperty(line string) (name string, params map[string]string, value string) {
	params = map[string]string{}

	inQuotes := false
	cut := -1
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '"':
			inQuotes = !inQuotes
		case ':':
			if !inQuotes {
				cut = i
			}
		}
		if cut >= 0 {
			break
		}
	}
	if cut < 0 {
		return "", params, ""
	}

	// The value stays escaped: a structured value (N, ORG) must be split before
	// the escapes are resolved, or an escaped semicolon splits the field. Scalars
	// unescape at their use site.
	head := line[:cut]
	value = line[cut+1:]

	parts := splitUnquoted(head, ';')
	name = strings.ToUpper(parts[0])
	if dot := strings.IndexByte(name, '.'); dot >= 0 {
		name = name[dot+1:] // a group prefix, as in item1.EMAIL
	}
	for _, part := range parts[1:] {
		key, val, ok := strings.Cut(part, "=")
		if !ok {
			// vCard 3.0 writes TYPE=work,home; 2.1 wrote bare WORK. A bare word is
			// the only type the line has.
			if prev, ok := params["TYPE"]; ok {
				params["TYPE"] = prev + "," + strings.ToLower(part)
			} else {
				params["TYPE"] = strings.ToLower(part)
			}
			continue
		}
		key = strings.ToUpper(key)
		val = strings.Trim(val, `"`)
		// vCard 3.0 repeats the TYPE parameter for each type. Keeping only the last
		// one would turn TYPE=INTERNET;TYPE=WORK into "work" by luck and
		// TYPE=INTERNET;TYPE=PREF into a card with no label at all.
		if prev, ok := params[key]; ok {
			params[key] = prev + "," + val
			continue
		}
		params[key] = val
	}
	return name, params, value
}

// splitUnquoted splits on sep outside a quoted parameter value.
func splitUnquoted(s string, sep byte) []string {
	var out []string
	inQuotes := false
	start := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"':
			inQuotes = !inQuotes
		case sep:
			if !inQuotes {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	return append(out, s[start:])
}

// splitEscaped splits a structured value on sep, keeping SEQUENCE \; inside the
// field it belongs to. N and ORG are structured values, and a family name may
// legally hold a semicolon.
func splitEscaped(s string, sep byte) []string {
	var out []string
	var cur strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			cur.WriteString(unescape(string([]byte{'\\', s[i]})))
			continue
		}
		if s[i] == sep {
			out = append(out, cur.String())
			cur.Reset()
			continue
		}
		cur.WriteByte(s[i])
	}
	return append(out, cur.String())
}

// unescape resolves the four escapes RFC 6350 §3.4 defines for a text value.
func unescape(s string) string {
	if !strings.ContainsRune(s, '\\') {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 >= len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		switch s[i] {
		case 'n', 'N':
			b.WriteByte('\n')
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// String is for a log line: never the whole vCard, which may hold a phone number.
func (c Card) String() string {
	return fmt.Sprintf("card %s (%s, %d emails)", c.UID, c.DisplayName, len(c.Emails))
}
