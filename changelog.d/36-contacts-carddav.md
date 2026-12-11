**A CardDAV address book imports into the contacts, and the composer suggests its addresses as you
type a recipient.** `plmail contacts-import -book <url> -user <id>` reads one collection over HTTP
with Basic auth (`CARDDAV_USER` and `CARDDAV_PASSWORD` from the environment) and writes it into the
frozen contact tables: a card's `UID` is its identity inside the book, so a second import of the same
book adds no row and a card whose bytes did not change is not written again. A card that changed is
updated once, and an address the card dropped loses its row. Two contacts that hold one address are
reported in the import's answer with both names, and neither is merged: merging stays the user's
decision, which the schema records as an undoable action. The To field in compose now asks
`GET /api/contacts/autocomplete?q=` as you type and lists what it answers; the server ranks the rows
(exact address, then exact name, then address prefix, then a name word, then a substring), so the
composer holds no ordering rule of its own. No schema change.
[#36](https://github.com/muava12/pl_mail/issues/36).
