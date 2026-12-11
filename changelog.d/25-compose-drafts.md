**A message can be written, kept and taken back before it leaves.** Compose opens from the sidebar and
from a row in Drafts, and saving writes a real draft through `Email/set`: the new `create` half makes
one with the `$draft` keyword, and `update` now carries the subject, the recipients and the body, so a
reopened draft is edited in place. The Drafts folder lists what the server holds, so a draft survives a
reload and is the same row on the next device.

Sending shows an undo window before the message can go. `EmailSubmission/set` records the request due
after 10 seconds, and the queue only takes a row whose window has passed. Undo cancels the submission
through `EmailSubmission/set`'s `update` with `undoStatus: "canceled"`. The cancel is real: a request
that already left answers `cannotUnsend` instead of claiming it was taken back.

The browser writes through `/api/drafts`, which checks the session cookie the JMAP surface refuses and
then calls the same methods a mail client calls. No schema change.
[#25](https://github.com/muava12/pl_mail/issues/25).
