**A JMAP client can tell a refusal from a fault again.** The response envelope wrote `serverFail` for
every method error except `cannotCalculateChanges`, so `unsupportedMethod` and `invalidArguments`
reached a client as a server fault. Each error now carries its own type on the wire, and a fault the
server cannot describe safely no longer leaks its SQL or the host it dialled. No schema change.
[#193](https://github.com/muava12/pl_mail/issues/193).
