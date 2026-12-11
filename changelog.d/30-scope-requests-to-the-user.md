**Every request now answers only the signed-in person's mail.** A JMAP client could reach any
account on the server: a verified app password answered as the first account in the list, so a
second person's account id returned their mailboxes, their messages and their calendar. A request
now answers the accounts its credential's user owns, and any other account id is refused with
`accountNotFound` and no data, both on the JMAP surface and on the download route. The browser's
search box, month view and composer read the account the session cookie names instead of account
zero. The account list is read per request rather than at boot, so a server started before its first
account existed answers that account once setup creates it instead of refusing its password forever.
No schema change. [#30](https://github.com/muava12/pl_mail/issues/30).
