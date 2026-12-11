package admin

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// The count is only worth showing if it follows a connection's whole life. The
// library's event stream handler answers until the client goes, so the test
// blocks inside the handler the same way and checks the number on both sides.
func TestThePushCountFollowsOneConnection(t *testing.T) {
	push := NewPush()
	release := make(chan struct{})
	entered := make(chan struct{})
	once := sync.Once{}

	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(entered) })
		<-release
	})
	handler := push.Middleware(inner)

	done := make(chan struct{})
	go func() {
		defer close(done)
		handler.ServeHTTP(httptest.NewRecorder(),
			httptest.NewRequest(http.MethodGet, EventSourcePath, nil))
	}()

	<-entered
	if got := push.Open(); got != 1 {
		t.Fatalf("open connections %d, want 1 while the stream is held", got)
	}
	close(release)
	<-done
	if got := push.Open(); got != 0 {
		t.Fatalf("open connections %d, want 0 once the stream ended", got)
	}
}

// A request outside the stream path is not a connected client, even though it
// runs through the same middleware.
func TestOtherRoutesAreNotCounted(t *testing.T) {
	push := NewPush()
	handler := push.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := push.Open(); got != 0 {
			t.Fatalf("open connections %d during %s, want 0", got, r.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
	}))

	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/healthz", nil))
}
