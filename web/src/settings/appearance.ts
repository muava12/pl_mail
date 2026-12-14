// What the Appearance page draws, as data (#160).
//
// ── Where this table comes from ────────────────────────────────────────────
// Not invented, and not grown screen by screen: it is the twelve control groups
// of `templates/settings/_appearance.html.twig`, in that file's order, with that
// file's headings, subheadings and anchors. Eleven of them are an `h3`; the
// twelfth, Action buttons, is the one group the reference names with a `<span>`
// rather than a heading, and it is listed here anyway because it is a group the
// page has to draw. `appearance.test.mjs` reads the template and the English
// catalogue and fails when this list drops a group, adds one, reorders one,
// renames one, or moves an anchor — the reference is the source of truth, and a
// page that drifts from it is the mismatch #160 exists to end.
//
// ── Which groups the server keeps ─────────────────────────────────────────
// `saved` says whether the Go server keeps what the group sets. Three settings
// are on the `user` row and wired today (theme, density, font scale); the other
// thirty-odd appearance columns exist in the frozen schema
// (`server/db/schema.sql`) but no route of this port reads or writes them yet.
// A group whose answer is not kept is drawn, and disabled: the page has to show
// the control the reference shows, and a control that silently forgets is worse
// than one that says it cannot. The one line in the card's band names which
// groups do save, so nothing here pretends.
//
// Data, not JSX, so the test can compare it with the reference without a
// browser: `appearance.test.mjs` imports this file directly.

/**
 * One control group: the heading the page draws, the line under it, and the
 * anchor the settings tree scrolls to.
 */
export type AppearanceGroup = {
  /** `settings.appearance.<key>.*` — the group's place in the catalogue. */
  key: string
  /** The catalogue key of the heading text, `heading` in the reference. */
  headingKey: string
  /** The reference's own heading text, already translated. */
  heading: string
  /** The catalogue key and text of the line under the heading, where there is one. */
  subheadingKey?: string
  subheading?: string
  /**
   * The `id` the reference puts on the div that wraps the heading. Eight of the
   * twelve groups carry one, and `SETTINGS_CARDS.appearance` in sections.ts is
   * these eight: the tree's card rows scroll to them by name.
   */
  id?: string
  /**
   * True when the server keeps this group's answer today. False draws the
   * controls disabled, with the card's note saying so.
   */
  saved: boolean
}

/**
 * The twelve groups, in the reference's order (the template's `<section>`s,
 * top to bottom).
 */
