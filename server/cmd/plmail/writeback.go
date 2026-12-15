// The write-back where a scheduler meets the providers (#225, #233).
//
// internal/sync holds the pass and its claim and knows nothing about protocols;
// this file is the one place a protocol name meets the code that carries it. The
// switch is deliberately short: four providers, one line each, and a fifth would be
// another line here rather than a second sweep.
//
// Resolving the protocol here rather than in the sweep is what keeps the sweep
// provider-agnostic: it asks for a provider by account, and the answer for an
// account this install cannot carry is ErrNoProvider, which the sweep counts as
// skipped rather than failed.
package main

import (
	"context"

	"github.com/muava12/pl_mail/server/internal/gmail"
	"github.com/muava12/pl_mail/server/internal/graph"
	"github.com/muava12/pl_mail/server/internal/imap"
	"github.com/muava12/pl_mail/server/internal/jmap/provider"
	"github.com/muava12/pl_mail/server/internal/store"
	mailsync "github.com/muava12/pl_mail/server/internal/sync"
)

// writebackDial answers the provider one account's changes travel over.
func writebackDial(st *store.Store, imapRunner *imap.Runner) func(context.Context, int32) (mailsync.Provider, mailsync.Closer, error) {
	return func(ctx context.Context, accountID int32) (mailsync.Provider, mailsync.Closer, error) {
		providerName, err := st.WritebackProvider(ctx, accountID)
		if err != nil {
			return nil, nil, err
		}
		// The IMAP runner dials for itself inside its pass, so there is no connection
		// to hand back here. The other three authenticate from the account row on
		// every pass, because an access token or a session document is the thing that
		// expires or moves.
		switch providerName {
		case store.ProviderImap:
			return imapRunner, nil, nil
		case store.ProviderGmail:
			return &gmail.Pusher{Store: st}, nil, nil
		case store.ProviderGraph:
			return &graph.Pusher{Store: st}, nil, nil
		case store.ProviderJmap:
			return &provider.Pusher{Store: st}, nil, nil
		}
		return nil, nil, mailsync.ErrNoProvider
	}
}
