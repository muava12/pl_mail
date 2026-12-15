**A change made here now reaches a Microsoft 365 mailbox and a JMAP server, so no account keeps its
reads, stars and moves to itself.** The write-back carried IMAP and Gmail only, which left two
providers behind: an account on either drifted from its server a little more each day. A Microsoft
account now carries a read and a star as `isRead` and the follow-up flag Exchange models a star
with, in one `PATCH` per message, and a move as `POST /messages/{id}/move` naming the folder the
folder sync bound — or Exchange's own `deleteditems` for the trash. A JMAP account carries the
same two as the keywords `$seen` and `$flagged`, and a move as the `mailboxIds` entry leaving and
the other arriving, in one `Email/set` per message. The same two markers on the message row decide
what is carried, and a marker clears only once the provider has answered, so a pass that lost a
token or a password reports the provider's own sentence and the next pass tries again. Both
providers are marked for the write-back now, which they were not while nothing could carry them.
No schema change. [#233](https://github.com/muava12/pl_mail/issues/233).