export const APPEARANCE_GROUPS: readonly AppearanceGroup[] = [
  {
    key: 'theme',
    headingKey: 'settings.appearance.theme.heading',
    heading: 'Theme',
    subheadingKey: 'settings.appearance.theme.subheading',
    subheading: 'Colour scheme for the whole interface.',
    id: 'card-theme',
    saved: true,
  },
  {
    key: 'logo',
    headingKey: 'settings.appearance.logo.heading',
    heading: 'Logo',
    subheadingKey: 'settings.appearance.logo.subheading',
    subheading: 'Your icon, then its colours. The top bar and your tab icon wear them.',
    id: 'card-logo',
    saved: false,
  },
  {
    key: 'layout',
    headingKey: 'settings.appearance.layout.heading',
    heading: 'Layout',
    subheadingKey: 'settings.appearance.layout.subheading',
    subheading:
      'How the interface is framed. Boxed floats every panel as a card; flat puts the top bar and sidebar straight on the background and keeps only the main pane boxed.',
    saved: false,
  },
  {
    key: 'motion',
    headingKey: 'settings.appearance.motion.heading',
    heading: 'Motion',
    subheadingKey: 'settings.appearance.motion.subheading',
    subheading:
      'How much the interface moves when something appears. Minimal fades without shifting anything.',
    id: 'card-motion',
    saved: false,
  },
  {
    key: 'density',
    headingKey: 'settings.appearance.density.heading',
    heading: 'Density',
    subheadingKey: 'settings.appearance.density.subheading',
    subheading:
      'How much room each row is given. Set it once for everything, or give a pane its own.',
    id: 'card-density',
    saved: true,
  },
  {
    // The one group the reference names with a span instead of an h3: it is the
    // look of a toolbar, not an axis of the whole page. Kept in the list because
    // it is a group the page draws, and kept out of the outline because the
    // reference's outline does not have it.
    key: 'buttons',
    headingKey: 'settings.appearance.buttons.label',
    heading: 'Action buttons',
    subheadingKey: 'settings.appearance.buttons.hint',
    subheading: 'What the buttons above a conversation or a selection show.',
    saved: false,
  },
  {
    key: 'typography',
    headingKey: 'settings.appearance.typography.heading',
    heading: 'Typography',
    subheadingKey: 'settings.appearance.typography.subheading',
    subheading: 'The typeface and size the interface is drawn in.',
    id: 'card-typography',
    saved: true,
  },
  {
    key: 'accent',
    headingKey: 'settings.appearance.accent.heading',
    heading: 'Accent colour',
    id: 'card-accent',
    saved: false,
  },
  {
    key: 'main',
    headingKey: 'settings.appearance.main.heading',
    heading: 'Main pane',
    subheadingKey: 'settings.appearance.main.subheading',
    subheading: 'Tint and opacity for the main content area, independent of the sidebar.',
    // The reference's Main pane section carries no id, so the tree's index has
    // no row for it either (SettingsNavigation::TABLE).
    saved: false,
  },
  {
    key: 'glass',
    headingKey: 'settings.appearance.glass.heading',
    heading: 'Glass',
    subheadingKey: 'settings.appearance.glass.subheading',
    subheading: 'How much of the background shows through your panels.',
    id: 'card-glass',
    saved: false,
  },
  {
    key: 'text',
    headingKey: 'settings.appearance.text.heading',
    heading: 'Text',
    subheadingKey: 'settings.appearance.text.subheading',
    subheading: 'Adjust text colour for legibility against your background.',
    saved: false,
  },
  {
    key: 'background',
    headingKey: 'settings.appearance.background.heading',
    heading: 'Background',
    id: 'card-background',
    saved: false,
  },
]

/**
 * The groups the server keeps, and the phrase the card's band uses to say so.
 * Written once here so the note and the disabled controls cannot disagree.
 */
export const SAVED_SUMMARY = 'Theme, density and text size save.'
export const UNSAVED_SUMMARY = 'The other groups are not kept yet (#160).'

/**
 * One option of a segmented control, drawn as a strip of equal segments.
 * `family` draws that one segment in the typeface it names, which is how the
 * reference makes the typeface choice legible without reading its labels.
 */
export type SegmentOption = { value: string; label: string; family?: string }

/**
 * Layout (`App\\Domain\\Enum\\Theme\\Layout`), both cases. The reference offers
 * two as well.
 */
export const LAYOUT_OPTIONS: readonly SegmentOption[] = [
  { value: 'flat', label: 'Flat' },
  { value: 'boxed', label: 'Boxed' },
]

/**
 * Motion (`App\\Domain\\Enum\\Theme\\MotionLevel`), three steps: the two
 * complaints about animation are separate dials and the reference gives each
 * one its own step.
 */
export const MOTION_OPTIONS: readonly SegmentOption[] = [
  { value: 'full', label: 'Full' },
  { value: 'minimal', label: 'Minimal' },
  { value: 'none', label: 'None' },
]

/**
 * Typeface (`App\\Domain\\Enum\\Theme\\FontFamily`), four families, each drawn
 * in the face it names.
 */
export const FONT_OPTIONS: readonly SegmentOption[] = [
  { value: 'system', label: 'System', family: 'system-ui, sans-serif' },
  { value: 'grotesk', label: 'Grotesque', family: '"Helvetica Neue", Helvetica, Arial, sans-serif' },
  { value: 'serif', label: 'Serif', family: 'Georgia, "Times New Roman", serif' },
  { value: 'monospace', label: 'Monospace', family: 'ui-monospace, "SFMono-Regular", Menlo, monospace' },
]

/** Action buttons (`App\\Domain\\Enum\\Theme\\ActionButtonStyle`), three ways. */
export const ACTION_BUTTON_OPTIONS: readonly SegmentOption[] = [
  { value: 'icons', label: 'Icons' },
  { value: 'text', label: 'Text' },
  { value: 'both', label: 'Icons and text' },
]

/**
 * The three panes that can hold a density of their own. Text size cannot differ
 * between them — every size in the app is absolute — which is why the reference
 * offers this for density alone.
 */
