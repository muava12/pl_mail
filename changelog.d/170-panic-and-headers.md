**A page that breaks shows an error instead of a dead connection.** An unexpected failure inside the
Go server's handlers was left to the standard library, which closes the connection: the browser got
nothing to show. Every route now answers such a failure with the same JSON error body as the rest of
the server and writes the stack to the log, sends the three headers a browser expects
(`X-Content-Type-Options`, `Referrer-Policy`, `X-Frame-Options`), and writes one line per request
carrying the path and never the query string, which can hold a token. No schema change.
[#170](https://github.com/muava12/pl_mail/issues/170).
