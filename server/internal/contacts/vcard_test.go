package contacts

import (
	"os"
	"path/filepath"
	"testing"
)

// The fixture is the real wire format, not a hand-built struct: a vCard 4.0 card
// with a parameter list, an ORG with two components, and an escaped comma in the
// name. Reading it through the parser is what proves the parser, and a change to
// the parse shows up as a diff on the values below.
func fixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return string(data)
}

func TestParseCardV4(t *testing.T) {
	card, err := ParseCard(fixture(t, "ada.vcf"))
	if err != nil {
		t.Fatalf("parse ada.vcf: %v", err)
	}

	if card.UID != "urn:uuid:3f1c0a2e-1b44-4b64-9c2d-1f2b7c7b1a01" {
		t.Errorf("uid = %q", card.UID)
	}
	if card.DisplayName != "Ada Lovelace" {
		t.Errorf("display name = %q, want FN", card.DisplayName)
	}
	// N is family;given;additional;prefix;suffix, in that order.
	if card.FamilyName != "Lovelace" || card.GivenName != "Ada" ||
		card.MiddleName != "Augusta" || card.NamePrefix != "Countess" || card.NameSuffix != "" {
		t.Errorf("N = family %q given %q middle %q prefix %q suffix %q",
			card.FamilyName, card.GivenName, card.MiddleName, card.NamePrefix, card.NameSuffix)
	}
	// ORG's components after the first are the department, which the schema keeps
	// in its own column.
	if card.Company != "Analytical Engines Ltd" || card.Department != "Mathematics" {
		t.Errorf("org = %q / %q", card.Company, card.Department)
	}
	if card.JobTitle != "Mathematician" {
		t.Errorf("title = %q", card.JobTitle)
	}
	if card.Nickname != "Ada" {
		t.Errorf("nickname = %q", card.Nickname)
	}

	if len(card.Emails) != 2 {
		t.Fatalf("emails = %d, want 2", len(card.Emails))
	}
	if card.Emails[0].Address != "ada@analytical.example" || card.Emails[0].Label != "work" || !card.Emails[0].Primary {
		t.Errorf("email[0] = %+v, want the work address, primary", card.Emails[0])
	}
	if card.Emails[1].Address != "ada@home.example" || card.Emails[1].Label != "home" || card.Emails[1].Primary {
		t.Errorf("email[1] = %+v, want the home address, not primary", card.Emails[1])
	}
	if card.Raw != fixture(t, "ada.vcf") {
		t.Error("raw bytes were not kept")
	}
}

// vCard 3.0 spells preference as a TYPE token and repeats TYPE, which is the
// dialect every CardDAV server still ships.
func TestParseCardV3(t *testing.T) {
	card, err := ParseCard(fixture(t, "grace.vcf"))
	if err != nil {
		t.Fatalf("parse grace.vcf: %v", err)
	}
	if card.DisplayName != "Grace Hopper" {
		t.Errorf("display name = %q", card.DisplayName)
	}
	if len(card.Emails) != 1 {
		t.Fatalf("emails = %d, want 1", len(card.Emails))
	}
	if !card.Emails[0].Primary {
		t.Error("TYPE=PREF did not mark the address primary")
	}
	if card.Emails[0].Label != "work" {
		t.Errorf("label = %q, want work", card.Emails[0].Label)
	}
}

// A wrapped property is one value. Mail servers fold at 75 octets, so a long
// name arrives split across lines.
func TestParseCardFolded(t *testing.T) {
	raw := "BEGIN:VCARD\r\nVERSION:4.0\r\nUID:fold-1\r\nFN:Ada Lovelace, Coun\r\n tess of Lovelace\r\nEMAIL:ada@example.test\r\nEND:VCARD\r\n"
	card, err := ParseCard(raw)
	if err != nil {
		t.Fatalf("parse folded card: %v", err)
	}
	if card.DisplayName != "Ada Lovelace, Countess of Lovelace" {
		t.Errorf("display name = %q, want the unfolded value", card.DisplayName)
	}
	if card.FamilyName != "" {
		t.Errorf("family name = %q, want empty: the card has no N", card.FamilyName)
	}
}

// The schema's identity for a contact is (book, uid). A card without one cannot
// be written, so it is refused rather than given an invented id.
func TestParseCardNoUID(t *testing.T) {
	_, err := ParseCard("BEGIN:VCARD\nVERSION:4.0\nFN:Nobody\nEND:VCARD\n")
	if err != ErrNoUID {
		t.Fatalf("err = %v, want ErrNoUID", err)
	}
}

// display_name is NOT NULL, so a card with only N and an address still needs a
// label to show in the suggestion list.
func TestParseCardDisplayNameFallback(t *testing.T) {
	card, err := ParseCard("BEGIN:VCARD\nVERSION:4.0\nUID:x\nN:Turing;Alan\nEND:VCARD\n")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if card.DisplayName != "Alan Turing" {
		t.Errorf("display name = %q, want the assembled N", card.DisplayName)
	}

	card, err = ParseCard("BEGIN:VCARD\nVERSION:4.0\nUID:y\nEMAIL:a@b.test\nEND:VCARD\n")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if card.DisplayName != "a@b.test" {
		t.Errorf("display name = %q, want the first address", card.DisplayName)
	}
}

// Escapes in a structured value belong to the field they are in: a semicolon in a
// family name must not split N.
func TestParseCardEscapedSemicolon(t *testing.T) {
	card, err := ParseCard("BEGIN:VCARD\nVERSION:4.0\nUID:z\nN:Smith\\; Jr;John\nFN:John Smith\\; Jr\nEND:VCARD\n")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if card.FamilyName != "Smith; Jr" {
		t.Errorf("family name = %q, want the escaped semicolon kept", card.FamilyName)
	}
	if card.GivenName != "John" {
		t.Errorf("given name = %q", card.GivenName)
	}
	if card.DisplayName != "John Smith; Jr" {
		t.Errorf("display name = %q", card.DisplayName)
	}
}
