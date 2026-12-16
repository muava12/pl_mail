**A second mail account now syncs on its own, and the composer sends from the one you pick.** Adding an
IMAP account in Settings used to leave it empty: the import, the retry and the write-back all resolved
the first account and worked on that one only. Each account now has its own import, its own ledger and
its own progress strip, so a second mailbox fills beside the first and one slow or failing server does
not hold the other back. The composer draws a From for each account and files the message in the
account it is sent from, so the reply leaves from the address it arrived at.

Filters belong to the account they were written on, as the schema always said: a rule made for one
mailbox no longer reads the other's mail, and Settings → Filters shows one account's folders and
labels at a time. The sidebar's Inbox lists every account of the reader, and each mailbox keeps its
own unread count.

No schema change. [#218](https://github.com/muava12/pl_mail/issues/218)
