**The Mail accounts screen now looks and asks what the reference screen does.** The list carries a
drag handle and two chevrons per account, a status dot that is green while any of the account's
services is on, the protocol as a badge, the Primary badge with a Make primary button beside it, and
the row's own icon actions: folders, colour, check interval, edit, services, remove. The Aliases
subpage lists the addresses the accounts already answer as. The Add form opens on two tabs, IMAP /
SMTP and OAuth, and asks the reference's questions: the incoming protocol, a switch over each half,
the encryption of each half, where labels live, whether Gmail also receives the account's mail, and a
second sign-in for sending. An empty field is refused under the field with the words the browser
would use, and Cancel and Save stay pinned at the bottom with Test connection on the left. A half
filled form no longer answers with a JSON error. POP3 and JMAP are named and refused with a sentence:
this server reads incoming mail over IMAP only. No schema change.
[#206](https://github.com/muava12/pl_mail/issues/206)
