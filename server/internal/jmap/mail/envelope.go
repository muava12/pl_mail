package mail

import (
	"encoding/json"
	"strconv"

	jmapserver "github.com/yno9/go-jmapserver"
)

// The request envelope: the account a call names, resolved the way the reference
// resolves it, so every method starts from an account it may answer for.

// resolveAccount reads "accountId" the way AccountResolver::resolve() does
// (src/Jmap/Account/AccountResolver.php:23-36): the string is required, and an
// id this handler does not serve is accountNotFound.
func (h *Handler) resolveAccount(args json.RawMessage) (jmapserver.Account, int32, error) {
	var envelope struct {
		AccountID json.RawMessage `json:"accountId"`
	}
	_ = json.Unmarshal(args, &envelope) // a malformed envelope reaches the required-string error below, as a missing one does

	var accountID string
	if isNull(envelope.AccountID) || json.Unmarshal(envelope.AccountID, &accountID) != nil || accountID == "" {
		return jmapserver.Account{}, 0, &MethodError{
			Type:        CodeInvalidArguments,
			Description: `A string "accountId" is required.`,
		}
	}

	for _, account := range h.AccountList {
		if string(account.ID) != accountID {
			continue
		}

		number, err := strconv.ParseInt(accountID, 10, 32)
		if err != nil {
			// A JMAP account id is the mail account row id in the reference
			// (AccountResolver compares the string, and every method then
			// casts it). A configured id that is not a number cannot name an
			// account row.
			return jmapserver.Account{}, 0, &MethodError{
				Type:        CodeAccountNotFound,
				Description: `No account "` + accountID + `" for this user.`,
			}
		}

		return account, int32(number), nil
	}

	return jmapserver.Account{}, 0, &MethodError{
		Type:        CodeAccountNotFound,
		Description: `No account "` + accountID + `" for this user.`,
	}
}

// isNull reports an absent or JSON null value. PHP's "??" and its null checks
// treat the two the same.
func isNull(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return true
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return false
	}
	return value == nil
}
