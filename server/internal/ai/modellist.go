package ai

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// A model list is the only answer this package reads that can be megabytes.
//
// Measured against the deployment's own host: GET /v1/models answered 3,092,653
// bytes in three to five seconds, because the address is a router in front of 28
// upstreams and its list describes every model each of them offers. Read to a
// cap of 1 MiB — what this package did until #143 — the tail is cut off,
// encoding/json answers "unexpected end of JSON input", and a healthy endpoint
// is reported on screen as "not JSON".
//
// So the list is streamed instead of read: the decoder walks the array one entry
// at a time and only the names are kept, which leaves peak memory at the names
// plus the decoder's own buffer, whatever the body weighs. The cap stays,
// because "streamed" is not "unbounded": a host that answers with a stream that
// never ends has to be refused rather than followed, or one wrong address takes
// the server's memory with it.
const modelsMaxBody = 32 << 20

// errModelListTooLarge is the cap being hit, as a value the caller can tell
// apart from "this is not JSON".
var errModelListTooLarge = errors.New("the model list is larger than the cap")

// listed is one entry of a model list in either dialect's spelling: the
// compatible format calls it id, Ollama calls it name, and neither sends both.
type listed struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// named is the entry's model name, read from the field this dialect spells.
func (e listed) named(field string) string {
	if field == "name" {
		return strings.TrimSpace(e.Name)
	}
	return strings.TrimSpace(e.ID)
}

// modelList reads the names out of a model list body.
//
// key is the member the array sits under ("data" for the compatible format,
// "models" for Ollama) and field is the per-entry name field. Both dialects call
// this, so one reader answers for both and a fix to the cap or the streaming
// cannot land in one of them only.
func modelList(body io.Reader, key, field string) ([]string, error) {
	dec := json.NewDecoder(&cappedReader{r: body, left: modelsMaxBody})

	// The list is one object with the array somewhere inside it. Anything else —
	// an HTML login page, a bare array — is not this format, and says so here
	// rather than as a truncated read further down.
	opening, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if delim, ok := opening.(json.Delim); !ok || delim != '{' {
		return nil, fmt.Errorf("a model list must be a JSON object, not %v", opening)
	}

	names := make([]string, 0, 32)
	for dec.More() {
		member, err := dec.Token()
		if err != nil {
			return nil, err
		}
		if name, _ := member.(string); name != key {
			// A member this dialect does not read: skipped whole, because it may
			// be as large as the list and is not what was asked for.
			var skipped json.RawMessage
			if err := dec.Decode(&skipped); err != nil {
				return nil, err
			}
			continue
		}

		opening, err := dec.Token()
		if err != nil {
			return nil, err
		}
		if delim, ok := opening.(json.Delim); !ok || delim != '[' {
			return nil, fmt.Errorf("%q is not a list of models, but %v", key, opening)
		}
		for dec.More() {
			var entry listed
			if err := dec.Decode(&entry); err != nil {
				return nil, err
			}
			if name := entry.named(field); name != "" {
				names = append(names, name)
			}
		}
		if _, err := dec.Token(); err != nil { // the closing bracket
			return nil, err
		}
	}

	return names, nil
}

// modelListFailure is the sentence for a body this package could not read.
//
// A body past the cap gets its own words. Reported as "not an API" it would send
// the operator to check an address that is perfectly good, which is the mistake
// #143 was: the address was right, the reader was too small.
func modelListFailure(err error) *Error {
	if errors.Is(err, errModelListTooLarge) {
		return &Error{
			Kind:   KindBadResponse,
			Detail: fmt.Sprintf("the model list is larger than the %d MiB this server will read. That is not a list anyone can choose a model from; check the address in Settings → AI", modelsMaxBody>>20),
		}
	}
	return &Error{Kind: KindNotAnAPI, Err: err}
}

// cappedReader is a read that fails once it passes its cap, instead of ending
// quietly at it.
//
// The difference is what the operator reads. An io.LimitReader stops at the cap
// and the decoder reports "unexpected end of JSON input", the same sentence a
// proxy's login page gets; this ends with a reason that names the real problem.
type cappedReader struct {
	r    io.Reader
	left int64
}

func (c *cappedReader) Read(p []byte) (int, error) {
	if c.left <= 0 {
		return 0, errModelListTooLarge
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.r.Read(p)
	c.left -= int64(n)
	return n, err
}
