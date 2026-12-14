//go:build integration

package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// These tests prove the statements that moved out of internal/auth (#172) at the
// level they now live: the rows they write, read and refuse. The rules that decide
// what a caller may do with those rows are proved in internal/auth, against the
// same schema.

// authUser makes one person for a test and registers the cleanup of everything
// written under it.
func authUser(t *testing.T, s *Store) (int32, string) {
	t.Helper()
	ctx := context.Background()
	email := fixtureEmail("store-auth")

	var userID int32
	err := s.pool.QueryRow(ctx, `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, 'argon2id-placeholder', 'Store', 'Auth', now(), now())
		RETURNING id`, email).Scan(&userID)
	if err != nil {
		t.Fatalf("insert user: %v", err)
	}
	cleanupUser(t, s, userID)
	return userID, email
}

// The two lookups sign-in and the session guard use must answer the row with its
// stored hash, compare the address case-insensitively, and refuse a row that is
// gone with the sentinel a caller maps.
func TestIntegrationUserLookups(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	userID, email := authUser(t, s)

	byAddress, err := s.UserByEmail(ctx, email)
	if err != nil {
		t.Fatalf("read by address: %v", err)
	}
	if byAddress.ID != userID || byAddress.PasswordHash != "argon2id-placeholder" {
		t.Fatalf("by address: got id %d hash %q, want %d and the stored hash",
			byAddress.ID, byAddress.PasswordHash, userID)
	}

	shouted, err := s.UserByEmail(ctx, "  "+strings.ToUpper(email)+" ")
	if err != nil {
		t.Fatalf("read by shouted address: %v", err)
	}
	if shouted.ID != userID {
		t.Fatalf("case-insensitive lookup answered user %d, want %d", shouted.ID, userID)
	}

	byID, err := s.UserByID(ctx, userID)
	if err != nil {
		t.Fatalf("read by id: %v", err)
	}
	if byID.Email != email {
		t.Fatalf("by id: got %q, want %q", byID.Email, email)
	}

	if _, err := s.UserByEmail(ctx, fixtureEmail("nobody")); !errors.Is(err, ErrNoUser) {
		t.Fatalf("unknown address: got %v, want ErrNoUser", err)
	}
	if _, err := s.UserByID(ctx, -1); !errors.Is(err, ErrNoUser) {
		t.Fatalf("unknown id: got %v, want ErrNoUser", err)
	}

	// A row that was deleted between two requests is no user: the session guard
	// reads this answer as "sign in again".
	if _, err := s.pool.Exec(ctx, `UPDATE "user" SET deleted_at = now() WHERE id = $1`, userID); err != nil {
		t.Fatalf("delete user: %v", err)
	}
	if _, err := s.UserByID(ctx, userID); !errors.Is(err, ErrNoUser) {
		t.Fatalf("deleted row: got %v, want ErrNoUser", err)
	}
}

// A credential is stored as a digest, listed with its hint, and a revocation
// happens once.
func TestIntegrationAppPasswordLifecycle(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	userID, _ := authUser(t, s)

	row, err := s.AddAppPassword(ctx, userID, NewAppPassword{
		Name: "Laptop", Hint: "abcdef", TokenHash: fmt.Sprintf("hash-%d", time.Now().UnixNano()),
	})
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	if row.ID == 0 || row.Name != "Laptop" || row.Hint != "abcdef" || row.CreatedAt.IsZero() {
		t.Fatalf("add answered %+v", row)
	}

	rows, err := s.AppPasswordRows(ctx, userID)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(rows) != 1 || rows[0].ID != row.ID || rows[0].RevokedAt != nil {
		t.Fatalf("list answered %+v, want the one live credential", rows)
	}

	revoked, err := s.RevokeAppPassword(ctx, userID, row.ID)
	if err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if !revoked {
		t.Fatal("the first revocation answered false")
	}
	revoked, err = s.RevokeAppPassword(ctx, userID, row.ID)
	if err != nil {
		t.Fatalf("revoke twice: %v", err)
	}
	if revoked {
		t.Fatal("a second revocation answered true, so a revoked credential can be revoked again")
	}

	// The row stays: the screen shows what was ended and when.
	rows, err = s.AppPasswordRows(ctx, userID)
	if err != nil {
		t.Fatalf("list after revoke: %v", err)
	}
	if len(rows) != 1 || rows[0].RevokedAt == nil {
		t.Fatalf("after revoke: %+v, want one row carrying revoked_at", rows)
	}
}

