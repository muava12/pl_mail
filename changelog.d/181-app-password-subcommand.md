**The console mints a JMAP app password, and the self test says when the file and the row
disagree.** The Go server's app password lived in `api_token` as a SHA-256 digest and nowhere else,
so the only ways to get one were the Settings screen and hand-written SQL. On box-03 the file the
client read had drifted away from every row, and each JMAP request answered 401 with no clue which
half was stale. `plmail app-password -email <address> [-name <label>] [-write <path>]` now mints one
and prints it once, writing it to the file with mode 600 when asked. The **Self test** screen reads
the file named by `PLMAIL_APP_PASSWORD_FILE`, hashes it and looks the digest up, so a stale file
reads as `no valid app password; file <path> does not match any token` instead of a bare 401.
No schema change. [#181](https://github.com/muava12/pl_mail/issues/181)
