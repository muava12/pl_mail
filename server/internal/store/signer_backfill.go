package store

import (
	"context"
	"fmt"
)

// BackfillSignerHex spells the message.signer values that hold a signing key's
// fingerprint as its raw bytes in the lower case hex the rest of plMail keeps a
// fingerprint in, and answers how many rows it rewrote (#214).
//
// Those rows were written before the signer was spelled in hex, so their bytes
// are not text a UI can show: they read as mojibake beside a
// contact_key.fingerprint that is hex, and a signature that was verified looks
// unmatched. The rewrite is the bytes the column already holds, spelled as hex,
// which is what makes them comparable again. It cannot rebuild a fingerprint the
// old writer had to replace with U+FFFD on the way in, so such a row holds hex of
// what survived instead of garbage.
//
// Idempotent by the predicate, not by remembering a previous run: a value that is
// already hex is not selected, so a second run rewrites nothing. updated_at is
// left alone on purpose, because this corrects a spelling rather than changing
// the message, and a repair must not reorder a mailbox.
func (s *Store) BackfillSignerHex(ctx context.Context) (int64, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE message
		   SET signer = encode(convert_to(signer, 'UTF8'), 'hex')
		 WHERE signer IS NOT NULL
		   AND signer !~* '^[0-9a-f]+$'`)
	if err != nil {
		return 0, fmt.Errorf("spell message.signer as hex: %w", err)
	}

	return tag.RowsAffected(), nil
}