// A password change lands only while the row still carries the hash the caller
// proved, which is what stops two racing changes from both winning.
func TestIntegrationChangeUserPasswordMatchesTheOldHash(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	userID, _ := authUser(t, s)

	written, err := s.ChangeUserPassword(ctx, userID, "a-hash-that-never-was", "next")
	if err != nil {
		t.Fatalf("change with a stale hash: %v", err)
	}
	if written {
		t.Fatal("a change with a stale hash answered true")
	}

	written, err = s.ChangeUserPassword(ctx, userID, "argon2id-placeholder", "next")
	if err != nil {
		t.Fatalf("change: %v", err)
	}
	if !written {
		t.Fatal("the change with the stored hash answered false")
	}
	row, err := s.UserByID(ctx, userID)
	if err != nil {
		t.Fatalf("read after change: %v", err)
	}
	if row.PasswordHash != "next" {
		t.Fatalf("after change: hash %q, want next", row.PasswordHash)
	}
}

// A reset writes the new hash and ends every live credential in one transaction,
// and it names the row it wrote.
func TestIntegrationResetPasswordRevokesLiveCredentials(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	userID, email := authUser(t, s)

	if _, err := s.AddAppPassword(ctx, userID, NewAppPassword{
		Name: "Live", Hint: "abcdef", TokenHash: fmt.Sprintf("live-%d", time.Now().UnixNano()),
	}); err != nil {
		t.Fatalf("add: %v", err)
	}

	reset, err := s.ResetPassword(ctx, email, "reset-hash")
	if err != nil {
		t.Fatalf("reset: %v", err)
	}
	if reset.UserID != userID || reset.Email != email || reset.Revoked != 1 {
		t.Fatalf("reset answered %+v, want user %d with one revoked credential", reset, userID)
	}
	row, err := s.UserByID(ctx, userID)
	if err != nil {
		t.Fatalf("read after reset: %v", err)
	}
	if row.PasswordHash != "reset-hash" {
		t.Fatalf("after reset: hash %q, want reset-hash", row.PasswordHash)
	}

	if _, err := s.ResetPassword(ctx, fixtureEmail("nobody"), "reset-hash"); !errors.Is(err, ErrNoUser) {
		t.Fatalf("reset of an unknown address: got %v, want ErrNoUser", err)
	}
}

