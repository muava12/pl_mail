# Radix for interactivity, our CSS for looks. Not shadcn.

The port has two different UI problems and they must not be solved with one tool.

**Looks.** The inbox chrome is measured against the PHP server at 1.1 % desktop and 2.2 % mobile. It
is 923 lines of hand-written CSS with theme tokens painted server-side into `<html data-theme>`. Tailwind
plus shadcn's default styling would be a second styling system beside it: either duplicated tokens, or a
migration that abandons the parity numbers we have been buying with tests.

**Interactivity.** What the port genuinely lacks is not styling, it is the hard parts of accessible
components: focus traps, escaped popovers, dialog semantics, roving tabindex, typeahead in a menu. Those
are the reasons people reach for shadcn in the first place, and they live in Radix, which carries no
styling at all.

So: `@radix-ui/react-*` primitives, styled by our own CSS variables, only where a surface needs them
(compose dock, menus, dialogs, toasts). No Tailwind. No shadcn wrapper. If a future surface wants
Tailwind, that is a new decision with its own ADR, not the default.

## Considered options

- **shadcn, full**: fastest path to pretty components, and it replaces the design system wholesale. Would
  forfeit the measured parity and put two systems in one repo during the transition.
- **shadcn, narrow**: shadcn's copy-in components are Tailwind-shaped by construction. Adopting them
  "narrowly" still imports Tailwind and its token layer, so the narrowness is cosmetic.
- **Radix only**: gives the accessibility work a review process already hardened, and leaves every pixel
  under our control.

## Consequences

- Parity stays measurable: the insecure parity number continues to mean something on the routes it
  covers (inbox, thread).
- We own styling of every primitive; there is no component library to update in lockstep.
- The three preference queries (reduced transparency, contrast, forced colors) stay app-level, which the
  liquid-glass research showed is where they must live anyway.
