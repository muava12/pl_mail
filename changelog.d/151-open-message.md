**A message opens when you click it, and it reads.** The list drew real rows, but a row was not a
link: clicking one left you on the inbox. Opening a conversation by hand drew its subject, sender
and date over an empty page, because the thread route answered the headers and no body. A row now
opens its conversation, and the message carries what it says: the sanitised body, its reply history
folded behind the toggle, its attachments as downloads, and the images the body references. Those
images had one more break of their own. They are served by `/mail/attachment/{id}`, which took only
an app password, so a browser drawing a message got 401 on every inline picture; that path now also
accepts the session cookie, scoped to the account the session owns. No schema change.
[#151](https://github.com/muava12/pl_mail/issues/151)
