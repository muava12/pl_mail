**Folders: create, rename and delete them, and file a message into any of them, nested ones
included.** The sidebar now draws the account's own folders as a tree, with the unread counter each
mailbox row already stores, and a folder's own list opens from it. The three writes are `Mailbox/set`
on the JMAP surface, so a mail client makes the same ones: a folder is created at the top of the tree
or inside another, a rename moves its whole subtree with it, and a folder that still holds messages
is refused until the caller asks for it to be emptied — the browser asks first and says how many go.
A folder with a role (Inbox, Sent, Drafts, Trash) can be neither renamed nor destroyed. No schema
change. [#88](https://github.com/muava12/pl_mail/issues/88).
