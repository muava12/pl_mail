**The inbox is full when setup finishes.** Setup stored the IMAP host, port, user and a sealed
password and then stopped: a new owner signed in to an empty inbox and stayed there until somebody ran
`plmail imap-import` by hand. The import now starts with the account, and it is that command's body —
one `sync.Importer` over the same IMAP client — not a second implementation. The shell shows where the
ledger is while it runs: pages stored, and messages stored out of the mailbox's own total. A mail
server that refuses the connection or fails a page puts its own sentence next to the account and
offers one button; that button resumes from the ledger, so the pages already stored are never fetched
again. Asking twice does not import twice: the in-process guard and the mailbox's existing advisory
claim (class 8301) both refuse the second start. An installation set up before this change gets its
INBOX row from the import itself, so the retry works there too. No schema change.
[#75](https://github.com/muava12/pl_mail/issues/75).
