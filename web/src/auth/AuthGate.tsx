import { createContext, useCallback, useContext, useEffect, useState, type FormEvent, type ReactNode } from 'react'
import { api, ApiError, type SessionState, type SessionUser, type SetupInput } from './api'
import { FieldLabel } from '../ui/FieldLabel'

type AuthValue = {
  user: SessionUser
  signOut: () => Promise<void>
}

const AuthContext = createContext<AuthValue | null>(null)

/** The signed-in person. Only available inside AuthGate. */
export function useAuth(): AuthValue {
  const value = useContext(AuthContext)
  if (!value) throw new Error('useAuth outside AuthGate')
  return value
}

type GateState =
  | { status: 'loading' }
  | { status: 'unreachable'; message: string }
  | { status: 'form'; session: SessionState }

/**
 * Asks the server who is signed in before the app draws anything. A server with
 * no user row gets the setup form instead of a login form it could never pass.
 */
export function AuthGate({ children }: { children: ReactNode }) {
  const [state, setState] = useState<GateState>({ status: 'loading' })

  const load = useCallback(async () => {
    setState({ status: 'loading' })
    try {
      setState({ status: 'form', session: await api.session() })
    } catch (error) {
      setState({ status: 'unreachable', message: messageOf(error) })
    }
  }, [])

  useEffect(() => {
    void load()
  }, [load])

  const signOut = useCallback(async () => {
    await api.logout()
    await load()
  }, [load])

  if (state.status === 'loading') {
    return <AuthFrame title="plMail">{<p className="auth-note">Loading…</p>}</AuthFrame>
  }

  if (state.status === 'unreachable') {
    return (
      <AuthFrame title="plMail">
        <p className="auth-error" role="alert">
          {state.message}
        </p>
        <button className="btn-primary" type="button" onClick={() => void load()}>
          Try again
        </button>
      </AuthFrame>
    )
  }

  if (state.session.user) {
    return <AuthContext.Provider value={{ user: state.session.user, signOut }}>{children}</AuthContext.Provider>
  }

  if (state.session.setupRequired) {
    return (
      <SetupForm
        onSignedIn={(session) => setState({ status: 'form', session })}
        onUnreachable={load}
      />
    )
  }

  return <LoginForm onSignedIn={(session) => setState({ status: 'form', session })} />
}

type SignedIn = (session: SessionState) => void

