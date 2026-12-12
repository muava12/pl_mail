// The composer's pure helpers: one address line as recipients and back, a file
// size the strip can print, and the body a save posts.
//
// They live in a module of their own, with no imports, so a Node test can load
// them without a bundler (web/src/compose/compose.test.mjs). The rules they hold
// are small and are checked: an address that survives its own round trip, a
// size that never reads as a number nobody can act on, and a reply that names
// the message it answers while a new message and a forward name none.

/** One recipient, in the shape the server's draft routes read and write. */
export type Recipient = {
  name: string
  email: string
}

/** One address line ("Ada <ada@example.test>, bob@example.test") as recipients. */
export function parseRecipients(input: string): Recipient[] {
  return input
    .split(',')
    .map((part) => part.trim())
    .filter((part) => part !== '')
    .map((part) => {
      const angled = part.match(/^(.*)<([^>]+)>$/)
      if (angled?.[1] !== undefined && angled[2] !== undefined) {
        return { name: angled[1].trim(), email: angled[2].trim() }
      }
      return { name: '', email: part }
    })
}

/** The recipients as one line, which is how the field shows them. */
export function formatRecipients(list: Recipient[]): string {
  return list.map((r) => (r.name ? `${r.name} <${r.email}>` : r.email)).join(', ')
}

/** The size of one attachment, as the strip shows it. */
export function formatSize(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes < 0) return ''
  if (bytes < 1024) return `${bytes} B`
  const kilobytes = bytes / 1024
  if (kilobytes < 1024) return `${Math.round(kilobytes)} KB`
  return `${(kilobytes / 1024).toFixed(1)} MB`
}

/** What a save sends: the four fields a person typed, and the message a reply answers. */
export type SavePayload = {
  subject: string
  to: Recipient[]
  cc: Recipient[]
  body: string
  /**
   * The seed the window opened with (POST /api/compose/reply), or absent when
   * nothing is answered. The server stores it as the draft's in_reply_to and
   * thread_references, which is what the queue writes In-Reply-To and
   * References from.
   */
  messageId?: string
}

/** The editor state a save reads: the four fields and the seed. */
export type SavedEditor = {
  /** The message a reply answers, or an empty string when this answers nothing. */
  messageId: string
  to: string
  cc: string
  subject: string
  body: string
}

/**
 * savePayload is the body a save posts, from what the window holds. It is built
 * here rather than in the component because the last field is the rule #97 was
 * about: a reply names the message it answers, a forward and a message written
 * from scratch name none.
 */
export function savePayload(editor: SavedEditor): SavePayload {
  const payload: SavePayload = {
    to: parseRecipients(editor.to),
    cc: parseRecipients(editor.cc),
    subject: editor.subject,
    body: editor.body,
  }
  // No key at all rather than an empty one: the server reads an absent id as
  // "this answers nothing", and a forward must not file itself under the message
  // it forwards.
  if (editor.messageId !== '') payload.messageId = editor.messageId
  return payload
}
