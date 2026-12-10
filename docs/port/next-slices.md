# Next slices, from the second swarm

Three read-only inventories ran on 2026-12-10 against `/home/mimin/projects/pl_mail`
(commit `100d5304`, which is v0.5.0 plus one `.gitignore` line, so every cited file is the
same as `476bb7f3`). All three returned PASS. Reports:

- `docs/port/inventory-sanitize.md` (135 lines): `body_html_safe` and the sanitiser
- `docs/port/inventory-snippets.md` (150 lines): snippet, preview, quote folding, highlight
- `docs/port/inventory-email-query.md` (150 lines): `Email/query` and the filter compiler

## Sample verification

A report is not evidence until it is checked. Three claims were re-read in the source:

| Claim | Verified line |
| --- | --- |
| Symfony `Block` unwraps an unknown element instead of dropping it; a Nayax mail rendered blank until this was fixed | `src/Service/Mail/MailBodySanitizer.php:511-516` |
| `NOT` is not per-condition negation; it negates the OR of its group | `src/Jmap/Query/EmailFilterCompiler.php:100` |
| A snippet is 200 characters at source, truncated per surface | `src/Service/Mail/MessageSnippet.php:50` |

## Rules that change the code we write

1. **Sanitise last, always.** The pipeline is fixed: retag charset, resolve `cid:`, inline CSS,
   drop `<style>`/`<title>`, sanitise, store. `body_html_safe` is written only by that path.
2. **Unknown elements are unwrapped, not dropped.** A Go sanitiser that drops them turns wrapped
   mail into blank bodies. What must never be read is dropped by name instead.
3. **`img` and `a` override the 169-attribute allowlist** with a short list. Porting the allowlist
   without the override keeps attributes that the reference strips.
4. **Two custom attribute filters are part of the contract**: relative URLs may only be
   `/mail/attachment/<digits>`, `#…` or empty (`url()` becomes `none`), and escaping styles lose
   `position: fixed|sticky|absolute`.
5. **Stored HTML keeps the sender's URLs**; blocking and signing happen at render time. Byte equality
   is the wrong target. The target is a DOM-equal result, checked against golden files from the 11
   PHP tests that already exist.
6. **`NOT` groups.** A filter compiler that negates each condition separately answers a different
   question. `anchor` and negative `position` are rejected, and `total` is absent (not null) when
   `calculateTotal` is false.
7. **Only `text` uses `search_vector`.** `to`/`cc`/`filename` have no index at all; the port must not
   "improve" that silently, or the same query returns different rows.
8. **One quote-collapse implementation for both surfaces.** The list preview and the rendered thread
   share the collapser in the reference; two Go copies disagree visibly.
9. **Preview lengths differ per surface**: 200 at source, 100 in the list template, 256 in JMAP.
   `preview_key` is a version stamp, and previews are computed lazily on a miss.

## Slice plan

Order is dependency order. Days are the workers' guesses, marked `[guess]`.

| Slice | What | Depends on | Days |
| --- | --- | --- | --- |
| A1 | Sanitiser rules: allowlist, override list, unwrap default, two attribute filters | P02 store | 3 |
| A2 | CSS inliner in the same order as the reference | A1 | 3 |
| B2 | `preview`, `preview_key`, snippet at ingest | A1 | 1 |
| B1 | `QuoteCollapser` over the DOM, shared by preview and render | A1 | 3 |
| C1 | `Email/query` envelope: filter parse, sort, window, `collapseThreads`, `total` | P03 session | 2 |
| C2 | Core filter operators against the frozen columns | C1 | 3 |
| C3 | plMail extensions: `label:`, `in:`, `is:`, header and filename filters | C2 | 3 |
| B4 | `ts_headline` highlighting with the sentinel and `ShortWord=0`, plus `SearchSnippet/get` | C2 | 3 |
| C4 | Differential harness: same query to both servers, diff the ids | C3 | 2 |
| A3, B3, B5 | Render-time `cid:` and image proxy; `body_html_text`; React snippet toggle | A2, B4 | 2 + 1 + 1.5 |

Total: about 27 dev-days for this block `[guess]`.

## What the workers did not verify

- No PHPUnit run: `vendor/` is absent in the checkout, so every PHP behaviour claim comes from
  reading the file, not from executing it.
- No Go code was compiled by the workers; library claims are `[inferred]`.
- The 11 sanitiser test files were counted, not read line by line.

## What this block still leaves open

Attachments on disk (`raw_path`), search ranking and thread-level rescue passes, and the whole
`message_location`-across-folders story. Those are separate units, listed in `progress.md`.
