**An AI endpoint is no longer assumed to speak the OpenAI format: Settings → Assistant has a
dialect, and Ollama's own API is one of the two.** The AI card of #38 could only be pointed at
something that answered `/chat/completions`, which ruled out an Ollama at the root of its port —
the commonest installation there is. The card now asks which of the two dialects the address speaks:
the OpenAI request format, or Ollama's own API (`/api/chat`, `/api/embed`, `/api/tags`). The choice
is stored with the address, because the same host speaks one at its root and the other under `/v1`,
and the Test button lists the models of whichever one is chosen, so a wrong dialect is visible
before anything is saved. A streamed call is read in both: server-sent events on the compatible one,
one JSON object per line on Ollama's, and a long conversation is asked for that way, because a proxy
in front of the model cuts off a request that says nothing for two minutes.

No schema change: the `provider` column was in the frozen schema for the reference's two dialects.
[#138](https://github.com/muava12/pl_mail/issues/138).
