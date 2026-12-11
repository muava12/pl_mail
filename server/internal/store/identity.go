package store

import (
	"context"
	"fmt"
)

// Identity is one address a client may send from. In the reference an account's
// identity carries the user's display name and signature (IdentityGetMethod.php),
// and the signature lives on the user row, not on the account.
type Identity struct {
	AccountID int32
	Name      string
	Email     string
	Signature string
}

// Identities lists the sendable identities of one account.
func (s *Store) Identities(ctx context.Context, accountID int32) ([]Identity, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT a.id, COALESCE(NULLIF(trim(u.name_first || ' ' || u.name_last), ''), u.email),
		       COALESCE(a.email, a.username), COALESCE(u.signature, '')
		FROM account a
		JOIN "user" u ON u.id = a.usr_id
		WHERE a.id = $1`, accountID)
	if err != nil {
		return nil, fmt.Errorf("list identities: %w", err)
	}
	defer rows.Close()

	var out []Identity
	for rows.Next() {
		var id Identity
		if err := rows.Scan(&id.AccountID, &id.Name, &id.Email, &id.Signature); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// UpdateIdentity writes the two properties the port can persist: the display
// name (user.name_first/last) and the signature (user.signature). A nil field is
// left as it is, which is how JMAP's partial update behaves.
func (s *Store) UpdateIdentity(ctx context.Context, accountID int32, name, signature *string) error {
	var userID int32
	if err := s.pool.QueryRow(ctx, `SELECT usr_id FROM account WHERE id = $1`, accountID).Scan(&userID); err != nil {
		return fmt.Errorf("account %d: %w", accountID, err)
	}

	if name != nil {
		first, last := splitName(*name)
		if _, err := s.pool.Exec(ctx,
			`UPDATE "user" SET name_first = $2, name_last = $3, updated_at = now() WHERE id = $1`,
			userID, first, last); err != nil {
			return fmt.Errorf("update identity name: %w", err)
		}
	}
	if signature != nil {
		if _, err := s.pool.Exec(ctx,
			`UPDATE "user" SET signature = $2, updated_at = now() WHERE id = $1`,
			userID, *signature); err != nil {
			return fmt.Errorf("update identity signature: %w", err)
		}
	}
	return nil
}

// splitName divides a display name on the last space, which is what the reference
// does for the two columns it stores.
func splitName(name string) (first, last string) {
	for i := len(name) - 1; i >= 0; i-- {
		if name[i] == ' ' {
			return name[:i], name[i+1:]
		}
	}
	return name, ""
}
