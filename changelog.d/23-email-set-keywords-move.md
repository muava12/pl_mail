**Filing a message into any folder works over JMAP, and both folders' counters follow it.** A
client could only name one mailbox before, and the write path never checked that it belonged to the
account; a message filed into Trash or any other folder now leaves the folder it was in, arrives
once in the folder it was sent to, and updates the message counts of both. Moving a message to the
folder it is already in keeps the single membership row it had. A keyword patch is now checked
whole: `$seen`, `$flagged` and `$draft` are stored, and any other keyword is refused with
`invalidProperties` instead of being ignored while the rest of the patch was applied. No schema
change. [#23](https://github.com/muava12/pl_mail/issues/23).
