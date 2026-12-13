**Settings → Security now says whether two-step sign-in is on, can turn it off, and can change the
password.** The screen used to answer "not known here", because no route reported the setting, and
its disable button stayed off because there was no route behind it. `GET /api/auth/twofactor` now
answers the state and how many recovery codes are left, and it is a read on purpose: beginning an
enrolment clears the confirmation of a factor that is already on, so asking a screen's question that
way would switch the second step off as a side effect. `DELETE /api/auth/twofactor` turns the factor
off after a current six-digit code or an unspent recovery code, and a code that opened a login cannot
do it. `POST /api/auth/password` changes the password after the current one, uses the same eight
character floor as setup, and leaves every sealed secret alone, because those are sealed with
`APP_ENCRYPTION_KEY` and not with the login password.

Ending the other sessions follows from the session design: the cookie carries a print of the password
hash, so the browser that changed the password is re-signed and every other cookie stops answering on
its next request. The screen reads the state on load, so a reload shows what the server has rather
than what the visit remembered. No schema change.
[#133](https://github.com/muava12/pl_mail/issues/133)
