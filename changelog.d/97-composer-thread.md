**A reply written in the browser now stays in the same conversation.** The composer used to drop the
message it was answering, so a reply left without `In-Reply-To` or `References` and Gmail, Outlook and
Apple Mail filed it as a new thread even though our own threading placed it from the subject. The
window now carries the message it answers into the saved draft, the draft row keeps that message in
`in_reply_to` and its chain in `thread_references`, and the send queue writes both headers from them
when the message is assembled (#96). A message written from scratch and a forward carry neither: a
forward starts its own conversation.

No schema change. [#97](https://github.com/muava12/pl_mail/issues/97),
[#91](https://github.com/muava12/pl_mail/issues/91).
