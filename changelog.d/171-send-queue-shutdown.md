**Stopping the server ends the send queue with it, instead of leaving a send half done.** The loop
that transmits accepted sends could not be stopped: a restart killed the process in the middle of a
pass and the next start found the row exactly as it was. The loop now ends with the same signal that
stops the server, and a send it was carrying sees the cancellation, stays pending and is tried
again. No schema change. [#171](https://github.com/muava12/pl_mail/issues/171).
