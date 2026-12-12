**Settings no longer goes blank when your account has no labels.** Clicking the avatar opened
Settings, and about a second later the whole page turned white: the filters card asked the server
for the labels it files mail under, and an account with none was answered `"labels": null` instead
of an empty list, so drawing the card threw and React unmounted the page. The route answers every
list as an array now, the screen treats a missing list as an empty one, and a broken screen shows
its address with a **Reload** button instead of taking the whole page with it. No schema change.
[#104](https://github.com/muava12/pl_mail/issues/104).