// The accounts screen's queries: the first account is the primary one, the list
// sorts it first, an empty sealed password keeps the stored one, the secrets are
// read as they were written, and the last account cannot be removed.
func TestIntegrationAccountSettingsQueries(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	userID, _ := authUser(t, s)

	first, err := s.InsertAccount(ctx, userID, AccountWrite{
		Label: "One", Email: "one@plmail.test", Username: "one@plmail.test",
		SealedPassword: "sealed-imap",
		IMAPHost:       "imap.one.test", IMAPPort: 993,
		SMTPHost: "smtp.one.test", SMTPPort: 587, SMTPEncryption: "starttls",
		SMTPUsername: "one@plmail.test", SealedSMTPPassword: "sealed-smtp",
	})
	if err != nil {
		t.Fatalf("insert first: %v", err)
	}
	second, err := s.InsertAccount(ctx, userID, AccountWrite{
		Label: "Two", Email: "two@plmail.test", Username: "two@plmail.test",
		IMAPHost: "imap.two.test", IMAPPort: 993,
		SMTPHost: "smtp.two.test", SMTPPort: 465, SMTPEncryption: "ssl",
		SMTPUsername: "two@plmail.test",
	})
	if err != nil {
		t.Fatalf("insert second: %v", err)
	}

	list, err := s.SettingsAccounts(ctx, userID)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("list answered %d accounts, want 2", len(list))
	}
	if list[0].ID != first || !list[0].IsPrimary {
		t.Fatalf("the list starts with %+v, want the first account as the primary one", list[0])
	}
	if !list[0].IMAP.HasPassword || list[1].IMAP.HasPassword {
		t.Fatalf("HasPassword: got %v and %v, want true then false",
			list[0].IMAP.HasPassword, list[1].IMAP.HasPassword)
	}

	one, err := s.SettingsAccount(ctx, userID, first)
	if err != nil {
		t.Fatalf("read one: %v", err)
	}
	if one.Label != "One" || one.IMAP.Host != "imap.one.test" || one.SMTP.Port != 587 {
		t.Fatalf("read one answered %+v", one)
	}
	if _, err := s.SettingsAccount(ctx, userID, -1); !errors.Is(err, ErrNoSuchAccount) {
		t.Fatalf("unknown account: got %v, want ErrNoSuchAccount", err)
	}

	// Another person's account is not this person's to read or to write.
	otherID, _ := authUser(t, s)
	if _, err := s.SettingsAccount(ctx, otherID, first); !errors.Is(err, ErrNoSuchAccount) {
		t.Fatalf("somebody else's account: got %v, want ErrNoSuchAccount", err)
	}
	updated, err := s.UpdateAccount(ctx, otherID, first, AccountWrite{Label: "Hijacked"})
	if err != nil {
		t.Fatalf("update by another user: %v", err)
	}
	if updated {
		t.Fatal("another user updated this account")
	}

	// An empty sealed password keeps the one already stored, which is how the
	// masked field says "unchanged".
	updated, err = s.UpdateAccount(ctx, userID, first, AccountWrite{
		Label: "One renamed", Email: "one@plmail.test", Username: "one@plmail.test",
		IMAPHost: "imap.one.test", IMAPPort: 993,
		SMTPHost: "smtp.one.test", SMTPPort: 587, SMTPEncryption: "starttls",
		SMTPUsername: "one@plmail.test",
	})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if !updated {
		t.Fatal("the update of an account this person owns answered false")
	}
	imapSealed, smtpSealed, err := s.AccountSecrets(ctx, userID, first)
	if err != nil {
		t.Fatalf("secrets: %v", err)
	}
	if imapSealed == nil || *imapSealed != "sealed-imap" || smtpSealed == nil || *smtpSealed != "sealed-smtp" {
		t.Fatalf("secrets after an empty update: got %v and %v, want the stored boxes", imapSealed, smtpSealed)
	}
	if _, _, err := s.AccountSecrets(ctx, otherID, first); !errors.Is(err, ErrNoSuchAccount) {
		t.Fatalf("somebody else's secrets: got %v, want ErrNoSuchAccount", err)
	}

	// The removal promotes what is left when the primary account goes, and a
	// person with one account cannot lose it.
	if err := s.DeleteAccount(ctx, otherID, first); !errors.Is(err, ErrNoSuchAccount) {
		t.Fatalf("removal by another user: got %v, want ErrNoSuchAccount", err)
	}
	if err := s.DeleteAccount(ctx, userID, second); err != nil {
		t.Fatalf("remove the second account: %v", err)
	}
	if err := s.DeleteAccount(ctx, userID, first); !errors.Is(err, ErrLastAccount) {
		t.Fatalf("removal of the last account: got %v, want ErrLastAccount", err)
	}

	// The same removal on a person with two accounts promotes the remaining one.
	third, err := s.InsertAccount(ctx, userID, AccountWrite{
		Label: "Three", Email: "three@plmail.test", Username: "three@plmail.test",
		IMAPHost: "imap.three.test", IMAPPort: 993,
		SMTPHost: "smtp.three.test", SMTPPort: 587, SMTPEncryption: "starttls",
		SMTPUsername: "three@plmail.test",
	})
	if err != nil {
		t.Fatalf("insert third: %v", err)
	}
	if err := s.DeleteAccount(ctx, userID, first); err != nil {
		t.Fatalf("remove the primary account: %v", err)
	}
	remaining, err := s.SettingsAccounts(ctx, userID)
	if err != nil {
		t.Fatalf("list after removal: %v", err)
	}
	if len(remaining) != 1 || remaining[0].ID != third || !remaining[0].IsPrimary {
		t.Fatalf("after removing the primary account: %+v, want account %d promoted", remaining, third)
	}
}

