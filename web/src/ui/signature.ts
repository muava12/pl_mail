// What a message's PGP signature says, as the thread view draws it.
//
// The verdict is the server's, recorded when the message was ingested
// (server/internal/mailcrypto). The browser has no keys and does no checking: it
// only turns three columns into one badge, so a message the server could not
// check reads as unchecked rather than as verified.
//
// The sentences are the reference's own wording
// (translations/messages.en.yaml: `message.crypto.signed.*`, `signer`), carried
// here in English because the React port has no catalogue yet — the same known
// deviation the quote collapser records in docs/port/progress.md.

export type SignatureVerdict = {
  state: 'valid' | 'untrusted' | 'invalid' | 'unknown_key' | 'key_changed' | 'pending'
  /** The badge itself: short enough for a phone, at the sender line. */
  label: string
  /** The whole sentence, in the badge's title. */
  detail: string
  /** The signing key, grouped for reading by eye. Empty when there is none. */
  fingerprint: string
}

/** The columns the thread route answers for one message. */
export type SignatureFields = {
  fromAddress: string
  crypto: string | null
  signatureState: string | null
  signer: string | null
}

// fingerprintGroups renders a hex fingerprint the way a person compares one:
// upper case, four characters at a time. Anything else is shown as it came,
// because a signer can also be an S/MIME address the reference stored there.
export function fingerprintGroups(signer: string): string {
  if (!/^[0-9a-f]+$/i.test(signer)) return signer
  return signer
    .toUpperCase()
    .replace(/(.{4})(?=.)/g, '$1 ')
}

export function signatureOf(message: SignatureFields): SignatureVerdict | null {
  if (!message.crypto) return null

  const fingerprint = message.signer ? fingerprintGroups(message.signer) : ''
  const signedBy = fingerprint ? `Signed by ${fingerprint}` : 'Signed'

  switch (message.signatureState) {
    case 'valid':
      return {
        state: 'valid',
        label: `Signed by ${message.fromAddress}`,
        detail: `Signed, and the signature checks out. ${signedBy}`,
        fingerprint,
      }
    case 'untrusted':
      return {
        state: 'untrusted',
        label: 'Signature intact, unconfirmed',
        detail: 'Signed — the message is intact, but nothing confirms who signed it.',
        fingerprint,
      }
    case 'key_changed':
      return {
        state: 'key_changed',
        label: 'Signed with a different key',
        detail: 'Signed with a different key than the one plMail knows for this sender.',
        fingerprint,
      }
    case 'invalid':
      return {
        state: 'invalid',
        label: 'Signature does not match',
        detail: 'The signature does not match — this message was changed or is not from the sender.',
        fingerprint,
      }
    case 'unknown_key':
      return {
        state: 'unknown_key',
        label: 'Unknown signing key',
        detail: 'Signed with a key plMail does not know yet.',
        fingerprint,
      }
    default:
      // A signed message whose check has not run, which is what NULL means on
      // the row (src/Domain/Enum/Crypto/SignatureState.php).
      return {
        state: 'pending',
        label: 'Signature not checked',
        detail: 'Signed — checking the signature has not run yet.',
        fingerprint: '',
      }
  }
}
