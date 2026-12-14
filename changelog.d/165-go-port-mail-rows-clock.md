**The Go port's sidebar no longer leads to a dead end, and its topbar shows the real time.** Starred
and Sent were rows that pointed at nothing: the router answered neither address, so both read
"Nothing at this address." Both are lists now, through the same read the Inbox makes — Starred from
the `$flagged` keyword across the account's folders, Sent from the folder that carries the `sent`
role — and an account without that folder gets its own empty state instead of a 404 sentence. The
topbar clock was the literal `8:53 am`: the same reading in every time zone, and no tick. It now
shows the time in the reader's own zone and hour cycle, and advances on every minute. In Settings →
Accounts a stored outgoing password shows the same `•••••••• (saved)` mask as the incoming one; "Same
as the incoming password" is left for an account that has no outgoing secret of its own. No schema
change. [#165](https://github.com/muava12/pl_mail/issues/165).
