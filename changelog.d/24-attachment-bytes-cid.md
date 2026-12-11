**Attachments are kept, downloadable, and an image a sender embedded renders again.** A message part
is now written under the blob directory and its row keeps the path, so a `cid:` image in a stored
body is rewritten to the attachment route and that route answers the bytes with the type the sender
declared. `GET /jmap/download/{accountId}/{blobId}/{name}` answers a part named `p<id>` the same
way, where it used to answer every blob as `application/octet-stream`; both routes need the app
password,
and a part on another account is answered as not found rather than served. A message that arrives
over `Email/import` is now sanitised like an IMAP fetch, so an uploaded body has something to
show and its `cid:` references resolve. No schema change.
[#24](https://github.com/muava12/pl_mail/issues/24).
