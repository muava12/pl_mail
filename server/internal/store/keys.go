package store

import (
	"context"
	"fmt"

	"github.com/muava12/pl_mail/server/internal/mailcrypto"
)

// keysForAddressQuery reads the public keys plMail holds for one address on one
// account, from the two tables that can hold one.
//
// address_key first: a message a person sent themselves is signed with their own
// key, and only an active key counts — a compromised one still decrypts old mail
// but nothing it signed is shown as verified (AddressKeyStatus).
//
// contact_key second: the key held for the sender, and only the current one. A
// Changed key is a key waiting for the person to accept it, and using it here
// would let a key that arrived by mail verify the mail that brought it.
const keysForAddressQuery = `
	SELECT akb.email, ak.public_key
	  FROM address_key ak
	  JOIN address_key_binding akb ON akb.address_key_id = ak.id
	  JOIN account a ON a.usr_id = ak.usr_id
	 WHERE a.id = $1 AND lower(akb.email) = lower($2) AND ak.status = 'active'
	UNION ALL
	SELECT ck.email, ck.public_key
	  FROM contact_key ck
	  JOIN account a ON a.usr_id = ck.usr_id
	 WHERE a.id = $1 AND lower(ck.email) = lower($2) AND ck.status = 'current'`

// KeysForAddress returns the public keys held for an address, as the signature
// check needs them. Only the public half is read; nothing here can open the
// person's own private key.
//
// No row is not an error: a sender plMail has no key for is the ordinary case,
// and it is what a signature check reports as an unknown key.
func (s *Store) KeysForAddress(ctx context.Context, accountID int32, email string) ([]mailcrypto.Key, error) {
	email = normalizeAddress(email)
	if email == "" {
		return nil, nil
	}

	rows, err := s.pool.Query(ctx, keysForAddressQuery, accountID, email)
	if err != nil {
		return nil, fmt.Errorf("keys for %s: %w", email, err)
	}
	defer rows.Close()

	var keys []mailcrypto.Key
	for rows.Next() {
		var key mailcrypto.Key
		if err := rows.Scan(&key.Address, &key.PublicKey); err != nil {
			return nil, fmt.Errorf("read key for %s: %w", email, err)
		}
		keys = append(keys, key)
	}

	return keys, rows.Err()
}
