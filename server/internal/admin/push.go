package admin

import (
	"net/http"
	"strings"
	"sync"
)

// EventSourcePath is the push channel the JMAP library registers: one
// long-running GET per connected client, ended when that client goes away.
const EventSourcePath = "/jmap/eventsource/"

// Push counts the EventSource clients connected right now.
//
// The library's hub keeps its subscriber set private and offers no count, so the
// count is taken at the front door instead: the handler for one connection does
// not return until that connection ends, which is exactly the interval worth
// counting. A request the library rejects (a bad app password) returns at once
// and never moves the number out of the count that matters.
type Push struct {
	mu   sync.Mutex
	open int
}

// NewPush builds the counter.
func NewPush() *Push { return &Push{} }

// Open is how many clients are connected. The screen reads it on every refresh.
func (p *Push) Open() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.open
}

// Middleware wraps the mux that serves the push channel. A nil Push is a no-op,
// so a test that does not care about push state can leave it out.
func (p *Push) Middleware(next http.Handler) http.Handler {
	if p == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, EventSourcePath) {
			next.ServeHTTP(w, r)
			return
		}
		p.enter()
		defer p.leave()
		next.ServeHTTP(w, r)
	})
}

func (p *Push) enter() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.open++
}

func (p *Push) leave() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.open--
}