function LoginForm({ onSignedIn }: { onSignedIn: SignedIn }) {
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [code, setCode] = useState('')
  // The server answers twoFactorRequired when the password was right and this
  // account still needs its code. That flag is the only thing that draws the field.
  const [needsCode, setNeedsCode] = useState(false)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  async function submit(event: FormEvent) {
    event.preventDefault()
    setBusy(true)
    setError('')
    try {
      onSignedIn(await api.login(email, password, code))
    } catch (err) {
      if (err instanceof ApiError && err.twoFactorRequired) {
        setNeedsCode(true)
        // The code that was just tried is spent or wrong; a second submit with it
        // in the box would only repeat the same answer.
        setCode('')
      }
      setError(messageOf(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <AuthFrame title="Sign in">
      <form className="auth-form" onSubmit={(event) => void submit(event)}>
        <label className="auth-field">
          <FieldLabel>Email address</FieldLabel>
          <input
            type="email"
            name="email"
            autoComplete="username"
            required
            value={email}
            onChange={(event) => setEmail(event.target.value)}
          />
        </label>
        <label className="auth-field">
          <FieldLabel>Password</FieldLabel>
          <input
            type="password"
            name="password"
            autoComplete="current-password"
            required
            value={password}
            onChange={(event) => setPassword(event.target.value)}
          />
        </label>
        {needsCode ? (
          <label className="auth-field">
            <FieldLabel>Authentication code</FieldLabel>
            <input
              type="text"
              name="code"
              autoComplete="one-time-code"
              inputMode="numeric"
              autoFocus
              required
              value={code}
              onChange={(event) => setCode(event.target.value)}
            />
          </label>
        ) : null}
        {needsCode ? (
          <p className="auth-note">
            The six digits from your authenticator app. If the phone is gone, a recovery code works here
            too.
          </p>
        ) : null}
        {error ? (
          <p className="auth-error" role="alert">
            {error}
          </p>
        ) : null}
        <button className="btn-primary" type="submit" disabled={busy}>
          {busy ? 'Signing in…' : 'Sign in'}
        </button>
      </form>
    </AuthFrame>
  )
}

function SetupForm({ onSignedIn, onUnreachable }: { onSignedIn: SignedIn; onUnreachable: () => Promise<void> }) {
  const [input, setInput] = useState<SetupInput>({
    email: '',
    password: '',
    nameFirst: '',
    nameLast: '',
    imapHost: '',
    imapPort: 993,
    imapUser: '',
    imapPassword: '',
  })
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  function change<K extends keyof SetupInput>(key: K, value: SetupInput[K]) {
    setInput((current) => {
      const next = { ...current, [key]: value }
      // The mail server almost always knows the person by their address, so the
      // second field follows the first until somebody edits it themselves.
      if (key === 'email' && (current.imapUser === '' || current.imapUser === current.email)) {
        next.imapUser = value as string
      }
      return next
    })
  }

  async function submit(event: FormEvent) {
    event.preventDefault()
    setBusy(true)
    setError('')
    try {
      onSignedIn(await api.setup(input))
    } catch (err) {
      if (err instanceof ApiError && err.status === 409) {
        // Somebody finished setup while this form was open: show the login form.
        await onUnreachable()
        return
      }
      setError(messageOf(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <AuthFrame title="Set up plMail">
      <p className="auth-note">
        This server has no account yet. Create the first one, and the mailbox it should read.
      </p>
      <form className="auth-form" onSubmit={(event) => void submit(event)}>
        <label className="auth-field">
          <FieldLabel>Your email address</FieldLabel>
          <input
            type="email"
            name="email"
            autoComplete="username"
            required
            value={input.email}
            onChange={(event) => change('email', event.target.value)}
          />
        </label>
        <div className="auth-row">
          <label className="auth-field">
            <FieldLabel>First name</FieldLabel>
            <input
              name="nameFirst"
              autoComplete="given-name"
              required
              value={input.nameFirst}
              onChange={(event) => change('nameFirst', event.target.value)}
            />
          </label>
          <label className="auth-field">
            <FieldLabel>Last name</FieldLabel>
            <input
              name="nameLast"
              autoComplete="family-name"
              value={input.nameLast}
              onChange={(event) => change('nameLast', event.target.value)}
            />
          </label>
        </div>
        <label className="auth-field">
          <FieldLabel>Password</FieldLabel>
          <input
            type="password"
            name="password"
            autoComplete="new-password"
            minLength={8}
            required
            value={input.password}
            onChange={(event) => change('password', event.target.value)}
          />
        </label>

        <fieldset className="auth-fieldset">
          <legend>Mail server</legend>
          <div className="auth-row">
            <label className="auth-field">
              <FieldLabel>IMAP host</FieldLabel>
              <input
                name="imapHost"
                placeholder="mail.example.com"
                value={input.imapHost}
                onChange={(event) => change('imapHost', event.target.value)}
              />
            </label>
            <label className="auth-field auth-field-narrow">
              <FieldLabel optional>Port</FieldLabel>
              <input
                type="number"
                name="imapPort"
                inputMode="numeric"
                value={input.imapPort}
                onChange={(event) => change('imapPort', Number(event.target.value))}
              />
            </label>
          </div>
          <label className="auth-field">
            <FieldLabel>Username</FieldLabel>
            <input
              name="imapUser"
              autoComplete="off"
              required
              value={input.imapUser}
              onChange={(event) => change('imapUser', event.target.value)}
            />
          </label>
          <label className="auth-field">
            <FieldLabel optional>Mail password</FieldLabel>
            <input
              type="password"
              name="imapPassword"
              autoComplete="off"
              value={input.imapPassword}
              onChange={(event) => change('imapPassword', event.target.value)}
            />
          </label>
        </fieldset>

        {/* Setup starts the import (#75), so the form says so: the next screen
            fills while it is open, and nobody waits for an empty inbox. */}
        <p className="auth-note">Your inbox starts importing as soon as the account is created.</p>

        {error ? (
          <p className="auth-error" role="alert">
            {error}
          </p>
        ) : null}
        <button className="btn-primary" type="submit" disabled={busy}>
          {busy ? 'Creating…' : 'Create account'}
        </button>
      </form>
    </AuthFrame>
  )
}

function AuthFrame({ title, children }: { title: string; children: ReactNode }) {
  return (
    <main className="auth-page">
      <div className="auth-card">
        <h1 className="auth-brand">
          <span className="brand-mark">PL</span>
          <span className="brand-word">Mail</span>
        </h1>
        <h2 className="auth-title">{title}</h2>
        {children}
      </div>
    </main>
  )
}

/** The sentence to show for anything the call threw. */
export function messageOf(error: unknown): string {
  if (error instanceof ApiError) return error.message
  if (error instanceof Error && error.message) return error.message
  return 'Something went wrong. Try again.'
}
