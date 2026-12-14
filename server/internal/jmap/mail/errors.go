package mail

import (
	"errors"
	"log"
)

// The method failures that carry a sentence a client reads, and the one sentence it
// reads when nothing about the failure is its business. The cause stays here, for the
// log, and never goes on the wire.

// serverFailDescription is the sentence a client reads when nothing about the
// failure is its business. One sentence, so a pool dial cannot name the host,
// the port or the database it wanted.
const serverFailDescription = "The server could not finish that. Try again."

// serverFail logs the cause where an operator reads it and answers with the one
// sentence above. The cause stays on the MethodError, which never goes on the
// wire (see MethodError).
func serverFail(what string, err error) *MethodError {
	log.Printf("jmap: %s: %v", what, err)
	return &MethodError{Type: CodeServerFail, Description: serverFailDescription, cause: err}
}

// errorObject is a notUpdated entry for a message fault. An error that carries
// no sentence of its own gets the fixed one: the store's text names the host it
// dialled, and a mail client has no use for that.
func errorObject(err error) map[string]any {
	var methodErr *MethodError
	if errors.As(err, &methodErr) {
		return map[string]any{"type": methodErr.Type, "description": methodErr.Description}
	}
	log.Printf("jmap: unexpected error: %v", err)
	return map[string]any{"type": CodeServerFail, "description": serverFailDescription}
}

// unexpected turns a failure the client must not read into a serverFail. The
// description names the method and nothing else: driver and SQL text stays in
// cause, and the cause is logged here. It is serverFail with the method's name in
// the sentence, which is what the reference answers.
func unexpected(method string, err error) *MethodError {
	log.Printf("jmap: %s: %v", method, err)
	return &MethodError{
		Type:        CodeServerFail,
		Description: "The server could not answer " + method + ".",
		cause:       err,
	}
}
