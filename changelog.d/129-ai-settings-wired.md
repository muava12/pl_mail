**Settings → Assistant is a screen now, and the two AI features can be switched on there.** The
semantic search and the thread summary of #38 were merged without the two lines that make them
reachable: the server answered nothing on `/api/settings/ai` and the card was never drawn, so the
page still said "Coming soon". The route now sits beside the other settings routes, on the same
session cookie, and the card draws one row per feature with the sentence that says why a feature
cannot run. Both features stay off until an operator fills in the endpoint and turns them on, and
the token is never read back to any screen.

No schema change. [#129](https://github.com/muava12/pl_mail/issues/129),
[#38](https://github.com/muava12/pl_mail/issues/38).
