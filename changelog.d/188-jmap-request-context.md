**A JMAP call in the Go server stops when the client does.** Every method used to run on a background
context, so a query kept a database backend busy after the browser or mail app that asked for it had
gone; a call now runs on its request's context with a minute of its own. No schema change.
[#188](https://github.com/muava12/pl_mail/issues/188).
