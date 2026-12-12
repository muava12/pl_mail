**The vacation responder no longer answers mail that arrived before it was switched on.** Importing a
mailbox again, or importing an old one for the first time, used to trigger one reply per sender for
mail that had arrived months ago: the responder looked for an earlier answer to that sender and never
at the message's own `Date`. It now records when it was switched on and stays silent about anything
written before that moment, so a re-import answers only what arrived while you were away. A message
whose date cannot be read is not answered either, because the responder cannot tell whether it is new.
The once-per-sender rule is unchanged: switching the responder off and on again opens a new window,
and a second save of the same settings keeps the current one. No schema change: the start is one more
field in the account's own `settings` bag. [#101](https://github.com/muava12/pl_mail/issues/101).
