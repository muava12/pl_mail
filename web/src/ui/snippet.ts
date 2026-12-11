/*
 * SearchSnippet/get marks a matched word with a pair of sentinel bytes, \x02
 * before it and \x03 after it, and not with markup. The reference does the same:
 * the sentinels travel as data and the client turns them into <mark>, so a
 * message whose subject or body contains HTML can never smuggle markup into the
 * result list (SearchHighlighter.php:60-82, :151-180 — escaping happens there,
 * the swap to <mark> happens after it).
 *
 * This module is that swap for React: sentinels in, segments out. The caller
 * renders a segment as a text node or as <mark>, so the text is never
 * interpreted as HTML and the two sentinel bytes never reach the screen.
 *
 * Only a balanced pair marks a word. The reference drops a sentinel that has no
 * partner rather than marking to the end of the string, because a half pair is
 * what a truncated highlight looks like.
 */

/** The bytes the server wraps a matched word in (store/snippets.go:24-25). */
export const SNIPPET_MARK_OPEN = '\u0002'
export const SNIPPET_MARK_CLOSE = '\u0003'

export type SnippetSegment = {
  /** The text to render for this segment. Never contains a sentinel. */
  text: string
  /** True when the text matched the query and must be drawn as a mark. */
  marked: boolean
}

const SENTINELS = /[\u0002\u0003]/g

/**
 * Turns a snippet's sentinels into segments: `"a \x02b\x03 c"` becomes
 * `[a (plain), b (marked), " c" (plain)]`.
 *
 * Text with no sentinel comes back as one plain segment, and so does an empty
 * string, so a caller never has to special-case the no-highlight answer.
 */
export function snippetSegments(input: string): SnippetSegment[] {
  const segments: SnippetSegment[] = []
  let plain = ''
  let index = 0

  const flush = () => {
    if (plain !== '') {
      segments.push({ text: plain, marked: false })
      plain = ''
    }
  }

  while (index < input.length) {
    const char = input[index]

    if (char === SNIPPET_MARK_OPEN) {
      const close = input.indexOf(SNIPPET_MARK_CLOSE, index + 1)
      if (close === -1) {
        // A pair that never closes marks nothing; the byte itself is dropped.
        index += 1
        continue
      }
      flush()
      segments.push({ text: input.slice(index + 1, close).replace(SENTINELS, ''), marked: true })
      index = close + 1
      continue
    }

    if (char === SNIPPET_MARK_CLOSE) {
      // A close with no open before it is the other half of a broken pair.
      index += 1
      continue
    }

    plain += char
    index += 1
  }

  flush()
  return segments
}
