# Mail

Everything an Account holds and syncs: folders, messages, threads, the send queue and the search
index. This is the first milestone of the port, so these words are the ones the Go code must get
right before any other area starts.

## Language

**Reference server**:
The PHP server in this repository at commit `476bb7f`, kept runnable so the port can be diffed against it.
_Avoid_: old app, legacy app, PHP side

**Parity**:
The same observable behaviour as the Reference server: same JMAP responses, same search results, same screens.
_Avoid_: feature-complete, equivalent, "done"

**Frozen schema**:
The DDL of `migrations/` adopted verbatim, triggers and partial indexes included.
_Avoid_: legacy schema, old schema, temporary schema

**Differential harness**:
The test rig that runs the Reference server and the port against one Postgres database and diffs their answers.
_Avoid_: comparison test, shadow test, A/B test

**Account**:
One connected mailbox at a provider, with its host, credentials and sync counters.
_Avoid_: user, inbox, mailbox

**Mailbox**:
One folder or label inside an Account, mirrored from the provider and identified by `UIDVALIDITY` plus `lastSeenUid`.
_Avoid_: folder (when it is a label), tag

**Label**:
A Mailbox the user created, with a `labelBinding`; it tags a Message without moving it.
_Avoid_: tag, category, folder

**Message**:
One stored RFC 5322 message as one Mailbox copy, keyed by `(mailbox_id, imap_uid)`.
_Avoid_: email, mail, item, entry

**MessageLocation**:
The row that says a Message exists in a Mailbox with a given `imap_uid` and server flags. One Message has many.
_Avoid_: copy, duplicate, instance

**Thread**:
The stored conversation a group of Messages belongs to, with its own aggregates and change log.
_Avoid_: conversation (that is the UI word), chain

**Identity**:
A sendable address and display name for an Account, used by submissions.
_Avoid_: sender, alias, from-address

**EmailSubmission**:
One queued or held send request, with its envelope and its own state (`pending`, `canceled`, `final`).
_Avoid_: outbox item, send job, outgoing message

**Sync ledger**:
The per-Mailbox fields that make sync resumable (`lastSeenUid`, `importFloorUid`, `failedUid`, `importTotal`).
_Avoid_: cursor, checkpoint, offset

**Vanished message**:
A Message whose location is gone but which still exists in another Mailbox; the last copy is never dropped.
_Avoid_: deleted message, missing message
