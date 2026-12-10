// P00 bakeoff spike: does github.com/yno9/go-jmapserver give us dispatch,
// envelope, auth and result references without hand-written protocol code?
//
// It answers Email/query and Email/get from memory. Storage is ours anyway
// (Postgres), so the spike tests the framework, not a store.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"log"
	"strings"

	jmap "git.sr.ht/~rockorager/go-jmap"
	jmapserver "github.com/yno9/go-jmapserver"
)

type handler struct{}

func (h *handler) Capabilities() []jmap.URI {
	return []jmap.URI{"urn:ietf:params:jmap:mail"}
}

func (h *handler) Accounts() []jmapserver.Account {
	return []jmapserver.Account{{ID: "a1", Name: "bakeoff"}}
}

func (h *handler) Handle(method string, args json.RawMessage) (any, error) {
	switch method {
	case "Email/query":
		return map[string]any{
			"accountId":           "a1",
			"queryState":          "q1",
			"canCalculateChanges": false,
			"position":            0,
			"total":               2,
			"ids":                 []string{"M1", "M2"},
		}, nil
	case "Email/get":
		var req struct {
			IDs []string `json:"ids"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return nil, err
		}
		list := make([]map[string]any, 0, len(req.IDs))
		for _, id := range req.IDs {
			list = append(list, map[string]any{
				"id":         id,
				"subject":    "spike " + id,
				"receivedAt": "2026-01-01T00:00:00Z",
			})
		}
		return map[string]any{
			"accountId": "a1",
			"state":     "s1",
			"list":      list,
			"notFound":  []string{},
		}, nil
	}
	return nil, errors.New("unknownMethod")
}

func main() {
	addr := flag.String("addr", "127.0.0.1:18101", "listen address")
	flag.Parse()

	cfg := jmapserver.Config{
		ListenAddr: *addr,
		AuthFunc: func(username, password string) (jmap.ID, bool) {
			// App-password shape only; P03 verifies the SHA-256 digest.
			if strings.HasPrefix(password, "plmail_") {
				return "a1", true
			}
			return "", false
		},
	}
	log.Printf("bakeoff spike listening on %s", *addr)
	if err := jmapserver.Serve(cfg, &handler{}, nil); err != nil {
		log.Fatal(err)
	}
}
