**A phone client can now read a message, not just list it.** `Email/get` published no
`bodyStructure`, no `bodyValues`, no `cc`, `sentAt`, `size`, `inReplyTo` or `references`, so no
client could render a message it was given. The body tree describes what this server stores: at most
two synthetic body parts (`text`, `html`) plus one part per stored attachment. The bytes behind it
are read only when the client asks, by `fetchTextBodyValues`/`fetchHTMLBodyValues` or by naming
`bodyStructure`, so a list of 50 messages still costs no body read. `cc`, `to` and the other address
columns also accept the bare `Name <address>` strings an import writes, which is the shape the Go
importer stores. No schema change. [#186](https://github.com/muava12/pl_mail/issues/186).
