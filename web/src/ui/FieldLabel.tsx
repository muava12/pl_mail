/*
 * One form label, and the only place the word "optional" is written (#210).
 *
 * The product decision is that a required field carries no marker at all, and an
 * optional one says so in a small word beside the label. A screen that marks
 * required fields with an asterisk makes every form a puzzle, and the PHP screens
 * this app replaces do exactly that, so the convention is deliberately broken in
 * one place: here.
 *
 * There is one component rather than one per screen because the word, its case and
 * its position are the whole agreement. `web/src/ui/formLabels.test.mjs` fails when
 * a form writes its own marker, when a required field carries one, and when a form
 * with optional fields marks none of them.
 */
import type { ReactNode } from 'react'

/** The one spelling of the marker (#210): sentence case, one word, every screen. */
export const OPTIONAL_WORD = 'optional'

/**
 * FieldLabel is the text of a form label, with "optional" after it when the field
 * may be skipped.
 *
 * It renders a `span` because every field on every screen is a `<label>` whose
 * first child is a `span` (`.auth-field > span`, `.composer-field`,
 * `.cal-field`), and a label's own text has to stay inside the label it names.
 */
export function FieldLabel({
  children,
  optional = false,
}: {
  children: ReactNode
  optional?: boolean
}) {
  return (
    <span className="field-label">
      {children}
      {optional ? <span className="field-optional">{OPTIONAL_WORD}</span> : null}
    </span>
  )
}
