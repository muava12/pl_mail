// The write-back where a scheduler meets the providers (#225).
//
// internal/sync holds the pass and its claim and knows nothing about protocols;
// this file is the one place a protocol name meets the code that carries it. The
// switch is deliberately short and deliberately exhaustive by absence: Gmail,
// Graph and JMAP are named below without an entry yet, which is what keeps an
// account on one of them counted as waiting instead of silently given up on.
package main

import (
	"context"

	"github.com/muava12/pl_mail/server/internal/gmail"
	"github.com/muava12/pl_mail/server/internal/imap"
	"github.com/muava12/pl_mail/server/internal/store"
	mailsync "github.com/muava12/pl_mail/server/internal/sync"
)

// writebackDial answers the provider one account's changes travel over.
//
// Resolving the protocol here rather than in the sweep is what keeps the sweep
// provider-agnostic: it asks for a provider by account, and the answer for an
// account this install cannot carry is ErrNoProvider, which the sweep counts as
// skipped rather than failed.
func writebackDial(st *store.Store, imapRunner *imap.Runner) func(context.Context, int32) (mailsync.Provider, mailsync.Closer, error) {
	return func(ctx context.Context, accountID int32) (mailsync.Provider, mailsync.Closer, error) {
		provider, err := st.WritebackProvider(ctx, accountID)
		if err != nil {
			return nil, nil, err
		}
		// The IMAP runner dials for itself inside its pass, so there is no connection
		// to hand back here. The Gmail pass authenticates from the account row on
		// every pass, because an access token is the thing that expires.
		switch provider {
		case store.ProviderImap:
			return imapRunner, nil, nil
		case store.ProviderGmail:
			return &gmail.Pusher{Store: st}, nil, nil
		}
		return nil, nil, mailsync.ErrNoProvider
	}
}
