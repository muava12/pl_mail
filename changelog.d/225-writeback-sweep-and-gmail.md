**A change made here now reaches Gmail, and reaches every account on its own.** The write-back
shipped in #141 ran only when somebody pressed **Send again**, and only for IMAP, so an account
connected through Google kept every read, star and move to itself and drifted from the provider a
little more each day. A Gmail account now carries those changes as the label set they are: read is
the `UNREAD` label going off, starred is `STARRED` going on, and a move to the trash is `INBOX` off
and `TRASH` on, in one `messages.modify` call per message. The same two markers on the message row
decide what is carried, and a marker clears only once Gmail has answered, so a pass that lost its
token reports Gmail's own sentence and the next pass tries again. The pass also runs on the send
queue's own tick now, one pass per account at a time, so the button is a convenience and not the
mechanism: a person who never opens Settings still gets their changes carried within half a minute.
Microsoft Graph and JMAP accounts are still not carried out, and their markers stay unset rather
than counting work nothing can do. No schema change.
[#225](https://github.com/muava12/pl_mail/issues/225).
