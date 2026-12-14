// Package admin answers the three questions an operator has without a shell: what
// the send queue is holding, what the server logged recently, and how many push
// clients are connected.
//
// The rows behind those answers are internal/store's: this package holds the
// screens, the session rules and no SQL (#173). The operator's role is read from
// the "user".roles column, which is the reference's role list (Symfony's
// security.yaml) and part of the frozen schema; the port writes only
// ["ROLE_USER"] when it creates the first user, so no admin exists until someone
// sets the role in the database.
package admin

import (
	"context"

	"github.com/muava12/pl_mail/server/internal/store"
)

// Source is the slice of the store the operator screens read. *store.Store
// satisfies it, and a test may drive the same routes over a narrow fake.
type Source interface {
	// UserCredential answers the operator question and the session one: does this
	// user carry ROLE_ADMIN, and is the session still the one their password
	// minted.
	UserCredential(ctx context.Context, userID int32) (bool, string, error)
	// LoadQueue reads the send queue's depth and its head.
	LoadQueue(ctx context.Context, limit int) (store.Queue, error)
}

// ErrNoUser means the session names a row that is gone, which is no session. It is
// the store's refusal under the name this package and internal/ai compare against.
var ErrNoUser = store.ErrNoUser

// RoleAdmin is the role that opens the operator screens, spelled the way the
// reference's ROLE_ADMIN is and matched case-insensitively there.
const RoleAdmin = store.RoleAdmin

// The two failure codes the send worker stores without asking the transport
// (internal/sendqueue). They are named here because this view is where an operator
// acts on them: credential points at APP_ENCRYPTION_KEY, no_server at an account
// with no SMTP host. Any other code came from the transport itself.
const (
	ReasonNoServer   = "no_server"
	ReasonCredential = "credential"
)

// Queue is the depth of the send queue and the rows at its head, under the name
// the operator screen uses. The JSON shape is the store's too, so the route writes
// the row it read.
type Queue = store.Queue

// QueueRow is one send request an operator may need to act on.
type QueueRow = store.QueueRow

// RecentLimit bounds the rows one answer carries. The head of the queue is what
// an operator retries first, and the counts say how much is behind it, so a
// mailbox with thousands of stuck sends still answers with a readable page.
const RecentLimit = 10
