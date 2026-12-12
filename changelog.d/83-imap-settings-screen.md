**An account made before the setup import can now be given its mail server.** Setup is the only
screen that wrote an account's IMAP host, port, username and sealed password, and it refuses a second
call; an account created before that import existed therefore held none of them, nothing could fetch
its mail, and its inbox stayed empty for good. Settings → Mail server is the form that fills those
four values in later. It shows what is stored with the password masked, and a save seals a typed
password through the same `enc:v1` path setup uses — the password is never read back and never
logged. A field left empty keeps the secret already stored, so changing the port does not forget the
password. Saving also starts the import, through the same call `POST /api/mail/import` makes, so it
resumes from the mailbox's ledger and joins a run already in flight instead of importing twice; the
form shows that run's pages and stored count beside it. The inbox of an account with no host now says
so and links to the form, instead of drawing an empty list that read as "no mail". No schema change.
[#83](https://github.com/muava12/pl_mail/issues/83).
