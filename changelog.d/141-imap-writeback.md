**Moving, trashing, starring or reading a message here now reaches the mail server.** The Go server
wrote those changes to the database and nowhere else, so a message filed into a folder here sat in
the server's INBOX until another client moved it, and a message marked read here arrived unread in
Thunderbird. A write-back pass now carries them to the IMAP account: read and starred state as a
`STORE` of `\Seen` and `\Flagged`, and a move — a filter's filing, a trash, a restore — as a `MOVE`
from the folder the message arrived in to its new one, with the UID the server answers with kept, so
the next move names the right copy. It is idempotent: the pass asserts the state local truth
describes rather than replaying a log, so running it twice leaves one outcome, and a pass that lost
its connection is run again with nothing lost. A change the server refuses — a full mailbox, a folder
that is gone — is reported with the server's own sentence, the change stays waiting, and the import
strip offers **Send again** with a count of what the server has not taken. Run by hand with
`plmail writeback -account-id N`, or from `POST /api/mail/writeback`. Gmail, Microsoft Graph and
JMAP accounts are not carried out yet: only IMAP. No schema change.
[#141](https://github.com/muava12/pl_mail/issues/141).
