**Deleting a message from a mail app over JMAP no longer brings it back on the next sync, and a mail
app can now list a single folder.** The Go server's `Email/set` ignored `destroy`: it answered no
`destroyed` list and left the message where it was, so a client that deleted it received the message
again on the next sync. A destroy now files the message into Trash and answers both `destroyed` and
`notDestroyed`, which is what the PHP server has always done, because plMail keeps the only local
copy of mail its provider still holds. `Email/query` also filtered on the full-text condition alone,
so no client could ask for one folder: `inMailbox`, `hasKeyword`, `notKeyword`, `before`, `after`,
`from`, `to`, `cc`, `bcc`, `subject`, `body`, `minSize` and `maxSize` are answered now, and a
condition the port cannot honour is still refused by name rather than ignored.

Seven standard methods that answered an empty `serverFail` are registered. `Mailbox/query`,
`EmailSubmission/query`, `Mailbox/changes`, `Thread/changes` and `Identity/changes` answer with real
results; `Email/queryChanges` answers `cannotCalculateChanges`, which is the signal a client already
gets from `canCalculateChanges` on `Email/query`; `Email/copy` answers `unsupportedMethod` and names
`Email/import` as the way to copy a message. No schema change.
[#187](https://github.com/muava12/pl_mail/issues/187).
