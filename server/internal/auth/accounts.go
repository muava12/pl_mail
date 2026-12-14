package auth

import (
	"context"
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
	rows, err := s.src.AccountsByUser(ctx, userID)
	if err != nil {
		return nil, err
	}

	out := make([]Account, 0, len(rows))
	for _, row := range rows {
		out = append(out, Account{ID: row.ID, Email: row.Email})
	}
	return out, nil
}
