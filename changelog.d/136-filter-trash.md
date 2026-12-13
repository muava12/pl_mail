**Filters can discard a message now, and the discard is a move to the trash, not a delete.**
Settings → Filters gains a fourth action, **Discard it**: a matching message goes to the account's
trash mailbox, out of the folder it arrived in, and its counters follow it. The discard is the
reference app's own "buang": it is a move to the provider's trash — recoverable from there — not a
permanent delete and not a "leave it unstored", and a message a rule discarded stays listed in the
trash folder and can be deleted from it. If the account has no trash folder yet, the import makes
one; if it has a folder named Trash, that is the one used. Rules keep running only on mail as it
arrives: the first import and every later message, the same way the other actions do. No schema
change. [#136](https://github.com/muava12/pl_mail/issues/136).
