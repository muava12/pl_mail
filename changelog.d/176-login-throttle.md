**A password that keeps being wrong now slows down instead of being checked for ever.** Ten wrong
passwords in fifteen minutes for one address from one place is a guess loop, and `POST
/api/auth/login` answers it with `429` and a `Retry-After` header instead of another `401`, so a
screen can tell a rate limit from a wrong password and say when to try again. A password that is
in fact right is refused inside the same window, because a wall that let one through would hand a
guesser a free oracle. The table is the one the encryption screen's unlock already keeps, now shared
by both: it lives in this process's memory, so a restart forgets it.

An app password is not throttled by it. A mail client's `Basic` or `Bearer` credential never reaches
the sign-in route, so a throttled browser cannot lock a mail client out of the same mailbox.
No schema change. [#176](https://github.com/muava12/pl_mail/issues/176)
