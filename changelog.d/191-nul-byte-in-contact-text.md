**A contact card that holds a stray control character no longer stops the whole address book from
importing.** A CardDAV server hands the card's bytes through untouched, and Postgres refuses a NUL
byte in a text column, so one broken card failed the import of every card in the book. The contact's
name, company, address and the book's own name now keep the text and drop the byte, the same way the
message import has handled a broken header since [#45](https://github.com/muava12/pl_mail/issues/45).
An address that carries such a byte is still the address the contact keys are looked up with, so a
key the person holds for it is found again. **The signature's signer is shown as the key's
fingerprint.** A signed message used to name its signer with the key's own bytes, which is not text a
column can hold and never matched the fingerprint shown for that key anywhere else. No schema change.
[#191](https://github.com/muava12/pl_mail/issues/191).
