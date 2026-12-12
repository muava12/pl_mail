**Settings now shows the whole tree, with an honest page behind every entry.** The screen used to
draw only the cards that had been built, one under the other, so nothing told you what was still
missing and nothing told you where to look for it. It now lists every area and every page the
reference app has, in its order and with its own names — Account, General, Mail accounts, Inbox,
Search, Reading & writing, Calendar & contacts, Assistant & automation, Integrations — and one
page is drawn at a time, at `/settings/<page>`: `/settings/appearance`, `/settings/accounts`, and so
on. The pages whose feature this server has keep the screen they already had. The rest are a real
page with the section's name, a **Coming soon** marker, one line on what the feature will do and a
link to the issue tracking it, so a deliberate placeholder cannot be mistaken for a broken screen.
An address the tree does not have lands on the default page, and `/settings/imap` still works. No
schema change. [#123](https://github.com/muava12/pl_mail/issues/123)
