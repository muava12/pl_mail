package auth

import (
	"context"
	"fmt"
)

// Account is one mail account a signed-in user owns. It is the unit a request is
// scoped to: every route that reads mail answers for one of these and for no
// other account on the server.
type Account struct {
	ID    int32
	Email string
}

// AccountsOf lists the mail accounts this user owns, the primary one first.
//
// It reads the row per call rather than a list held since boot: an account
// created while the server runs has to answer on the next request, and a
// credential for a user who has no account yet must answer 401, not somebody
// else's mail.
func (s *Service) AccountsOf(ctx context.Context, userID int32) ([]Account, error) {
	rows, err := s.db.Query(ctx, `
		SELECT id, COALESCE(email, username) FROM account
		WHERE usr_id = $1
		ORDER BY is_primary DESC, id`, userID)
	if err != nil {
		return nil, fmt.Errorf("list accounts of user %d: %w", userID, err)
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
