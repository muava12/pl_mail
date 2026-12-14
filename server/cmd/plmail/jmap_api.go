package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// This file is the /jmap/api/ route: the request envelope and the method
// responses it carries (RFC 8620 §3.2, §3.4).
//
// go-jmapserver@v0.1.4 writes that envelope inside an unexported handler
// (server.go:283-335), and two things in it are wrong for this server:
//
//   - it calls the Handler interface's Handle, which carries no context
//     (server.go:66-70), so every query of every call runs on
//     context.Background() and a client that goes away leaves its query behind
//     (issue #188);
//   - it writes the method error's type as serverFail for everything except an
//     error whose text is exactly "cannotCalculateChanges" (server.go:313-318),
//     so the type a client switches on never reaches that client (issue #193).
//
// The envelope is small and fully specified, so this route writes it. Everything
// else — the session document, upload, download, the event stream — stays on the
// library's mux, which is built per request beside this route.

// jmapCallTimeout bounds one method call. RFC 8620 has no timeout type, so a call
// that runs past it answers serverFail, which is the honest answer for a fault
// the client cannot act on. The bound is per call, not per request: a request may
// carry several calls, and one that hangs must not take the others with it.
const jmapCallTimeout = 60 * time.Second

// failedCall is what a client reads for a fault this server cannot describe
// safely. A raw error's text can name the host it dialled or carry the driver's
// SQL, so it goes to the log and not into the response.
const failedCall = "The server could not answer this call."

// callHandler is the part of a JMAP router this route needs: one method call on
// the request's context.
type callHandler interface {
	HandleContext(ctx context.Context, method string, args json.RawMessage) (any, error)
}

