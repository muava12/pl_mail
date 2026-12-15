package mail

import (
	"encoding/json"
	"strconv"
)

// emailRequest is the part of Email/get's arguments that decides how much is
// read and how much of what is read reaches the client.
type emailRequest struct {
	properties     []string // nil means every property this slice can fill
	bodyProperties []string // nil means every BodyPart property; partId always
	fetchText      bool     // fetchTextBodyValues
	fetchHTML      bool     // fetchHTMLBodyValues
}

// wantsBodyStructure reports whether the client asked for the body tree, which
// is the one property whose answer needs the stored bytes.
func (r emailRequest) wantsBodyStructure() bool {
	return r.names("bodyStructure")
}

// wantsBodyValues reports whether the answer will carry body text. The values
// themselves arrive only when a fetch flag asked for them, so this is the flag
// and the property together: a client that names bodyValues without the flag
// gets an empty object, and its body is never read.
func (r emailRequest) wantsBodyValues() bool {
	return (r.fetchText || r.fetchHTML) && r.names("bodyValues")
}

// names reports whether the client will actually receive this property. A get
// with no properties publishes no bodyStructure and an empty bodyValues, so
// neither counts as asked for (EmailGetMethod.php:112-115).
func (r emailRequest) names(property string) bool {
	if r.properties == nil {
		return false
	}

	for _, name := range r.properties {
		if name == property {
			return true
		}
	}

	return false
}

// idList reads "ids" as the list of strings the reference compares and echoes.
// A non-string entry is stringified, because PHP's (string) cast does that
// (EmailGetMethod.php:134-137).
func idList(raw json.RawMessage) ([]string, error) {
	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, &MethodError{Type: CodeInvalidArguments, Description: `"ids" must be an array.`}
	}

	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		var id string
		if err := json.Unmarshal(entry, &id); err != nil {
			ids = append(ids, scalarText(entry))
			continue
		}
		ids = append(ids, id)
	}

	return ids, nil
}

// scalarText renders a JSON scalar the way PHP's (string) cast does, for the
// ids a client sends as numbers.
func scalarText(raw json.RawMessage) string {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return string(raw)
	}

	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case bool:
		if typed {
			return "1"
		}
		return ""
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	default:
		return string(raw)
	}
}

// propertyList reads an array of property names. Absent or null means every
// property this slice can fill; a non-string entry never matches a property
// name, so it is dropped, as in the reference's in_array() test
// (EmailMapper.php:77-81).
func propertyList(raw json.RawMessage, name string) ([]string, error) {
	if isNull(raw) {
		return nil, nil
	}

	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, &MethodError{Type: CodeInvalidArguments, Description: `"` + name + `" must be an array or null.`}
	}

	properties := make([]string, 0, len(entries))
	for _, entry := range entries {
		var property string
		if err := json.Unmarshal(entry, &property); err != nil {
			continue
		}
		properties = append(properties, property)
	}

	return properties, nil
}

// boolArg reads a boolean argument. Anything a JSON bool is not is false, which
// is what the reference's true === ($arguments[...] ?? false) answers.
func boolArg(raw json.RawMessage) bool {
	var value bool
	return json.Unmarshal(raw, &value) == nil && value
}
