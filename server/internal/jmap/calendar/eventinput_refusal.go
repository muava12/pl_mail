package calendar

// setRefusal is one id refused, in the SetError shape a JMAP /set answer carries:
// the type a client switches on, the sentence it shows, and the properties to send
// again (RFC 8621 §5.3, and MethodException's own shape in the reference).
type setRefusal struct {
	Type        string
	Description string
	Properties  []string
}

func (e *setRefusal) Error() string { return e.Description }

func (e *setRefusal) setError() map[string]any {
	out := map[string]any{"type": e.Type, "description": e.Description}
	if len(e.Properties) > 0 {
		out["properties"] = e.Properties
	}
	return out
}

// oneProperty is the common refusal: one property, one sentence.
func oneProperty(name, description string) *setRefusal {
	refusal := &setRefusal{Type: "invalidProperties", Description: description}
	if name != "" {
		refusal.Properties = []string{name}
	}
	return refusal
}

// notFound and forbidden are the two refusals that are about the row rather than
// about a property.
func notFound(description string) *setRefusal {
	return &setRefusal{Type: "notFound", Description: description}
}

func forbidden(description string) *setRefusal {
	return &setRefusal{Type: "forbidden", Description: description}
}