// The second factor's columns: a staged secret is off until a code proves it, the
// confirmation matches the secret that was staged, and both spends happen once.
func TestIntegrationTwoFactorQueries(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	userID, _ := authUser(t, s)

	state, err := s.TwoFactorState(ctx, userID)
	if err != nil {
		t.Fatalf("read state: %v", err)
	}
	if state.Secret != nil || state.ConfirmedAt != nil || state.LastStep != 0 || len(state.Codes) != 0 {
		t.Fatalf("a fresh account read %+v, want no second factor", state)
	}

	if err := s.StageTwoFactor(ctx, userID, "sealed-secret"); err != nil {
		t.Fatalf("stage: %v", err)
	}
	state, err = s.TwoFactorState(ctx, userID)
	if err != nil {
		t.Fatalf("read staged state: %v", err)
	}
	if state.Secret == nil || *state.Secret != "sealed-secret" || state.ConfirmedAt != nil {
		t.Fatalf("a staged secret read %+v, want it unconfirmed", state)
	}

	// A code minted from a secret that is no longer the staged one confirms
	// nothing: that is what makes a second panel's enrolment refuse the first.
	confirmed, err := s.ConfirmTwoFactor(ctx, userID, "a-secret-that-was-replaced", `["digest"]`)
	if err != nil {
		t.Fatalf("confirm with a stale secret: %v", err)
	}
	if confirmed {
		t.Fatal("a confirmation of a secret that is not the staged one answered true")
	}
	confirmed, err = s.ConfirmTwoFactor(ctx, userID, "sealed-secret", `["digest"]`)
	if err != nil {
		t.Fatalf("confirm: %v", err)
	}
	if !confirmed {
		t.Fatal("the confirmation of the staged secret answered false")
	}
	state, err = s.TwoFactorState(ctx, userID)
	if err != nil {
		t.Fatalf("read confirmed state: %v", err)
	}
	if state.ConfirmedAt == nil || len(state.Codes) != 1 || state.Codes[0] != "digest" {
		t.Fatalf("a confirmed factor read %+v, want the confirmation and its recovery digest", state)
	}

	// A time step is spent once, and only forward.
	spent, err := s.SpendTOTPStep(ctx, userID, 100)
	if err != nil {
		t.Fatalf("spend step: %v", err)
	}
	if !spent {
		t.Fatal("the first spend of a step answered false")
	}
	spent, err = s.SpendTOTPStep(ctx, userID, 100)
	if err != nil {
		t.Fatalf("spend the same step twice: %v", err)
	}
	if spent {
		t.Fatal("a spent step was spent again")
	}
	state, err = s.TwoFactorState(ctx, userID)
	if err != nil {
		t.Fatalf("read state after the spend: %v", err)
	}
	if state.LastStep != 100 {
		t.Fatalf("last step read %d, want 100", state.LastStep)
	}

	// A recovery code is accepted once, and a code the row does not hold is a
	// refusal rather than a write.
	spent, err = s.SpendRecoveryCode(ctx, userID, "digest")
	if err != nil {
		t.Fatalf("spend recovery code: %v", err)
	}
	if !spent {
		t.Fatal("the first spend of a recovery code answered false")
	}
	spent, err = s.SpendRecoveryCode(ctx, userID, "digest")
	if err != nil {
		t.Fatalf("spend the same recovery code twice: %v", err)
	}
	if spent {
		t.Fatal("a spent recovery code was spent again")
	}

	cleared, err := s.ClearTwoFactor(ctx, userID)
	if err != nil {
		t.Fatalf("clear: %v", err)
	}
	if !cleared {
		t.Fatal("clearing a confirmed factor answered false")
	}
	state, err = s.TwoFactorState(ctx, userID)
	if err != nil {
		t.Fatalf("read cleared state: %v", err)
	}
	if state.Secret != nil || state.ConfirmedAt != nil || state.LastStep != 0 || len(state.Codes) != 0 {
		t.Fatalf("a cleared factor read %+v, want nothing left", state)
	}
	cleared, err = s.ClearTwoFactor(ctx, userID)
	if err != nil {
		t.Fatalf("clear twice: %v", err)
	}
	if cleared {
		t.Fatal("clearing a factor that is already off answered true")
	}

	if _, err := s.TwoFactorState(ctx, -1); !errors.Is(err, ErrNoUser) {
		t.Fatalf("state of an unknown user: got %v, want ErrNoUser", err)
	}
}
