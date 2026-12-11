**The send queue, the server's recent errors and the push connections are readable from a screen instead of a shell.** The new `/admin` screen shows how many send requests are waiting, how many of them carry a failure code, how long the oldest has waited, and the rows at the head of the queue with the short code the worker stored (`credential` points at `APP_ENCRYPTION_KEY`, `no_server` at an account with no SMTP host). It also shows how many clients hold the event stream open right now, and the last 200 lines the server logged.

The log lines come from a bounded ring buffer in the server's memory, fed by the existing process logger: a restart empties it, and nothing new is written to disk.

The screen is behind the admin role. `GET /api/admin/queue`, `/api/admin/logs` and `/api/admin/push` answer 401 without a session and 403 with a session whose user carries no `ROLE_ADMIN` in `"user".roles`; this port creates the first user with `["ROLE_USER"]`, so an operator is granted the role in the database. No schema change.
[#32](https://github.com/muava12/pl_mail/issues/32).
