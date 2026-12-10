# P00 bakeoff: which Go JMAP layer to build on

Run on 2026-12-10 with Go 1.23.3 on this machine. Every claim below comes from a command whose output is
quoted or whose script is committed. Nothing here is from a README.

**Result: `github.com/yno9/go-jmapserver` v0.1.4.** The other two candidates are eliminated.

## Candidates, as named in the plan

| Candidate | Verdict | Evidence |
| --- | --- | --- |
| `github.com/naust-mail/naust-jmap` | **eliminated: ships no code** | `go get @latest` resolved `v0.0.0-20260807011854-5ecc6785197a`. The module tree holds `README.md`, `LICENSE`, `NOTICE`, `go.work`, and two empty directories (`datatypes/` is empty, `drivers/` holds only a README). `find … -name '*.go'` returns 0 files. Its README calls itself "The Go framework for building JMAP servers" and its pkg.go.dev badge points at a `core` subpackage that is not in this module. |
| `github.com/yarilomail/yarilo/v2` | **eliminated: it is a whole mail server, not a library** | Latest is `v2.4.8`, which requires `go >= 1.27.4`; `go get` downloaded Go 1.27.5 and bumped the spike's `go.mod` to 1.27.4. Its packages pull `emersion/go-imap/v2`, `redis/go-redis/v9`, `prometheus/client_golang`, `knadh/koanf` and `emersion/go-sasl`. `pkg/jmapcore` would not resolve from a clean module (`no required module provides package …`). Adopting it means adopting their server, which is a port of a different product. |
| `github.com/yno9/go-jmapserver` | **selected** | Builds on Go 1.23.3 with no toolchain bump. Committed spike and check: `server/spike/yno9/`. |

## What the selected framework does for us

Measured by running the spike (`server/spike/yno9/check.sh`, BAKEOFF CHECK PASSED):

1. **Routes and auth**: registers `/.well-known/jmap`, `/jmap/api/`, `/jmap/eventsource/`, upload and
   download, all behind one `AuthFunc(username, password) (jmap.ID, bool)`. A request with no credential
   returns `401`. That removes the session/auth plumbing from P03.
2. **The RFC 8620 envelope**: the response carries `methodResponses` and `sessionState` without our code
   building it. Capability numbers (`maxSizeUpload`, `maxCallsInRequest`, …) come filled in.
3. **Result references**: given `["Email/query",{},"c1"]` then
   `["Email/get",{"#ids":{"resultOf":"c1","name":"Email/query","path":"/ids"}},"c2"]`, the framework
   substituted `/ids` and handed our handler the resolved arguments. The response we got back, verbatim:

   ```json
   {"methodResponses":[["Email/query",{"accountId":"a1","canCalculateChanges":false,"ids":["M1","M2"],
   "position":0,"queryState":"q1","total":2},"c1"],["Email/get",{"accountId":"a1","list":[
   {"id":"M1","receivedAt":"2026-01-01T00:00:00Z","subject":"spike M1"},
   {"id":"M2","receivedAt":"2026-01-01T00:00:00Z","subject":"spike M2"}],"notFound":[],"state":"s1"},"c2"]],
   "sessionState":"0"}
   ```

   That substitution plus the envelope is the part of P03 we no longer hand-write.
4. **It ships a full in-memory reference server** (2917 lines across `server.go`, `dispatch.go`,
   `store.go`, `email.go`, `mailbox.go`, `thread.go`, `identity.go`, `submission.go`). Useful as a
   behaviour reference for our Postgres-backed handlers, not as our storage.

## Risks that come with it

1. **One maintainer, `v0.1.x`, and dependencies from 2022**: `golang.org/x/net v0.5.0`,
   `golang.org/x/oauth2 v0.4.0`, `google.golang.org/appengine v1.6.7`. These must be upgraded on
   adoption, or the module replaced with `replace` directives. Check that the framework still builds and
   passes its own tests with current `x/net`.
2. **It depends on `git.sr.ht/~rockorager/go-jmap`** for the wire types. A sourcehut failure is a build
   risk; vendoring the dependency removes it.
3. **The handler's typing is `map[string]any` in our spike**. Strongly-typed request and response structs
   are ours to add; the framework will not catch a wrong property name.

## Fallback, if the framework disappoints later

`git.sr.ht/~rockorager/go-jmap` alone (types plus client) with hand-written dispatch is a real option.
The framework adds the envelope, the reference substitution and the routes, which is roughly 300 to 400
lines of our own code. That is the cost of switching back.
