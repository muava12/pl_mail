# UI parity: where the React shell stands against the PHP UI

Checked on 2026-12-10. Two comparisons were run, and one could not be run. Read the third section
before trusting any "looks the same" claim.

## 1. What was actually compared

| Source | How | Result |
| --- | --- | --- |
| PHP inbox (desktop, 1440×900) | `docs/screenshots/inbox.png`, the reference's own screenshot | three-pane mail client, see below |
| Go + React shell (desktop 1280×800, mobile 390×844) | live Chromium against `http://127.0.0.1:18200/`, DOM probed with `evaluate` | sidebar plus one heading |
| PHP UI live | reference stack runs at `https://127.0.0.1:18443` (`HTTP_PORT=18081 HTTPS_PORT=18443 docker compose -f compose.yaml up -d --wait php`) | **browser refused it**: `net::ERR_CERT_AUTHORITY_INVALID`. Chromium will not load a self-signed origin, so no live PHP DOM was captured. |

## 2. Verdict

**Not the same. The React shell is a scaffold, not a UI port.** Say it plainly: the three routes render
a nav and a sentence. The PHP inbox renders a mail client. Nothing about the layout, density, chrome or
information design matches yet.

What the PHP inbox has, from the screenshot and from `templates/mail` (45 twig files) and
`templates/calendar` (29):

| Region | PHP | Ours |
| --- | --- | --- |
| Columns | 3: sidebar 240 px, mail list flexible, calendar pane ~380 px | 1 sidebar 13 rem + content |
| Top bar | menu, logo, search field, clock, theme toggle, refresh, avatar | none |
| Sidebar | Compose button full width, Inbox (7), Starred, Sent, Drafts, More, LABELS with counts, ACCOUNTS with colour dot, collapse chevron | 3 plain links |
| List header | checkbox, sort ("Newest first"), range "1–13 of 13", pager arrows | none |
| Tabs | Primary / Promotions / Updates with a count | none |
| Rows | initials avatar in a per-sender colour, sender, subject, snippet, label pills, relative time, unread weight | none |
| Calendar | day agenda with times, all-day events, colour bar | none |
| Density tokens | `<html>` carries `--density-row-y:0.5rem`, `--pane-alpha`, `--app-radius`, `--motion-fast:120ms` (seen in the live setup page HTML) | none |

Our DOM, measured: `theme=dark`, `h1=Inbox`, 3 nav links, `font-size:16px`, flex column on mobile. That
is the whole interface.

## 3. The comparison that could not be run, and why it matters

A real side-by-side needs both origins in one browser. The PHP stack is HTTPS-only and self-signed, so
Chromium blocks it. Three ways out, and the choice is the operator's:

1. Trust the stack's own CA in this machine's trust store, then drive both origins with Playwright and
   diff screenshots per route at both viewports. This is the only route that gives the pixel comparison
   the port needs, and it makes the parity harness (P20) possible.
2. Run the PHP stack behind a reverse proxy with a certificate Chromium accepts.
3. Compare against the reference screenshots in `docs/screenshots/` only. Cheap, but it is a proxy: those
   images are the reference's demo data, not a run of this commit.

Until one of those is chosen, **UI parity is unproven**, and no one should claim otherwise.

## 4. What "same as the PHP version" requires

Mapped to the plan's PRs, with the inventory's estimates:

| Layer | PR | What it must reproduce |
| --- | --- | --- |
| Chrome and tokens | P06 (9 d) | 3-column shell, top bar, sidebar sections, 39 themes and 10 motifs as tokens, motion tiers, density variables, 5 locales |
| Mail list | P07 (10 d) | tabs, sorting and range header, row anatomy, avatars and colours, label pills, unread weight, keyboard navigation, drag targets |
| Thread view | P07 | collapsed replies, quote folding, framed body document, remote-image blocking |
| Calendar pane | P10 (15 d) | docked agenda, week grid, event colours |
| Compose | P08 (6 d) | dock, autosave, undo send, rich text |
| Settings and admin | P14 (18 d) | 52 settings screens behind one schema, admin panels |

The React shell today is roughly 300 lines. The PHP UI is 52k lines of Twig plus 61k lines of JS.
Those numbers are the honest distance.

## 5. Reproduce the React side

```bash
cd web && npm run build
cd ../server && go run ./cmd/plmail -webroot ../web/dist -addr 127.0.0.1:18200
# open http://127.0.0.1:18200/ and resize to 390×844
```

Set the theme with the cookie the server reads: `document.cookie = 'plmail_theme=dark; path=/'`.

## 6. The diff harness exists, and its first numbers are not parity numbers

`web/e2e/parity.mjs` (Playwright, `ignoreHTTPSErrors`) screenshots both origins at 1280×800 and
390×844, stores the PNGs in `docs/port/shots/`, and runs `pixelmatch` to report a mismatch percentage.

It runs. The first run printed:

| Viewport | Pair | Mismatch | PHP page | Go page |
| --- | --- | --- | --- | --- |
| desktop | root | 2.1 % | Set up plMail · "Create your account" | plMail · "Inbox" |
| desktop | setup | 1.8 % | "Nothing at this address" (404) | plMail · "Settings" |
| mobile | root | 5.4 % | Set up plMail · "Create your account" | plMail · "Inbox" |
| mobile | setup | 4.8 % | "Nothing at this address" (404) | plMail · "Settings" |

**Those percentages do not mean the UIs match.** Both screens are mostly empty canvas in nearly the
same off-white, so fewer than 6 percent of pixels differ while the screens are completely different: a
setup form against a dark sidebar with one heading. A pixel ratio on near-blank pages measures the
background, not the interface. Do not put this number in a report as progress.

Two other things the run exposed, both worth fixing before the next measurement:

1. The PHP side has no account yet, so every route redirects to the first-run setup screen. `/setup` is
the wrong path (it 404s); account creation lives at `/`.
2. The Go side has no login or setup screen at all, so no PHP route has a real counterpart.

## 7. To get a number that means something

1. Create the first PHP account through the setup form (`/`, "Create your account": language, first
   name, last name, email, public address, password). Playwright can fill it, and the harness should do
   it once per stack and reuse the session.
2. Then the PHP side shows real chrome: the three-pane inbox, top bar, sidebar sections, tabs. That is
   the screen P06 and P07 must reproduce, and it is the one worth diffing.
3. Only pair routes that show the same conceptual screen. A pair of different screens produces a
   number, not a measurement.

Until step 2, the honest status line is: **UI parity not measured.** The harness is ready, the
reference screen it needs is one seeded account away.
