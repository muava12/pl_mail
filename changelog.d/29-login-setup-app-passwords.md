**You can sign in to the web app, and the first start sets it up.** A fresh installation offers a
setup form that creates the first user and their primary mail account, and refuses a second attempt
once that owner exists. Signing in sets an HttpOnly, SameSite=Lax session cookie; a wrong password
answers 401 with a readable sentence instead of an error page. Settings → App passwords lists the
app passwords a mail client signs in with, mints one and shows the secret exactly once, and revokes
one. The session lives in the sealed cookie itself, keyed from `APP_ENCRYPTION_KEY`, so it survives
a restart; without that variable the key is random to the process and every session ends with it.
Minted secrets authenticate on the JMAP surface through the same `api_token` row the Android app
already uses. No schema change.
[#29](https://github.com/muava12/pl_mail/issues/29).
