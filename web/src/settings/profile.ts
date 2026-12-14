// Settings → Profile (#159): the two names, the picture and the saved
// handwritten signature, and nothing that talks to a server.
//
// ── Where the fields come from ─────────────────────────────────────────────
// The reference's own form (src/Form/User/ProfileType.php), in its order:
// nameFirst, nameLast, then the picture. Its labels are `profile.field.*` in
// translations/messages.en.yaml, and the card headings are
// `settings.profile.*` and `settings.handwriting.*`: the same words, so the two
// screens read as one screen.
//
// ── Why the rules live here and not in the screen ──────────────────────────
// A name that is only spaces would be stored as an empty NOT NULL column, and a
// picture field left empty means "keep the one I have" rather than "remove it".
// Both are decisions about what a form means, so they are pure functions, and
// `profile.test.mjs` proves them without a browser.

/** What the picture field offers. The server sniffs the bytes as well. */
export const AVATAR_TYPES = ['image/png', 'image/jpeg', 'image/gif', 'image/webp'] as const

/** The `accept` attribute of the picture field: one list, one place. */
export const AVATAR_ACCEPT = AVATAR_TYPES.join(',')

/** The ceiling the server enforces, said on the field so nobody learns it by failing. */
export const AVATAR_MAX_BYTES = 4 * 1024 * 1024

/** What the screen reads from GET /api/profile. */
export type ProfileRow = {
  nameFirst: string
  nameLast: string
  /** Whether a picture is saved. The filename never leaves the server. */
  hasAvatar: boolean
  /** Whether a handwritten signature is saved, on the same rule. */
  hasSignature: boolean
}

/** A row for a page that has not read one yet: nothing is invented. */
export function blankProfile(): ProfileRow {
  return { nameFirst: '', nameLast: '', hasAvatar: false, hasSignature: false }
}

/**
 * What is wrong with a name, as the sentence to show, or the empty string when
 * nothing is. Both columns are NOT NULL in the schema, so an empty one is
 * refused here instead of arriving as a database error.
 */
export function nameProblem(first: string, last: string): string {
  if (first.trim() === '' || last.trim() === '') {
    return 'A first name and a last name are both needed.'
  }
  if (first.trim().length > 255 || last.trim().length > 255) {
    return 'A name holds at most 255 characters.'
  }
  return ''
}

/**
 * The form the profile card posts.
 *
 * A filed picture is sent; an empty picture field is not, which is the difference
 * between "keep the one I have" and "remove it". Removal is a tick of its own, so
 * choosing a new picture and clearing the old one cannot contradict each other in
 * one request.
 */
export function profileForm(
  row: Pick<ProfileRow, 'nameFirst' | 'nameLast'>,
  picture: File | null,
  removePicture: boolean,
): FormData {
  const body = new FormData()
  body.append('nameFirst', row.nameFirst.trim())
  body.append('nameLast', row.nameLast.trim())
  if (picture !== null) {
    body.append('avatar', picture, picture.name)
  } else if (removePicture) {
    body.append('removeAvatar', '1')
  }
  return body
}

/** The form the signature card posts: the PNG the pad drew. */
export function signatureForm(png: Blob): FormData {
  const body = new FormData()
  body.append('signature', png, 'signature.png')
  return body
}

/** Why the picture field refuses a file, or the empty string when it keeps it. */
export function pictureProblem(file: File): string {
  if (!(AVATAR_TYPES as readonly string[]).includes(file.type)) {
    return 'That file is not a picture plMail can use. Pick a PNG, JPEG, GIF or WebP.'
  }
  if (file.size > AVATAR_MAX_BYTES) {
    return 'That picture is larger than 4 MB. Pick a smaller one.'
  }
  return ''
}
