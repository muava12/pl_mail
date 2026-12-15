package store

import (
	"context"
	"fmt"

	"github.com/muava12/pl_mail/server/internal/mailcrypto"
)

// SendKeyPolicies settles the send path's question for one batch of
// recipients: each one's policy, and whether the person has a key to encrypt
// to. The policy and the key are two different things, and the split is the
// reference's: the policy is what the person set, which lives on the
// recipient's key row whatever state the key is in, and the key is the one
// plMail may actually use, which is the current contact key or the recipient's
// own active key. A recipient whose key is changed, waiting to be accepted, is
// a policy that stands and a key that is not usable yet, and that is the send
// the always's refusal is built for, not a clear it slips through.
func (s *Store) SendKeyPolicies(ctx context.Context, userID int32, recipients []string) (map[string]mailcrypto.Policy, map[string]bool, error) {
	clean := uniqueAddresses(recipients)
	if len(clean) == 0 {
		return map[string]mailcrypto.Policy{}, map[string]bool{}, nil
	}

	policies := make(map[string]mailcrypto.Policy, len(clean))
	hasKey := make(map[string]bool, len(clean))

	// The policy: the newest row the recipient has, whatever its state, because
	// the policy is the setting the person made and outlives one key's state.
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT ON (lower(email)) lower(email), encrypt, sign, scheme
		FROM contact_key
		WHERE usr_id = $1 AND lower(email) = ANY($2)
		ORDER BY lower(email), updated_at DESC, id DESC`,
		userID, clean)
	if err != nil {
		return nil, nil, fmt.Errorf("read the policies: %w", err)
	}
	for rows.Next() {
		var email, enc, sign, scheme string
		if err := rows.Scan(&email, &enc, &sign, &scheme); err != nil {
			return nil, nil, fmt.Errorf("read a policy: %w", err)
		}
		policies[email] = mailcrypto.Policy{
			Encrypt: enc,
			Sign:    sign,
			Scheme:  mailcrypto.PgpScheme(scheme),
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	rows.Close()

	// The key: the usable half, the current contact keys, and the recipients'
	// own active keys, the two places a key for an address may stand.
	usable, err := s.pool.Query(ctx, `
		SELECT lower(email) FROM contact_key
		WHERE usr_id = $1 AND status = 'current' AND lower(email) = ANY($2)
		UNION
		SELECT lower(akb.email) FROM address_key ak
		JOIN address_key_binding akb ON akb.address_key_id = ak.id
		WHERE ak.usr_id = $1 AND ak.status = 'active' AND lower(akb.email) = ANY($2)`,
		userID, clean)
	if err != nil {
		return nil, nil, fmt.Errorf("read the usable keys: %w", err)
	}
	for usable.Next() {
		var address string
		if err := usable.Scan(&address); err != nil {
			return nil, nil, fmt.Errorf("read a usable key: %w", err)
		}
		hasKey[address] = true
	}
	if err := usable.Err(); err != nil {
		return nil, nil, err
	}
	usable.Close()

	// A recipient with no policy of their own gets the default, which is the
	// frozen column's default: auto over auto in PGP/MIME. The default is the
	// answer for a recipient plMail has no key for, and the auto's fallback is
	// the clear, which is what the recipient gets.
	for _, email := range clean {
		if _, ok := policies[email]; !ok {
			policies[email] = mailcrypto.DefaultPolicy
		}
	}
	return policies, hasKey, nil
}

// RecipientKeys answers the public keys the send path encrypts to, for one
// batch of recipients: the current contact keys and the recipients' own active
// keys, the two places a key for an address lives.
func (s *Store) RecipientKeys(ctx context.Context, userID int32, recipients []string) ([]mailcrypto.Key, error) {
	clean := uniqueAddresses(recipients)
	if len(clean) == 0 {
		return nil, nil
	}

	rows, err := s.pool.Query(ctx, `
		SELECT email, public_key FROM contact_key
		WHERE usr_id = $1 AND status = 'current' AND lower(email) = ANY($2)
		UNION ALL
		SELECT lower(akb.email), ak.public_key
		FROM address_key ak
		JOIN address_key_binding akb ON akb.address_key_id = ak.id
		WHERE ak.usr_id = $1 AND ak.status = 'active' AND lower(akb.email) = ANY($2)`,
		userID, clean)
	if err != nil {
		return nil, fmt.Errorf("read the recipient keys: %w", err)
	}
	defer rows.Close()

	var out []mailcrypto.Key
	for rows.Next() {
		var key mailcrypto.Key
		if err := rows.Scan(&key.Address, &key.PublicKey); err != nil {
			return nil, fmt.Errorf("read a recipient key: %w", err)
		}
		out = append(out, key)
	}
	return out, rows.Err()
}

// UserIDForAccount is the account's owner, the row the keyring and the
// contact keys hang on. A send path that seals mail needs the owner, not the
// account, because the keyring is the person's.
func (s *Store) UserIDForAccount(ctx context.Context, accountID int32) (int32, error) {
	var userID int32
	err := s.pool.QueryRow(ctx, `SELECT usr_id FROM account WHERE id = $1`, accountID).Scan(&userID)
	if err != nil {
		return 0, fmt.Errorf("read the account's owner: %w", err)
	}
	return userID, nil
}

// uniqueAddresses is the recipients, deduplicated and lower-cased, the form
// the policy and key maps are keyed on.
func uniqueAddresses(recipients []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(recipients))
	for _, raw := range recipients {
		email := normalizeAddress(raw)
		if email == "" || seen[email] {
			continue
		}
		seen[email] = true
		out = append(out, email)
	}
	return out
}

// validatePolicy keeps a policy write to the column's vocabulary: an empty
// field is the default, and a value outside the three is the screen's error,
// which is answered before it reaches a row.
func validatePolicy(encrypt, sign, scheme string) (mailcrypto.Policy, error) {
	pol := mailcrypto.Policy{
		Encrypt: encrypt,
		Sign:    sign,
		Scheme:  mailcrypto.PgpScheme(scheme),
	}
	if pol.Encrypt == "" {
		pol.Encrypt = mailcrypto.PolicyAuto
	}
	if pol.Sign == "" {
		pol.Sign = mailcrypto.PolicyAuto
	}
	if pol.Scheme == "" {
		pol.Scheme = mailcrypto.DefaultPolicy.Scheme
	}
	if !validPolicyValue(pol.Encrypt) || !validPolicyValue(pol.Sign) {
		return pol, fmt.Errorf("the policy must be %q, %q or %q",
			mailcrypto.PolicyAuto, mailcrypto.PolicyAlways, mailcrypto.PolicyNever)
	}
	if pol.Scheme != mailcrypto.SchemeMime && pol.Scheme != mailcrypto.SchemeInline {
		return pol, fmt.Errorf("the scheme must be %q or %q", mailcrypto.SchemeMime, mailcrypto.SchemeInline)
	}
	return pol, nil
}

// validPolicyValue is one of the three policy values, nothing else.
func validPolicyValue(v string) bool {
	return v == mailcrypto.PolicyAuto || v == mailcrypto.PolicyAlways || v == mailcrypto.PolicyNever
}
