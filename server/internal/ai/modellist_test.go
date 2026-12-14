package ai

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The measurement these tests copy is the deployment's own: GET /v1/models on
// the real host answered 3,092,653 bytes in three to five seconds, and this
// package read it to 1 MiB and gave it five seconds (#143).

// bigModelList is a model list of at least minBytes, built the way a router in
// front of many upstreams builds one: a long array of small entries.
//
// It is built here rather than streamed into the handler so the test knows its
// size and its count without reading anything the handler wrote.
func bigModelList(minBytes int) (body string, entries int) {
	var b strings.Builder
	b.WriteString(`{"object":"list","data":[`)
	for i := 0; b.Len() < minBytes; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		// Each entry is what these lists actually carry: a provider prefix in
		// the id, an owner, a context length. The names matter, because a reader
		// that loses the tail loses whole upstreams.
		fmt.Fprintf(&b,
			`{"id":"upstream-%02d/some-model-family-%05d-instruct","object":"model","created":%d,"owned_by":"provider-%02d","context_length":32768,"description":"a model offered by one of the upstreams behind this router"}`,
			i%28, i, 1700000000+i, i%28,
		)
		entries++
	}
	b.WriteString("]}")
	return b.String(), entries
}

func TestAModelListOfMegabytesIsListedRatherThanCutOff(t *testing.T) {
	list, entries := bigModelList(3 << 20)
	if len(list) <= 1<<20 {
		t.Fatalf("the fixture is %d bytes, want more than the 1 MiB that used to be read", len(list))
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		// Slow as well as large, which is the other half of what the real host
		// does: 28 upstreams answer at their own pace.
		time.Sleep(4 * time.Second)

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(list))
	}))
	defer server.Close()

	client := &Client{BaseURL: server.URL + "/v1", Key: "secret-token", Provider: ProviderOpenAI}

	models, err := client.Models(t.Context())
	if err != nil {
		t.Fatalf("models: %v (the host is healthy within %d bytes and four seconds)", err, len(list))
	}
	if len(models) != entries {
		t.Fatalf("models = %d names, want all %d the host offered: a cut-off read loses whole upstreams", len(models), entries)
	}
	if models[0] != "upstream-00/some-model-family-00000-instruct" {
		t.Errorf("first model = %q, want the sorted first name", models[0])
	}
	// The last name is the one a 1 MiB read would have lost.
	if last := models[entries-1]; !strings.HasPrefix(last, "upstream-") {
		t.Errorf("last model = %q, want a name from the tail of the list", last)
	}
}

func TestAModelListPastTheCapIsRefusedWithItsOwnSentence(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if _, err := w.Write([]byte(`{"object":"list","data":[`)); err != nil {
			return
		}
		// Past the cap on purpose: a host that answers with more than this
		// package will ever read.
		for written := 0; written <= modelsMaxBody; {
			chunk := `{"id":"filler-model","object":"model","created":1700000000},`
			if _, err := w.Write([]byte(chunk)); err != nil {
				return
			}
			written += len(chunk)
		}
		_, _ = w.Write([]byte(`]}`))
	}))
	defer server.Close()

	client := &Client{BaseURL: server.URL + "/v1", Provider: ProviderOpenAI}

	_, err := client.Models(t.Context())
	if err == nil {
		t.Fatal("a body past the cap was accepted, want a refusal")
	}

	var endpointErr *Error
	if !errors.As(err, &endpointErr) {
		t.Fatalf("error = %v, want an *Error", err)
	}
	if endpointErr.Kind != KindBadResponse {
		t.Errorf("kind = %q, want %q: the address is fine, the body is not", endpointErr.Kind, KindBadResponse)
	}
	if !strings.Contains(endpointErr.Error(), "larger than the 32 MiB") {
		t.Errorf("message = %q, want it to name the cap it passed", endpointErr.Error())
	}
}

func TestASlowChatStillTimesOut(t *testing.T) {
	// The model list was given more room in #143. The chat was not, and this is
	// the test that fails if a later change loosens it in passing: a completion
	// that never arrives has to come back as a timeout, not hold the request.
	saved := chatTimeout
	chatTimeout = 100 * time.Millisecond
	t.Cleanup(func() { chatTimeout = saved })

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(500 * time.Millisecond):
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"too late"}}]}`))
	}))
	defer server.Close()

	client := &Client{BaseURL: server.URL + "/v1", Provider: ProviderOpenAI}

	started := time.Now()
	_, err := client.Chat(t.Context(), "chat-model", []Message{{Role: "user", Content: "summarise this"}})

	var endpointErr *Error
	if !errors.As(err, &endpointErr) {
		t.Fatalf("error = %v, want an *Error", err)
	}
	if endpointErr.Kind != KindTimeout {
		t.Errorf("kind = %q, want %q", endpointErr.Kind, KindTimeout)
	}
	if elapsed := time.Since(started); elapsed > 1500*time.Millisecond {
		t.Errorf("the call held the request for %v, want it back at the timeout", elapsed)
	}
}
