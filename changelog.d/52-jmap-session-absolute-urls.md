**The JMAP session document now carries URLs a client can actually call.** With `PLMAIL_ADDR=:8099`
the session answered `apiUrl` as `http://:8099/jmap/api/`: the listen address has no host, and the
library built every URL from it. The session document is now built from the request's `Host` and
`X-Forwarded-Proto`, so a client reached over a TLS proxy is handed `https://` URLs and a client
reached directly is handed `http://` ones. No schema change.
[#52](https://github.com/muava12/pl_mail/issues/52).
