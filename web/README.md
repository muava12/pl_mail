# web/

The React frontend for the Go port.

```
web/          Vite + React + TypeScript app
web/dist/     build output, git-ignored; `server/scripts/check.sh` builds it
```

## Run

```bash
npm install
npm run build                 # writes dist/ and dist/.vite/manifest.json

cd ../server
go run ./cmd/plmail \
  -webroot ../web/dist \
  -addr 127.0.0.1:8099
```

Open `http://127.0.0.1:8099/`. For hot reload, run `npm run dev` and open the Vite port; the Go shell
is only used for the built bundle.

## The one rule

**The server paints `<html data-theme lang>`; React must not.** In `main.tsx` nothing writes to
`documentElement`. That is deliberate: the reference paints appearance into the HTML before any script
runs (`templates/_layout/app.html.twig:27-33`), and moving that job into React makes every navigation
flash the default theme. Go reads the `plmail_theme` cookie and the `Accept-Language` header, validates
both against an allowlist, and writes the attributes.

## What is here and what is not

- Three themes (`default`, `dark`, `midnight`) prove the mechanism. The reference has 39 theme cases
  plus 10 logo motifs; P06 generates them from one source of truth.
- Routes `/`, `/threads`, `/settings` are placeholders. Real screens arrive in P07 and P14.
- No Router wrapper mistake is possible to hide: `main.tsx` wraps `App` in `BrowserRouter`, and the
  browser check caught that this was missing on the first build. Unit tests did not.
