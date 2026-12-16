# 5. Multi-account runtime: what is per account

Date: 2026-12-16
Status: Accepted
Issue: #122 (the decision), #218 (the work it unblocks)

## Context

The owner's mail host holds two mailboxes, and the port was written for one. The
question #122 asks is which parts of the runtime are the account's and which are
the person's. The frozen schema already answers most of it: `message`,
`mailbox`, `message_location`, `email_alias`, `mail_rule`, `account_setting` and
the sync columns on `account` all carry `account_id`, and `api_token` does not.

Guessing would put two kinds of state in the wrong place: a draft filed in the
wrong mailbox leaves from the wrong address, and a rule that reads another
mailbox's mail files it silently.

## Decision

1. **Mail is the account's.** Messages, mailboxes, folder membership, drafts,
   sends, counters, sync ledgers and the IMAP connection belong to one account.
   A route that reads mail names an account; the server checks the signed-in
   person owns it and answers `accountNotFound` (JMAP) or 404 (browser) for one
   they do not.
2. **Sync is one worker per account.** Each account's import is its own pass over
   its own mailbox claim and its own ledger, so a slow, failing or huge mailbox
   does not queue the next account behind it. The claim is a database advisory
   lock on the mailbox, so two processes never import one mailbox twice.
3. **A rule is the account's,** with `NULL` meaning every account of the person.
   That is the schema's own answer and the reference's: `RulesForAccount` hands
   the import the rules of the account a message arrived in, plus the ones with
   no account.
4. **An identity is the account's address.** The composer offers one From per
   account and files the draft in the account chosen, so the queue reads that
   account's address and SMTP credentials off the message's own row. The display
   name and the signature stay the person's, because the frozen schema keeps them
   on `user`; changing that is a schema change and not part of this decision.
5. **A credential is the person's.** `api_token` names a user, not an account, so
   an app password reaches every account its owner has and no account of anybody
   else. The boundary an app password enforces is the person.
6. **A sidebar group is the person's.** `UnifiedInbox/get` answers the reader's
   groups with the accounts each one lists, and every account answers the same
   list. An account nobody put anywhere is in the reader's first group.

## Consequences

- A screen that reads mail must pass `?account=N`; without it the server answers
  for the person's primary account, which is what a one-mailbox person expects
  and what every route did before this.
- The browser's surfaces refuse a foreign account id as "no account" rather than
  falling back to the primary one: a silent fallback would write into the wrong
  mailbox.
- Per-account signatures are not possible until the schema moves them off `user`;
  the composer shows the person's signature for every account.
- The sidebar has no account switcher yet. The server answers a named account on
  every view route, so the switcher is a UI change with no server work behind it.
