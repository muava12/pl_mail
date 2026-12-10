# The sanitiser is hand-written on x/net/html, not bluemonday

Mail bodies must be sanitised the way Symfony's HtmlSanitizer does it, because `body_html_safe` is
compared against the PHP server's output. The obvious Go choice, `microcosm-cc/bluemonday`, does not
fit: it has no *unwrap* mode (an element it does not know is dropped, and the reference deliberately
keeps the children, which is why a Nayax letter once rendered blank), and it has no per-attribute hook
where the reference applies two custom filters (relative URLs and escaping styles). Pulling those
behaviours back in would mean post-processing bluemonday's output, so the sanitiser is written on
`golang.org/x/net/html` directly: one tree walk, explicit allowlist, explicit drop list.

## Consequences

- Every rule is visible in `internal/sanitize/sanitize.go`; nothing is inherited from a policy package
  whose behaviour changes across releases.
- The allowlist is generated from Symfony's own `W3CReference.php` by
  `server/scripts/gen-sanitize-allowlist.py`, so the two servers cannot drift silently.
- We own correctness of the walk. The tests carry the reference's behaviours as goldens, and they are
  the only guard against a refactor changing what a stored body looks like years later.
