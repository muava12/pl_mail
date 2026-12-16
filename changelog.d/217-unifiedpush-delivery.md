**A phone that registers an HTTPS endpoint is woken when its mail changes, with no Google
credential anywhere.** `PushSubscription/set` now creates and destroys a UnifiedPush subscription
over JMAP, and a state change POSTs one small `StateChange` object to the endpoint that subscription
names, so an Android client fetches with `Email/changes` instead of polling. Only an `https` endpoint
on the standard port is accepted: loopback, link-local, the private ranges, a name that resolves into
one of them and a non-standard port are refused when the subscription is created, and the address is
resolved and checked again before every delivery, so a name that turns private later reaches nothing.
A redirect is never followed. The credential is the distributor's own bearer token, which the client
supplies and the server keeps sealed with `APP_ENCRYPTION_KEY`; the token is never returned by
`PushSubscription/get`. A failed delivery is retried after 1 s and then 4 s, every attempt is recorded
in `push_delivery` with its outcome, status and latency, and an endpoint that answers 404 or 410 is
disabled at once rather than retried, while ten failures disable any other endpoint. A disabled
subscription keeps its row and reads as `disabled` with its failure count in `PushSubscription/get`,
so the app can register again. Proven against a local test endpoint; no real distributor was used, and
the RFC 8620 verification round trip is not implemented — the bearer token stands in for it until the
client work in #27. No schema change.
[#217](https://github.com/muava12/pl_mail/issues/217), [#120](https://github.com/muava12/pl_mail/issues/120).
