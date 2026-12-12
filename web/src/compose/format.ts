// The composer's pure helpers: one address line as recipients and back, and a
// file size the strip can print.
//
// They live in a module of their own, with no imports, so a Node test can load
// them without a bundler (web/src/compose/compose.test.mjs). The rules they hold
// are small and are checked: an address that survives its own round trip, and a
// size that never reads as a number nobody can act on.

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
