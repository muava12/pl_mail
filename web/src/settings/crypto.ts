// The browser's side of the Encryption screen's routes (#137).
//
// The screen draws the keyring the server actually has, the way the Security
// screen draws the second factor: a read is one call that answers the state,
// and a write is the one call that changes it. The passphrase is the screen's
// secret: it goes to the server once, per request it belongs to, and the
// server answers with the state it opened, never with the passphrase itself.
import { ApiError } from '../auth/api'

// A key of the keyring, as the read answers it: the public half, open to
// anyone, and the state a person manages.
export type KeyringKey = {
  id: number
  fingerprint: string
  origin: string
  status: string
  addresses: string[]
  publicKey: string
  hasPrivateKey: boolean
  expiresAt?: string
}

// The keyring read: whether one stands, what root it hangs off, whether it is
// open in this process, and the keys under it.
export type Keyring = {
  hasKeyring: boolean
  root: string
  unlocked: boolean
  keys: KeyringKey[]
}

// One recipient's key and policy, the contact-keys card's row.
export type ContactKey = {
  id: number
  email: string
  fingerprint: string
  origin: string
  status: string
  encrypt: string
  sign: string
  scheme: string
  expiresAt?: string
}

// The three words a recipient's policy holds, each one of the three, and the
// wrap it goes in. The defaults the screen draws are the server's, which are
// the frozen column's: auto over auto in PGP/MIME.
export const POLICY_DEFAULTS = { encrypt: 'auto', sign: 'auto', scheme: 'pgp-mime' } as const

export type PolicyChoice = {
  encrypt?: string
  sign?: string
  scheme?: string
}

async function call<T>(path: string, init?: RequestInit): Promise<T> {
  let response: Response
  try {
    response = await fetch(path, init)
  } catch {
    throw new ApiError(0, 'The server is not answering. Check the connection and try again.')
  }
  const text = await response.text()
  let body: unknown = null
  if (text) {
    try {
      body = JSON.parse(text)
    } catch {
      body = null
    }
  }
  if (!response.ok) {
    const message =
      body && typeof body === 'object' && 'error' in body && typeof body.error === 'string'
        ? body.error
        : `The server answered ${response.status}. Try again.`
    throw new ApiError(response.status, message)
  }
  return body as T
}

function postJSON<T>(path: string, body: unknown): Promise<T> {
  return call<T>(path, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  })
}

export const cryptoApi = {
  // The keyring, as the status and keys cards draw it.
  keyring: () => call<Keyring>('/api/crypto/keyring'),

  // The setup: the passphrase the new keyring will hang off.
  createKeyring: (passphrase: string) =>
    postJSON<{ fingerprint: string; publicKey: string }>('/api/crypto/keyring', { passphrase }),

  // The unlock: the passphrase that opens the keyring's root, and the answer
  // is what opened, never the passphrase.
  unlockKeyring: (passphrase: string) =>
    postJSON<{ unlocked: boolean; keys: number }>('/api/crypto/keyring/unlock', { passphrase }),

  // The key import: the key, its lock when it came locked, and the keyring's
  // passphrase, the root the import seals under.
  importKey: (key: string, keyPassphrase: string, keyringPassphrase: string) =>
    postJSON<{ fingerprint: string; publicKey: string; addresses: string[] }>(
      '/api/crypto/keys/import',
      { key, keyPassphrase, keyringPassphrase },
    ),

  // The recipients' keys, the contact-keys card's list.
  contactKeys: () => call<{ contacts: ContactKey[] }>('/api/crypto/contacts/keys'),

  // One recipient's key, by hand: the address and their public key.
  importContactKey: (email: string, publicKey: string) =>
    postJSON<ContactKey>('/api/crypto/contacts/keys', { email, publicKey }),

  // One recipient's policy: what to do about encrypting and signing mail to
  // them, and how to wrap it. An empty field is the default.
  setContactPolicy: (email: string, policy: PolicyChoice) =>
    call<ContactKey>(`/api/crypto/contacts/keys/${encodeURIComponent(email)}`, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(policy),
    }),

  // One recipient's key and its policy, gone with it.
  removeContactKey: (email: string) =>
    call<{ removed: string }>(`/api/crypto/contacts/keys/${encodeURIComponent(email)}`, {
      method: 'DELETE',
    }),
}
