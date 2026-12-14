**The server refuses to start on an `APP_ENCRYPTION_KEY` it cannot use.** A key that is not base64, or
that does not decode to 32 bytes, used to boot and then fail every credential decrypt, which read as
corrupt data. The process now stops at start, names the length it found, and names the format it
wants: base64 of 32 bytes, from `openssl rand -base64 32`. No part of the key reaches the log.
Leaving the variable unset is still supported, and still means sessions live in the process only.
No schema change. [#175](https://github.com/muava12/pl_mail/issues/175).
