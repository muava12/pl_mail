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

**Sanitised body**:
The HTML actually safe to render, stored on the Message; empty means there is nothing safe to show.
_Avoid_: safe HTML, cleaned body, body_html_safe (that is the column)

**Allowlist**:
The set of elements and attributes a Sanitised body may keep, generated from the reference's own standard.
_Avoid_: whitelist, filter list

**Unwrap**:
Removing an element but keeping its children, which is what happens to an element the Allowlist does not name.
_Avoid_: drop, strip (both mean the content goes too)

**Inliner**:
The step that moves `<style>` rules onto the elements they match before sanitising.
_Avoid_: CSS optimizer, premailer

**CID reference**:
A `cid:` URL in a body that points at one of the message's own parts, rewritten to an attachment route at ingest.
_Avoid_: inline image, embedded image

**Preview**:
The short excerpt shown in a list row, computed lazily and versioned by `preview_key`.
_Avoid_: snippet (that is the search excerpt), summary

**Vanished message**:
A Message whose location is gone but which still exists in another Mailbox; the last copy is never dropped.
_Avoid_: deleted message, missing message
