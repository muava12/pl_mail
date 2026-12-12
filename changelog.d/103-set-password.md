**A forgotten password can be replaced from the server, without hand-editing a database.** The new
subcommand `plmail set-password -email <address>` reads the new password from stdin, writes it with
the same hash the first-run form writes, and ends every credential the old password had minted: all
app passwords of that user, and every browser session. A session cookie now carries a fingerprint of
the password hash it was minted for, so a cookie from before the reset is no longer a session, and
signing in again is the only way back. Nothing else about the account is touched: its messages, its
accounts and its settings stay as they were.

Operators run it where the server can see the database:

```bash
openssl rand -base64 18 | docker compose -p plmail-go-t39 exec -T plmail-go \
  /usr/local/bin/plmail set-password -email owner@example.org
```

It prints the address and how many app passwords it revoked, and nothing else. No schema change.
[#103](https://github.com/karatektus/pl_mail/issues/103)
