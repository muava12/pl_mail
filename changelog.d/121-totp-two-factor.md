**An account can be protected by an authenticator app, and signing in then asks for the six digits
as well as the password.** Enrolment hands back an `otpauth://` URI, the same URI as a QR image, and
the secret for anyone typing it in by hand; confirming it with a code mints ten recovery codes,
shown once and stored as digests, so a lost phone is not a locked account. Signing in with email,
password and the code is one call: the password alone answers `twoFactorRequired`, not a refusal, and
the sign-in screen draws the code field on that answer. A code is spent when it opens a login, so the
same six digits cannot be replayed inside their thirty seconds, and a recovery code works once.

The second factor covers the browser only. An app password still authenticates over Basic or Bearer
with no code, which is what keeps IMAP and JMAP clients, and a person whose phone is gone, reading
mail. The secret is sealed with `APP_ENCRYPTION_KEY` in `user.totp_secret`, the confirmation date in
`user.totp_confirmed_at`, the code digests in `user.backup_codes`, and the last spent step in the
`totp.last_step` key of the `user.settings` bag: the frozen schema has no column for that one.
Re-enrolling replaces the secret and every recovery code with it. No schema change.
[#121](https://github.com/muava12/pl_mail/issues/121)
