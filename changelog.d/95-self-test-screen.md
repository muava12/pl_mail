**A new `/admin/self-test` screen proves the server from the browser instead of a shell.** The screen runs the checks the scripts run by hand and shows each one as a pass, a skip or the error a server gave back: a database ping, a login to every account's IMAP server, a login to every account's submission server, the send queue's depth with the age of the oldest waiting request, and how many push clients are connected. The same report is offered as plain text to copy into an issue.

The whole run is read only. Each login opens a connection, authenticates and closes it; the submission check stops before an envelope, so nothing is sent; no row is written and the frozen schema is unchanged. A row says `skip` where an account has no server of that kind, which is not a failure. The stored passwords are opened in memory and appear in no answer or log line.

`GET /api/admin/selftest` answers 401 without a session and 403 for a session whose user carries no `ROLE_ADMIN` in `"user".roles`, like the other operator routes. No schema change.
[#95](https://github.com/muava12/pl_mail/issues/95).
