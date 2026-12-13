// The browser's side of the auth routes. Every call sends credentials with the
// session cookie, so nothing here touches localStorage: the cookie is HttpOnly
// and the script is not allowed to read it.

export type SessionUser = {
  id: number
  email: string
  nameFirst: string
  nameLast: string
}

export type SessionState = {
  setupRequired: boolean
  user: SessionUser | null
}

export type AppPassword = {
  id: number
  name: string
  hint: string
  createdAt: string
  lastUsedAt: string | null
  revokedAt: string | null
}

export type SetupInput = {
  email: string
  password: string
  nameFirst: string
  nameLast: string
  imapHost: string
  imapPort: number
  imapUser: string
  imapPassword: string
}

/** The enrolment panel's answer: the URI an app reads, and the same URI as a QR. */
export type TwoFactorEnrolment = {
  otpauthUrl: string
  qr: string
  secret: string
}

/**
 * What Settings → Security reads on load (#133): whether the second step is on, and
 * how many recovery codes the account can still use. Reading it stages nothing, so a
 * page load cannot turn the factor off the way a call to begin would.
 */
export type TwoFactorStatus = {
  enabled: boolean
  recoveryCodesRemaining: number
}

/**
 * An answer the server refused. status is the HTTP code, message is the sentence to
 * show. twoFactorRequired marks the one refusal that is not a refusal: the password
 * was right and the account still needs its code.
 */
export class ApiError extends Error {
  readonly status: number
  readonly twoFactorRequired: boolean

  constructor(status: number, message: string, twoFactorRequired = false) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.twoFactorRequired = twoFactorRequired
  }
}

async function call<T>(path: string, init?: RequestInit): Promise<T> {
  const options: RequestInit = { ...init, headers: { ...(init?.headers ?? {}) } }
  if (options.body !== undefined) {
    ;(options.headers as Record<string, string>)['Content-Type'] = 'application/json'
  }

  let response: Response
  try {
    response = await fetch(path, options)
  } catch {
    throw new ApiError(0, 'The server is not answering. Check the connection and try again.')
  }

  if (response.status === 204) {
    return undefined as T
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
    const needsCode =
      body !== null && typeof body === 'object' && 'twoFactorRequired' in body && body.twoFactorRequired === true
    throw new ApiError(response.status, message, needsCode)
  }
  return body as T
}

export const api = {
  session: () => call<SessionState>('/api/auth/session'),

  login: (email: string, password: string, code = '') =>
    call<SessionState>('/api/auth/login', {
      method: 'POST',
      body: JSON.stringify({ email, password, code }),
    }),

  setup: (input: SetupInput) =>
    call<SessionState>('/api/auth/setup', { method: 'POST', body: JSON.stringify(input) }),

  logout: () => call<void>('/api/auth/logout', { method: 'POST' }),

  appPasswords: () => call<{ appPasswords: AppPassword[] }>('/api/app-passwords'),

  mintAppPassword: (name: string) =>
    call<{ appPassword: AppPassword; secret: string }>('/api/app-passwords', {
      method: 'POST',
      body: JSON.stringify({ name }),
    }),

  revokeAppPassword: (id: number) =>
    call<void>(`/api/app-passwords/${id}`, { method: 'DELETE' }),

  // Enrolment, for a person who is already signed in: the QR, then the code that
  // proves it, then the recovery codes, which this answer is the only copy of.
  beginTwoFactor: () => call<TwoFactorEnrolment>('/api/two-factor/begin', { method: 'POST' }),

  confirmTwoFactor: (code: string) =>
    call<{ recoveryCodes: string[] }>('/api/two-factor/confirm', {
      method: 'POST',
      body: JSON.stringify({ code }),
    }),

  // The state the screen draws on load, read without staging a secret.
  twoFactorStatus: () => call<TwoFactorStatus>('/api/auth/twofactor'),

  // Off needs a current TOTP code or an unspent recovery code, and answers the
  // state the account is in afterwards.
  disableTwoFactor: (code: string) =>
    call<TwoFactorStatus>('/api/auth/twofactor', {
      method: 'DELETE',
      body: JSON.stringify({ code }),
    }),

  // The signed-in person's own change. The server re-signs this browser and ends
  // every session minted for the old password.
  changePassword: (currentPassword: string, newPassword: string) =>
    call<SessionState>('/api/auth/password', {
      method: 'POST',
      body: JSON.stringify({ currentPassword, newPassword }),
    }),
}
