**Filters file mail as it arrives, and the vacation responder answers it once per sender.** Settings
→ Filters writes a rule that matches a message on its sender, its subject, or whether it carries an
attachment, and files it into a folder, marks it read or puts a label on it. A rule is a row of the
frozen schema's `mail_rule` table, and it is evaluated inside the import, on the stored, threaded
message: the first import of a mailbox and every later message go through the same call, so a filter
cannot mean one thing for imported mail and another for mail that arrives afterwards. Applying the
same rule twice converges — a move leaves one location per folder and a label is inserted only when
it is absent — so a replayed page cannot file a message twice. Settings → Vacation responder answers
each sender once per period (four days by default, one to ninety allowed), with the message stored as
a template; it never answers a message that carries `Auto-Submitted`, a bulk or list precedence, a
mailing-list header, a null return path, a no-reply sender, or the account's own address. The reply is
queued as a message row in Sent carrying `Auto-Submitted: auto-replied`, which is both what the send
queue puts on the wire and the record the next message from that sender is checked against. Both
screens save on a button. No schema change: the responder's four settings ride in the account's own
`settings` bag. [#89](https://github.com/muava12/pl_mail/issues/89).
