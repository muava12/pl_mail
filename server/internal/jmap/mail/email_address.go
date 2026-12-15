package mail

import (
	"encoding/json"
	"net/mail"

	"github.com/muava12/pl_mail/server/internal/store"
)

// fromAddress is the single sender, or null when the row has no address
// (EmailMapper.php:237-252). A display name that is absent stays null.
func fromAddress(row store.MessageRow) any {
	if row.FromAddress == nil || *row.FromAddress == "" {
		return nil
	}

	return []map[string]any{{"name": row.FromName, "email": *row.FromAddress}}
}

// addressList translates a stored address column into JMAP EmailAddress objects
// ({name, email}). An entry with no address is dropped, and an empty list is
// null (EmailMapper.php:254-294).
//
// The column holds two shapes: the reference's {"name":…,"address":…} object,
// and the bare "Name <address>" string mailparse writes from a header (both are
// documented in store/vacation.go). A client reads one shape, so both are read
// here — a message imported by the Go importer would otherwise publish no
// sender list at all.
func addressList(raw []byte) any {
	if len(raw) == 0 {
		return nil
	}

	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil
	}

	list := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		if address, ok := storedAddress(entry); ok {
			list = append(list, address)
		}
	}

	if len(list) == 0 {
		return nil
	}

	return list
}

// storedAddress is one element of an address column as a JMAP EmailAddress.
func storedAddress(entry json.RawMessage) (map[string]any, bool) {
	// The bare string an import writes.
	var bare string
	if err := json.Unmarshal(entry, &bare); err == nil {
		parsed, err := mail.ParseAddress(bare)
		if err != nil {
			return nil, false
		}

		var name any
		if parsed.Name != "" {
			name = parsed.Name
		}

		return map[string]any{"name": name, "email": parsed.Address}, true
	}

	// The object the composer writes.
	var object struct {
		Name    json.RawMessage `json:"name"`
		Address json.RawMessage `json:"address"`
		Email   json.RawMessage `json:"email"`
	}
	if err := json.Unmarshal(entry, &object); err != nil {
		return nil, false // not an object, so it names no address
	}

	email := textOrEmpty(object.Address)
	if email == "" {
		email = textOrEmpty(object.Email)
	}
	if email == "" {
		return nil, false
	}

	var name any
	if text := textOrEmpty(object.Name); text != "" {
		name = text
	}

	return map[string]any{"name": name, "email": email}, true
}

// textOrEmpty reads a JSON string, or "" for anything else.
func textOrEmpty(raw json.RawMessage) string {
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return ""
	}

	return text
}
