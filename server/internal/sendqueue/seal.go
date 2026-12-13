// The seal step of the send path: one queued send, checked against the
// policies its recipients carry and the keyring that signs for its sender,
// and wrapped before it reaches the transport, or refused, and never sent in
// the clear the policy said it must not.
//
// The step sits between the assembly and the transport, the worker's one
// place the bytes are the message as it will go out. What it settles is the
// reference's second asking, the SealGuard's: not the bytes a browser built
// days ago, but the recipients and keys the send actually carries now, and a
// seal that cannot be made is the refusal, not the plaintext underneath it.
package sendqueue

import (
	"context"
	"errors"
	"fmt"

	"github.com/ProtonMail/go-crypto/openpgp"

	"github.com/muava12/pl_mail/server/internal/mailcrypto"
	"github.com/muava12/pl_mail/server/internal/store"
)

// Sealer is the send path's crypto step: the policies it settles, the keys it
// reads, and the seal it puts on a message that must carry one.
type Sealer struct {
	// Store reads the policies and the keys, and the sender of the account the
	// send is for.
	Store *store.Store
	// Keys is the process's table of opened keyrings, the half a seal that
	// signs needs: the sender's key, open, in this process.
	Keys *mailcrypto.KeyringCache
}

// SealForSend decides what one send goes out as, and gives the bytes that are
// the answer: the message unchanged when the policy keeps it in the clear, the
// wrapped form when it must be sealed, and the refusal when it cannot be. The
// refusal is an error the caller stores on the row: a send that is refused is
// a row that says why, not one that went out unsealed.
func (s *Sealer) SealForSend(ctx context.Context, p store.PendingSubmission, raw []byte) ([]byte, error) {
	if s.Store == nil {
		return raw, nil
	}
	userID, err := s.Store.UserIDForAccount(ctx, p.AccountID)
	if err != nil {
		return nil, err
	}

	recipients := append(append([]string{}, p.To...), p.Cc...)
	if len(recipients) == 0 {
		// A send with no recipients is the worker's own to answer, not the
		// seal's: nothing to seal is a message that has nowhere to go.
		return raw, nil
	}

	policies, hasKey, err := s.Store.SendKeyPolicies(ctx, userID, recipients)
	if err != nil {
		return nil, fmt.Errorf("read the send's policies: %w", err)
	}

	// The signer, when the keyring has one open for the sender: the keyring's
	// row is the person's, and the sender is the address the send goes out
	// from, which is the one a key signs for.
	var signer *openpgp.Entity
	signerAvailable := false
	if s.Keys != nil {
		if keyring, ok := s.Keys.Get(userID); ok {
			if entity, found := keyring.SignerFor(p.From); found {
				signer = entity
				signerAvailable = true
			}
		}
	}

	plan, err := mailcrypto.ResolveSendPlan(policies, hasKey, signerAvailable)
	if err != nil {
		// A refusal: the send must not go out as it was built. The caller
		// stores the code, and the row keeps its pending state to be settled
		// when the seal can be made, not one that went out unsealed.
		return nil, err
	}
	if !plan.Encrypt && !plan.Sign {
		return raw, nil
	}

	if plan.Encrypt {
		// The keys the seal encrypts to: every recipient's, the current contact
		// keys and the recipients' own active keys, the two places a key for an
		// address lives.
		recipientKeys, err := s.Store.RecipientKeys(ctx, userID, recipients)
		if err != nil {
			return nil, fmt.Errorf("read the recipient keys: %w", err)
		}
		return mailcrypto.SealMessage(raw, recipientKeys, signer, plan)
	}
	return mailcrypto.SealMessage(raw, nil, signer, plan)
}

// RefusalCode is the stored word a seal refusal carries, the column's
// vocabulary the worker writes to send_failure: short, stable, one the
// operator reads, never a sentence cut in half (#49).
func RefusalCode(err error) string {
	var refusal mailcrypto.Refusal
	if errors.As(err, &refusal) {
		return refusal.Code
	}
	return "seal_failed"
}

// RefusalDetail is the log half of a seal refusal: what, to which recipients,
// and why. It is the log's, not the column's, and it is what an operator
// needs to settle the row.
func RefusalDetail(err error) string {
	var refusal mailcrypto.Refusal
	if errors.As(err, &refusal) {
		return refusal.Detail
	}
	return err.Error()
}
