**Reply, reply all and forward open the composer addressed and quoted.** The three buttons on a
message now seed the compose window from the original: Reply answers the sender, or the Reply-To the
sender named; Reply all copies the original's To and Cc minus your own addresses; Forward carries the
original's From, Date, Subject and To above its text. The subject takes one prefix rather than a
chain of them, and the original is quoted beneath the writing space. The recipients and the quote are
built by the server, so a second client cannot address an answer differently.

**A signature per identity, added once.** Settings has a Signature screen, and the composer shows the
sign-off under the message. It is appended when the message is assembled for sending, not stored in
the draft: reopening and editing a draft cannot add a second copy, and a retried send cannot either.

**Attachments before sending.** A draft can carry files: pick them in the composer, see them in the
strip, remove one before sending. Each file is uploaded once through the blob route and hung on the
draft by id, so editing the message does not upload anything again, and the message that leaves
carries one MIME part per file.

No schema change. [#87](https://github.com/muava12/pl_mail/issues/87).
