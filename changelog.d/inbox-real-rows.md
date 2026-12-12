**The inbox now draws the signed-in person's own mail.** The root screen used to render thirteen
sample rows compiled into the bundle: senders like "Priya Raman", subjects like "Bookshelf
dimensions". It now asks `/api/mail/list`, a view route that runs `Mailbox/get` for the Inbox id,
`Email/query` for the page of ids and `Email/get` for the rows inside the Go server, so the browser
still holds no app password. The row markup is unchanged. A mailbox with no messages draws the
empty state, never a sample row, and the two fixture files are gone from `web/src/ui`, so no demo
text can reach `dist`.

Membership of the Inbox is read from `message_location`, the table the mailbox counters read, not
from `Email/get`'s `mailboxIds`: an IMAP import writes no `message_label`/`label_binding` row, so
that answer is empty for imported mail.

The thread route at `/threads/:id` reads `Thread/get` and `Email/get` through `/api/mail/thread`
rather than a second fixture. Bodies are not ported yet, so it draws the headers and no body.

`server/scripts/inbox-proof.sh` proves the whole path in a browser against a real server: it seeds
its own database, signs in through the form, and compares the DOM rows with the ids `Email/query`
answers.
