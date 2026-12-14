package mail

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// driverError is what a failed pool dial looks like from inside the store. Every
// word that names the machine, the port or the database must stay in the log:
// the comment on MethodError says a description is the reference's sentence, not
// the driver's (issue #169).
const driverError = `failed to connect to host=db.internal user=app database=app: ` +
	`dial tcp 10.0.0.1:5432: connect: connection refused`

// leaked returns the words of the driver error that a client must never read.
func leaked(body string) []string {
	var found []string
	for _, word := range []string{"10.0.0.1", "5432", "dial tcp", "host=", "user=", "database=", "pq:"} {
		if strings.Contains(body, word) {
			found = append(found, word)
		}
	}
	return found
}

// An error that is not a MethodError is the case errorObject answers blind: it
// has no sentence of its own, so the only safe answer is a fixed one.
func TestErrorObjectHidesAnUnclassifiedError(t *testing.T) {
	body := errorObject(errors.New(driverError))

	if body["type"] != CodeServerFail {
		t.Errorf("type = %v, want %s", body["type"], CodeServerFail)
	}
	if body["description"] == "" {
		t.Fatal("errorObject carries no description")
	}
	if found := leaked(body["description"].(string)); len(found) > 0 {
		t.Errorf("errorObject sent the driver's words to the client: %q in %q", found, body["description"])
	}
}

// The description reaches a client as the JSON of a notUpdated or a method error.
// Assert on the bytes the client parses, not on the Go value that built them.
func TestErrorBodyOnTheWireCarriesNoDriverText(t *testing.T) {
	encoded, err := json.Marshal(errorObject(errors.New(driverError)))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if found := leaked(string(encoded)); len(found) > 0 {
		t.Errorf("the response body carries %q: %s", found, encoded)
	}
}

// serverFail is the one helper that turns a failure into a description, and the
// cause it keeps is what the log prints.
func TestServerFailKeepsTheCauseAndSendsASentence(t *testing.T) {
	cause := errors.New(driverError)
	methodErr := serverFail("Email/get", cause)

	if methodErr.Type != CodeServerFail {
		t.Errorf("type = %s, want %s", methodErr.Type, CodeServerFail)
	}
	if found := leaked(methodErr.Description); len(found) > 0 {
		t.Errorf("serverFail description carries %q: %q", found, methodErr.Description)
	}
	if !errors.Is(methodErr, cause) {
		t.Errorf("serverFail dropped the cause: %v", methodErr.Unwrap())
	}
}

// unexpected keeps the method's name in the sentence, which is what the
// reference answers, and it must not carry the store's text either.
func TestUnexpectedKeepsTheCauseAndSendsASentence(t *testing.T) {
	cause := errors.New(driverError)
	methodErr := unexpected("Email/set", cause)

	if found := leaked(methodErr.Description); len(found) > 0 {
		t.Errorf("unexpected description carries %q: %q", found, methodErr.Description)
	}
	if !errors.Is(methodErr, cause) {
		t.Errorf("unexpected dropped the cause: %v", methodErr.Unwrap())
	}
}

// The invariant #169 asks for, as a check that runs on every `go test`: no
// description in this package may be built from err.Error(). It also fails when
// it finds no description at all, so a scan that reads the wrong files cannot
// pass by finding nothing.
func TestNoDescriptionIsBuiltFromErrError(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("glob: %v, %d files", err, len(files))
	}

	descriptions := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		for i, line := range strings.Split(string(data), "\n") {
			if strings.Contains(line, "escription") {
				descriptions++
			}
			if strings.Contains(line, "escription") && strings.Contains(line, "err.Error()") {
				t.Errorf("%s:%d: a description is built from err.Error(): %s", name, i+1, strings.TrimSpace(line))
			}
		}
	}

	if descriptions == 0 {
		t.Error("the scan found no description at all: it is not reading the package it means to check")
	}
}

// The browser's two faces (draft_http.go, folders_http.go) answer a store
// failure with a sentence and keep the client's own refusal as it was.
func TestHTTPWritersHideTheStoreError(t *testing.T) {
	writers := []struct {
		name  string
		write func(http.ResponseWriter, error)
	}{
		{"draft", writeMethodError},
		{"folder", writeFolderMethodError},
	}

	for _, c := range writers {
		failed := httptest.NewRecorder()
		c.write(failed, errors.New(driverError))
		if found := leaked(failed.Body.String()); len(found) > 0 {
			t.Errorf("%s: body carries %q: %s", c.name, found, failed.Body.String())
		}
		if failed.Code != http.StatusServiceUnavailable {
			t.Errorf("%s: status = %d, want %d", c.name, failed.Code, http.StatusServiceUnavailable)
		}

		refused := httptest.NewRecorder()
		c.write(refused, &MethodError{Type: "invalidProperties", Description: "A mailbox named to does not exist."})
		if refused.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want %d", c.name, refused.Code, http.StatusBadRequest)
		}
		if !strings.Contains(refused.Body.String(), "does not exist") {
			t.Errorf("%s: the method's sentence was dropped: %s", c.name, refused.Body.String())
		}
	}
}
