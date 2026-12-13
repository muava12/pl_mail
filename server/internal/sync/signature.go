package sync

import (
	"context"
	"log"
	"strings"

	"github.com/muava12/pl_mail/server/internal/mailcrypto"
	"github.com/muava12/pl_mail/server/internal/mailparse"
)

// signCheck answers the question a stored message row has to remember: is this
// message signed, and by whom?
//
// Keys are read once per sender per run. A mailbox imported whole asks the same
// question about the same correspondent a thousand times, and the answer cannot
// change inside one import: nothing in this process writes a key.
type signCheck struct {
	keysByAddress map[string][]mailcrypto.Key
}

// apply reads the keys held for the sender and records what the signature
// check found on the parsed message, so SaveMessage writes the three columns in
// the same insert as the rest of the row.
//
// A lookup that fails leaves the message unchecked rather than unsigned: the
// row keeps NULL, which the schema documents as "unsigned, or not checked yet",
// and the next import tries again. Losing the verdict is acceptable; claiming
// one is not.
func (s *signCheck) apply(ctx context.Context, im *Importer, accountID int32, parsed *mailparse.Parsed) {
	if parsed.Signature == nil {
		return
	}

	address := strings.ToLower(strings.TrimSpace(parsed.FromAddress))
	keys, cached := s.keysByAddress[address]
	if !cached {
		var err error
		keys, err = im.Store.KeysForAddress(ctx, accountID, parsed.FromAddress)
		if err != nil {
			log.Printf("signature check skipped for account %d: %v", accountID, err)

			return
		}
		if s.keysByAddress == nil {
			s.keysByAddress = map[string][]mailcrypto.Key{}
		}
		s.keysByAddress[address] = keys
	}

	result := mailcrypto.Verify(parsed.Signature, parsed.FromAddress, keys)
	parsed.Crypto = result.Crypto
	parsed.SignatureState = result.State
	parsed.Signer = result.Signer
}
