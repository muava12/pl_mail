**The Test button on Settings → AI lists the models of a host whose model list is large and slow.**
An OpenAI-compatible address that assembles its list from many upstreams answers `/v1/models` with
megabytes of JSON over several seconds, and plMail read that answer to one mebibyte and gave it five
seconds. A healthy endpoint was therefore reported as "answered something that is not JSON", with an
empty model list. The list is now read as a stream under a hard cap of 32 MiB and given thirty
seconds of its own, and a list past the cap is refused in words that name the cap instead of blaming
the address. Chat and embedding requests keep their timeouts.
[#143](https://github.com/muava12/pl_mail/issues/143).
