**Settings → Integrations saves the OAuth client an outside service needs, and connects it.** There
was no screen to enter a provider's client ID, client secret and redirect URI, so the connect flow
could be read in the code and never tried. The new card lists each provider (Google first), saves
its client ID and client secret into `integration_provider_config` with the secret sealed in the
same `enc:v1` format the rest of the server uses, and never returns it: the field is masked, the
answer says only that a secret is stored, and an empty field keeps the one already there. The
redirect URI is printed rather than typed, with a copy button, and it is the address the connect
request actually sends, so pasting it into the provider console cannot drift from the callback
route. A provider with no credentials reads as `Not configured`, names the fields still to fill in,
and disables `Connect` with the reason beside it instead of sending the browser to Google with a
blank client ID; `GET /api/integrations/google/connect` answers 409 to a stale tab. With the
credentials saved, `Connect` runs the authorize/return pair, exchanges the code, stores the access
and refresh tokens sealed in the `integration` row and reports the account it linked. The flow is
proven against a fake provider in the tests and has not been run against Google, which needs an
owner's client ID. No schema change.
[#94](https://github.com/muava12/pl_mail/issues/94).
