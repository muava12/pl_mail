**A mail app is told that something failed, not which machine this server dialled.** The Go server's
JMAP answers carried the database driver's own text: a connection that could not be made put a host
and a port into an error description a mail client shows to a person. Every unexpected failure is
now written to the server log with its whole cause and answered with one fixed sentence, and a check
runs with the tests so the driver's words cannot come back. No schema change.
[#169](https://github.com/muava12/pl_mail/issues/169).