export const DENSITY_SURFACES: readonly { field: string; label: string }[] = [
  { field: 'sidebarDensity', label: 'Sidebar' },
  { field: 'listDensity', label: 'Message list' },
  { field: 'readingDensity', label: 'Reading pane' },
]

/**
 * The reference's words for the ten logo motifs (`settings.appearance.logo.motif.*`).
 * They are the colourway tiles' own names too: a logo style is named after the
 * motif it mirrors, which is the link the linked-logo setting promises.
 */
export const MOTIF_NAMES: Record<string, string> = {
  pl: 'Classic',
  'blue-horn': 'Blue Horn',
  'at-horn': '@-Horn',
  'love-letter': 'Love Letter',
  airmail: 'Airmail',
  'happy-mail': 'Happy Mail',
  'snail-mail': 'Snail Mail',
  mailbox: 'Mailbox',
  'pl-stamp': 'pl Stamp',
  'wax-seal': 'Wax Seal',
}

/** The word for "no opinion of its own", shared by density and the main pane. */
export const FOLLOW = 'Follow'

/**
 * The eight accents the reference offers as swatches, before the picker. Each is
 * a colour somebody can actually read white on, which is why the list is short
 * and fixed rather than a second picker.
 */
export const ACCENTS: readonly string[] = [
  '#2563eb',
  '#0d9488',
  '#7c3aed',
  '#db2777',
  '#ea580c',
  '#65a30d',
  '#0891b2',
  '#dc2626',
]

/** `App\\Entity\\Embeddable\\Appearance::DEFAULT_ACCENT`, the colour the picker opens at. */
export const DEFAULT_ACCENT = '#7d6b4f'

/**
 * One Glass slider. The ends and the step are the reference's: the ranges are
 * `App\\Entity\\Embeddable\\Appearance::RANGE_*` and the template's `step`, and
 * `appearance.test.mjs` compares them with that class so a slider cannot drift
 * from the value the server would clamp it to.
 */
export type AppearanceSlider = {
  field: string
  label: string
  hint?: string
  min: number
  max: number
  step: number
  /** The value the page starts at, which is the column's default on a new account. */
  value: number
  /** The CSS property the reference writes when the slider moves. */
  cssVariable: string
  /** The unit the property is written in, if any. */
  suffix?: string
}

/** The five Glass sliders, in the reference's order. */
export const GLASS_SLIDERS: readonly AppearanceSlider[] = [
  {
    field: 'paneAlpha',
    label: 'Panel opacity',
    hint: 'The sidebar, top bar, main pane and calendar — the frame the app is laid out in. Nothing sits behind these but the background.',
    min: 0.15,
    max: 1,
    step: 0.01,
    value: 1,
    cssVariable: '--pane-alpha',
  },
  {
    field: 'popoverAlpha',
    label: 'Window and menu opacity',
    hint: 'The compose window, dialogs and menus. Each of these sits on top of a panel, so both layers show through at once. Keeping them near solid is what keeps them readable.',
    min: 0.5,
    max: 1,
    step: 0.01,
    value: 1,
    cssVariable: '--popover-alpha',
  },
  {
    field: 'paneBlur',
    label: 'Blur',
    min: 0,
    max: 60,
    step: 1,
    value: 0,
    cssVariable: '--pane-blur',
    suffix: 'px',
  },
  {
    field: 'radius',
    label: 'Corner radius',
    min: 0,
    max: 2,
    step: 0.125,
    value: 0.75,
    cssVariable: '--app-radius',
    suffix: 'rem',
  },
  {
    field: 'scrimAlpha',
    label: 'Background dimming',
    min: 0,
    max: 0.7,
    step: 0.05,
    value: 0,
    cssVariable: '--scrim-alpha',
  },
]

/**
 * Text size: the step the reference's slider moves in, over the ends the server
 * accepts (`Appearance::RANGE_FONT_SCALE`). Kept beside the sliders although the
 * page draws a segmented control there — the column holds four permitted values,
 * not a range, and the reference's slider would let somebody ask for a fifth.
 */
export const FONT_SCALE_STEP = 0.025

/** `App\\Service\\Appearance\\BackgroundResolver::DEFAULT_SOLID`, the flat colour's default. */
export const DEFAULT_SOLID = '#f1f5f9'
