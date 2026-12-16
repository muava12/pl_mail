# Registering an Android client for push

This page tells a client developer what to send so that the server wakes the phone when mail
changes. It assumes the client speaks JMAP and holds an app password. It says nothing about the
distributor: getting an endpoint from UnifiedPush, keeping the socket open and surviving a reboot
are the client's business.

The server side is #217. The delivery contract is #120. This page is what #242 proved with a
simulated client, because no phone was available.

## The three values

One `PushSubscription/set` call carries all three. Use it once at first start, and again whenever
the distributor hands out a new endpoint.

| Value | Limits | What the server does with it |
| --- | --- | --- |
| `deviceClientId` | 1 to 255 characters, not empty | The identity of one install. `(usr_id, device_client_id)` is unique, so a create with a value the person already used replaces that row instead of adding a second one. Send a stable id: a random UUID stored on first start is enough. Send a new value only when the install is really new. |
| `url` | `https` only, port 443 only, public address | Where the server POSTs every state change. An ntfy topic URL is the example. A loopback, private, link-local or non-`https` address is refused. |
| `token` | 1 to 512 characters, required | The bearer token the distributor checks on every POST. The server seals it with `APP_ENCRYPTION_KEY` before it stores it, and `PushSubscription/get` never returns it. |

The three land in the frozen `jmap_push_subscription` row: `deviceClientId` in `device_client_id`,
`url` in `url`, `token` in `fcm_token` (the one free-text secret column the reference schema has).

`types` and `expires` are optional. Without `types` the client hears about all six types. Without
`expires` the subscription does not expire.

## The credential

The client authenticates with an **app password**, not the account password. The person creates one
under Settings → Security → app passwords.

Send it as `Authorization: Basic base64(email:app-password)`, or as
`Authorization: Bearer email:app-password`. A bare `Authorization: Bearer <app-password>` also
works, and is what the server accepts when no username is given. A wrong or revoked credential
answers `401` with a JMAP problem document, not a JSON method error.

The route is `POST https://<host>/jmap/api/`. A client that reads its session document first gets
the exact URL from `apiUrl`.

## What arrives on a push

The server POSTs to `url` with `Content-Type: application/json` and
`Authorization: Bearer <token>`. The body is the RFC 8620 §7.1 `StateChange` object:

```json
{"@type":"StateChange","changed":{"12":{"Email":"7","Mailbox":"0","Thread":"7","EmailSubmission":"0","InboxTab":"0","UnifiedInbox":"0"}}}
```

`changed` is keyed by account id. The strings are state tokens. The body carries no mail, so the
client calls `Email/changes` and `Mailbox/changes` with `sinceState` to learn what moved. The body
is bounded by six types on each account the person owns, and stays under 4 KiB.

The server retries twice, after 1 s and then 4 s. Three attempts per state change. A distributor
that answers `2xx` is done; anything else is recorded against the subscription.

## What to do after a 410

A `404` or a `410` from the distributor means the endpoint will never work again. The server retires
the subscription at once: it keeps the row, sets its failure count to the ceiling, and stops
POSTing to it.

The client must then register again. Get a new endpoint from the distributor, and send a new
`PushSubscription/set` create with the same `deviceClientId` and the new `url` and `token`. That
create replaces the retired row and resets its failure count.

The app detects this in two ways: it keeps the object `PushSubscription/get` returned, and it reads
`failureCount` and `disabled` from the next `PushSubscription/get`. A row with `disabled: true`
needs the re-register above. Do not poll for it: re-check on app start, on connect, and when the
distributor reports a new endpoint.

Any other failure (a `5xx`, a timeout, a refused connection) counts against the subscription, and
ten failures disable it the same way. So the client should also re-register when `disabled` is true
for that reason.

## What still needs a real device

None of the following was tested here, because no Android device was available:

- UnifiedPush distributor registration, and the endpoint it hands back.
- A real push arriving while the app is backgrounded, and the wake-up it causes.
- Keeping the subscription across a reboot and an app update.
- Re-registering after the distributor changes the endpoint.
- An ntfy topic with a real protected-topic token.

The first delivery to a real distributor is still untried. That is the remaining risk in this path.

## Things that bite

- **A public topic with no token cannot register.** A create without `token` is refused, on purpose:
  an unauthenticated URL would make the server a relay aimed wherever a caller likes. RFC 8620
  §7.2.2 settles that with a verification code round trip instead, and this server does not
  implement it yet. See #243. Until then, use a protected topic.
- **`update` is refused.** A patch answers `invalidPatch`. To move a device, create again with the
  same `deviceClientId`.
- **A second create with the same `deviceClientId` overwrites the first.** One install has one row.
- **Only port 443 is allowed.** A distributor on another port cannot be registered.
- **The host name is resolved twice.** Once at registration, and again before every delivery. A name
  that starts answering with a private address stops receiving delivery, and is counted as a
  failure.
- **No redirect is followed.** A `3xx` is a failure, not a hop.
- **`PushSubscription/get` never returns the token.** It returns `id`, `deviceClientId`,
  `transport`, `url`, `types`, `expires`, `failureCount` and `disabled`. A client that needs the
  token must keep its own copy.