// serveAPI answers one JMAP API request: read the envelope, run each call on the
// request's context with a deadline, and write the method responses.
func (j *jmapSurface) serveAPI(w http.ResponseWriter, r *http.Request, h callHandler) {
	var req struct {
		MethodCalls []json.RawMessage `json:"methodCalls"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeProblem(w, http.StatusBadRequest, "urn:ietf:params:jmap:error:notJSON",
			"The request body is not a JMAP request object.")
		return
	}

	// results is what a later call's result reference reads ("#ids" and friends),
	// keyed by the callId of the call that produced it.
	results := make(map[string]json.RawMessage, len(req.MethodCalls))
	responses := make([]json.RawMessage, 0, len(req.MethodCalls))

	for _, raw := range req.MethodCalls {
		var call [3]json.RawMessage
		if err := json.Unmarshal(raw, &call); err != nil {
			// A call this route cannot read is skipped, which is what the library
			// does; a method response needs a name and a callId to be useful.
			continue
		}
		var name, callID string
		_ = json.Unmarshal(call[0], &name)
		_ = json.Unmarshal(call[2], &callID)

		args, err := resolveResultRefs(call[1], results)
		if err != nil {
			responses = append(responses, methodErrorResponse(name, callID, "serverFail", err.Error()))
			continue
		}

		ctx, cancel := context.WithTimeout(r.Context(), jmapCallTimeout)
		result, callErr := h.HandleContext(ctx, name, args)
		cancel()

		if callErr != nil {
			typ, description := wireError(callErr)
			responses = append(responses, methodErrorResponse(name, callID, typ, description))
			continue
		}

		body, err := json.Marshal(result)
		if err != nil {
			log.Printf("jmap: %s: encode result: %v", name, err)
			responses = append(responses, methodErrorResponse(name, callID, "serverFail", failedCall))
			continue
		}
		results[callID] = body
		responses = append(responses, methodResponseTuple(name, body, callID))
	}

	writeJSON(w, http.StatusOK, map[string]any{
		// The session state is the library's: it answers "0" for the session
		// document too, and nothing this server writes moves it.
		"sessionState":    "0",
		"methodResponses": responses,
	})
}

// typedError is a method error that knows the RFC 8620 type a client switches on.
// The mail and calendar handlers both raise one.
type typedError interface {
	error
	JMAPType() string
}

// wireError is the type and the description a client receives for a call that
// failed. A typed method error sends its own type, which is what makes
// unsupportedMethod, cannotCalculateChanges, invalidArguments and serverFail tell
// different stories on the wire (#193). Anything else is a serverFail with a
// fixed sentence, because a raw error's text is not the client's business.
func wireError(err error) (string, string) {
	var typed typedError
	if errors.As(err, &typed) && typed.JMAPType() != "" {
		return typed.JMAPType(), err.Error()
	}
	log.Printf("jmap: unexpected error: %v", err)
	return "serverFail", failedCall
}

// methodErrorResponse is the method response for a call that failed: the name, an
// error object with the type and description, and the callId.
func methodErrorResponse(name, callID, typ, description string) json.RawMessage {
	value, err := json.Marshal(map[string]string{"type": typ, "description": description})
	if err != nil {
		value = json.RawMessage(`{"type":"serverFail","description":"` + failedCall + `"}`)
	}
	return methodResponseTuple(name, value, callID)
}

// methodResponseTuple is one method response as the wire carries it: the method
// name, its result or its error object, and the callId the client sent.
func methodResponseTuple(name string, value json.RawMessage, callID string) json.RawMessage {
	encoded, err := json.Marshal([]json.RawMessage{marshalJSON(name), value, marshalJSON(callID)})
	if err != nil {
		// A string and a raw message both marshal: this cannot fail for a request
		// whose name and callId decoded at all.
		log.Printf("jmap: encode response %s: %v", name, err)
		return nil
	}
	return encoded
}

// marshalJSON encodes one value for a response tuple. A string cannot fail to
// encode; the empty raw message stands in if it ever does.
func marshalJSON(v any) json.RawMessage {
	encoded, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`""`)
	}
	return encoded
}

// resolveResultRefs substitutes result-reference arguments, the keys an RFC 8620
// request prefixes with "#": the value names an earlier call and a path into its
// result, and the argument takes the value at that path (server.go:428-466 in the
// library, which is where this rule used to live).
func resolveResultRefs(args json.RawMessage, results map[string]json.RawMessage) (json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(args, &fields); err != nil {
		return args, nil
	}

	hasRef := false
	for key := range fields {
		if strings.HasPrefix(key, "#") {
			hasRef = true
			break
		}
	}
	if !hasRef {
		return args, nil
	}

	resolved := make(map[string]json.RawMessage, len(fields))
	for key, value := range fields {
		if !strings.HasPrefix(key, "#") {
			resolved[key] = value
			continue
		}
		var ref struct {
			ResultOf string `json:"resultOf"`
			Path     string `json:"path"`
		}
		if err := json.Unmarshal(value, &ref); err != nil {
			return nil, errors.New("bad result reference " + key + ": " + err.Error())
		}
		previous, ok := results[ref.ResultOf]
		if !ok {
			return nil, errors.New("no result for callId " + strconv.Quote(ref.ResultOf))
		}
		at, err := resultPath(previous, ref.Path)
		if err != nil {
			return nil, errors.New("path " + strconv.Quote(ref.Path) + " in " + strconv.Quote(ref.ResultOf) + ": " + err.Error())
		}
		resolved[strings.TrimPrefix(key, "#")] = at
	}

	out, err := json.Marshal(resolved)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// resultPath reads one path out of a call's result. A path is a pointer
// (RFC 6901): "ids" is the ids field, and "/ids/0" is its first element.
func resultPath(data json.RawMessage, path string) (json.RawMessage, error) {
	var current any
	if err := json.Unmarshal(data, &current); err != nil {
		return nil, err
	}

	for _, step := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		if step == "" {
			continue
		}
		switch node := current.(type) {
		case map[string]any:
			next, ok := node[step]
			if !ok {
				return nil, errors.New("key " + strconv.Quote(step) + " not found")
			}
			current = next
		case []any:
			index, err := strconv.Atoi(step)
			if err != nil {
				return nil, errors.New("expected array index at " + strconv.Quote(step))
			}
			if index < 0 || index >= len(node) {
				return nil, errors.New("index " + strconv.Itoa(index) + " out of range")
			}
			current = node[index]
		default:
			return nil, errors.New("expected object or array at " + strconv.Quote(step))
		}
	}

	return json.Marshal(current)
}
