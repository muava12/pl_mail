package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
)

// Account is one mail account a client may act on.
type Account struct {
	ID    int32
	Email string
}

// AuthAppPassword verifies a plMail app password against the frozen api_token
// table: only the SHA-256 hex is stored, never the secret (ApiToken.php). An
// empty username accepts any token, which is what a Bearer-only client sends.
func (s *Store) AuthAppPassword(ctx context.Context, username, token string) (int32, bool, error) {
	if token == "" {
		return 0, false, nil
	}
	sum := sha256.Sum256([]byte(token))
	hash := hex.EncodeToString(sum[:])

	var userID int32
	err := s.pool.QueryRow(ctx, `
		SELECT u.id
		FROM api_token t
		JOIN "user" u ON u.id = t.usr_id
		WHERE t.token_hash = $1
		  AND t.revoked_at IS NULL
		  AND ($2 = '' OR u.email = $2)
		LIMIT 1`, hash, username).Scan(&userID)
	if err != nil {
		return 0, false, nil // no row, or a database without the table yet
	}

	_, _ = s.pool.Exec(ctx, `UPDATE api_token SET last_used_at = now() WHERE token_hash = $1`, hash)
	return userID, true, nil
}

// PasswordHash reads the stored PHC string of one user. A browser session carries
// a print of the hash it was minted for, so this is the value a request compares
// it with: a cookie minted before the password was reset no longer matches and is
// no session. A row that is gone answers pgx.ErrNoRows, which the caller treats
// as a refusal like any other.
func (s *Store) PasswordHash(ctx context.Context, userID int32) (string, error) {
	var hash string
	err := s.pool.QueryRow(ctx,
		`SELECT password FROM "user" WHERE id = $1 AND deleted_at IS NULL`, userID).Scan(&hash)
	if err != nil {
		return "", fmt.Errorf("password hash of user %d: %w", userID, err)
	}
	return hash, nil
}

// AccountsList is every connected account, whatever user owns it. buildMux reads
// it once at boot, only to warn when no account exists yet, so every JMAP request
// answers 401 until first-run setup creates one. The accounts a request may act
// on come from auth.Service.AccountsOf, which scopes them to the token's user
// (issue #30).
func (s *Store) AccountsList(ctx context.Context) ([]Account, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, COALESCE(email, username) FROM account ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list accounts: %w", err)
	}
	defer rows.Close()

	var out []Account
	for rows.Next() {
		var a Account
		if err := rows.Scan(&a.ID, &a.Email); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
