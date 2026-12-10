# Liquid glass: what the repository actually is, and what we take from it

Researched 2026-12-11 against `https://github.com/bilalgursen/liquid-glass` by three read-only workers.
Reports: `/tmp/swarm-glass/` (ephemeral) — the findings that matter are below, each with its source
line, so the reports can be discarded without losing the evidence.

## What it is

Not a CSS effect. The glass is a **WebGL2 fragment shader** (`engine.ts:2-6, 897-902`). It cannot read
the compositor's backdrop, so the library **paints a DOM snapshot into a canvas and uploads it as a
texture** (`dom-snapshot.ts:1-13`). Refraction is SDF math in the shader, not a displacement image; the
`feDisplacementMap` path (`refractionMap.ts`) is dead code. Frost is a 32-tap golden-angle gaussian,
about 700 lines of GLSL.

## What it costs

- The DOM snapshot is retaken every 120 ms, every frame when `live` is on (`glass-layer.tsx:1053-1062`),
  and the author states the phone consequence himself: a hitch every 120 ms while scrolling.
- Stacked blur is rare: five nested layers on one decorative band, one toast haze.
- **Accessibility is missing at the source**: `prefers-reduced-transparency`, `prefers-contrast` and
  `forced-colors` have zero hits in `src`. Only reduced motion exists.
- Contrast is tint discipline, not a guarantee: the tone flag derives from the tint colour, not the
  composite (`glass-layer.tsx:777-789`).

## What it would do to us

- `glass-layer.tsx:293` forces `backdrop-filter: none !important` on its host, which collides with the
  frosted top bar we just shipped.
- The first frame and the no-WebGL2 path use Tailwind `dark:` variants (prefers-color-scheme), not our
  `[data-theme]`. A screenshot can capture the wrong palette.
- It needs Tailwind v4 and an `@/` alias; our stylesheet is 923 hand-written lines and the parity
  harness measures the result of it.
- WebGL2 is available in the headless Chromium on this box (`webgl2: true`, measured), so if this ever
  renders inside the measured inbox, the parity number moves because of the effect, not a regression.

## Decision

**Tier 1 only, and only on surfaces the parity harness does not measure.**

- Take the material recipe: `backdrop-filter: blur(12–20px) saturate(1.5–1.8)`, a translucent tint of
  the theme background, a 1px inset rim, two-layer shadow. We already run exactly this on the top bar.
- No WebGL, no DOM snapshots, no 700 lines of shader: our content is mail, and a scroll that hitches
  every 120 ms is a worse product than a flat panel.
- New surfaces that may use it: compose dock, menus, dialogs, toasts (P08/P14). The inbox chrome stays
  hand-written CSS so the 1.1 % desktop / 2.2 % mobile parity numbers keep meaning something.
- The three missing preference queries must exist app-side before any glass surface ships: reduced
  transparency, more contrast, forced colors. We already ship the first two on the top bar.
- If glass ever reaches a measured route, the parity harness must freeze animations (and disable WebGL)
  first, or the number stops being a regression signal.

## Not verified

No build, browser or performance measurement of that repository was run; every claim above comes from
reading its source. The cost figures are the author's own budget and comments, not measurements we made.
