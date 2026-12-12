**Settings → Accounts lists every mailbox you own, and adds, edits and removes one.** Until now a
person could change the IMAP host of the account setup created, and nothing else, so a self test that
needed a second mailbox, another provider or a clean removal had no way in. The screen lists the
accounts with the primary one marked, adds one with its label, address, incoming IMAP host, port,
username and password, and outgoing SMTP host, port, username and password, edits it, and removes it
after a confirmation. `Test connection` proves the IMAP login and the SMTP login against the servers
that were typed, before anything is saved, and prints the server's own sentence when one fails: a
wrong port reads as a refused port, and a wrong password reads as the provider's refusal.
Passwords are sealed with the same `enc:v1` format setup uses and are never returned; an empty field
keeps the stored secret, and the outgoing password follows the incoming one when it is left empty.
Removing the last account is refused, and removing the primary one promotes the oldest remaining
account. The single IMAP settings screen is gone: Settings → Accounts is the one place, the inbox
prompt for an account with no host links there, and `GET /api/accounts` with `POST`, `PUT` and
`DELETE` on it replace `/api/account/imap`. No schema change.
[#93](https://github.com/muava12/pl_mail/issues/93).
