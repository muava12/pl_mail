**Searching the mail list now marks the words that matched.** A query in the top bar runs a search
and draws each result with its subject and a window of its body, the matched words highlighted. A
message that matches only inside its body is marked too, which it was not before: the snippet
endpoint headlined the subject alone. A query with no hit says so instead of leaving the list blank,
and Escape clears the box. The box calls `Email/query` and then `SearchSnippet/get`, through a
read-only view route the browser can reach without an app password. No schema change.
[#28](https://github.com/muava12/pl_mail/issues/28).
