# Glossary Map

plMail has more than one context. Mail, calendar, contacts and crypto each own their words, and some
words mean different things in two of them. Read the context glossary before you read or write code in
that area.

## Contexts

- [Mail](./docs/port/glossary/mail.md): accounts, mailboxes, messages, threads, sync and search
- Calendar: `docs/port/glossary/calendar.md`, not written yet (milestone 2)
- Contacts: `docs/port/glossary/contacts.md`, not written yet (milestone 2)
- Crypto: `docs/port/glossary/crypto.md`, not written yet (milestone 3)
- [UI](./docs/port/glossary/ui.md): surfaces, primitives, materials, and the parity scope that limits them

## Relationships

- **Mail → Contacts**: harvesting turns message headers into `Contact` rows. Mail does not read them back.
- **Mail → Calendar**: the post-ingest pipeline extracts `.ics` parts into `CalendarEvent` proposals.
  Mail never owns a calendar event.
- **Mail → Crypto**: crypto wraps message bodies at read time and produces sealed drafts. Mail owns the
  Message, crypto owns the envelope.
- **All → Infrastructure**: `Account` is a mail concept. Calendar and contacts hang off it by id and
  never store their own credentials.
