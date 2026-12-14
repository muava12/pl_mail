**Connecting Google now asks for the mailbox and the calendars, not just who you are.** The connect
flow of Settings → Integrations sent the browser to Google with `openid email profile`, so the token
it came back with could name the account and read nothing: no messages, no events. It now asks for
`https://mail.google.com/` and `https://www.googleapis.com/auth/calendar` on the same grant, which is
what the reference asks for a Gmail account, so one consent screen covers mail and calendar. Both are
restricted scopes: the project must list them on its OAuth consent screen, and an unverified project
shows Google's warning before the tick. Pressing Cancel on that screen used to come back as
`access_denied`, and that code is what the settings screen showed; it now says that nothing was
connected and offers the button again.

No schema change. [#157](https://github.com/muava12/pl_mail/issues/157)
