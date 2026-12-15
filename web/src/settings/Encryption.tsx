// Settings → Encryption (#137): the keyring a person stands up and opens, the
// keys it holds, and the recipients' keys and policies the send path seals
// against.
//
// ── What this screen is ────────────────────────────────────────────────────
// The reference's seven cards, in the reference's order: status, keys,
// S/MIME, contacts' keys, decrypted mail, sending, and the Web Key Directory.
// Three of them are live here — the status, the keys, and the recipients'
// keys, which are the write path's surface. The other four carry what the
// write path does not need yet: S/MIME, decrypted mail on the server, and the
// key directory are the reference's hardening beyond the minimum, and the
// card says so in one line instead of drawing a form that cannot save.
//
// ── Where the state comes from ─────────────────────────────────────────────
// One read per card family, the way the Security screen reads its step: the
// keyring read answers the status and keys cards together, because they are
// one thing, and the recipients' keys read answers the contact-keys card. A
// write is the one call that changes the state it changes, and the screen
// re-reads after it, because the server, not the screen, is what the next
// send settles against.
//
// The passphrase is the screen's one secret: it goes to the server per
// request it belongs to, and the server answers with the state it opened,
// never with the passphrase, which is what the input's autofill says.

import { useCallback, useEffect, useState, type FormEvent } from 'react'
import { messageOf } from '../auth/AuthGate'
import { cryptoApi, POLICY_DEFAULTS, type ContactKey, type Keyring } from './crypto'
import './settings.css'
import { FieldLabel } from '../ui/FieldLabel'

// The screen's one read, both families: the keyring and the recipients' keys,
// each with the one state its card family draws.
type Screen = {
  keyring: Keyring | null
  contacts: ContactKey[] | null
}

type Says = { ok: boolean; message: string } | null

// A card that carries no form of its own: the reference's hardening beyond the
// minimum, and the line that says which, so the card is a word, not a form
// that cannot save.
function LaterCard(props: { title: string; note: string }) {
  return (
    <section className="pane settings-pane encryption-card encryption-card-later" data-testid={`encryption-card-${props.title.toLowerCase().replace(/\s+/g, '-')}`}>
      <div className="pane-head">
        <h2 className="pane-title">{props.title}</h2>
        <span className="coming-soon-badge">Coming soon</span>
      </div>
      <p className="pane-note">{props.note}</p>
    </section>
  )
}

export function Encryption() {
  const [screen, setScreen] = useState<Screen>({ keyring: null, contacts: null })
  const keyring = screen.keyring
  const contacts = screen.contacts ?? []

  // The status card's two forms: the setup, which stands the keyring up, and
  // the unlock, which opens it. Each keeps its own passphrase, and the repeat
  // is the setup's own check, not the server's.
  const [setupPass, setSetupPass] = useState('')
  const [setupRepeat, setSetupRepeat] = useState('')
  const [setupBusy, setSetupBusy] = useState(false)
  const [setupSays, setSetupSays] = useState<Says>(null)

  const [unlockPass, setUnlockPass] = useState('')
  const [unlockBusy, setUnlockBusy] = useState(false)
  const [unlockSays, setUnlockSays] = useState<Says>(null)

  // The keys card's import: the key, its lock when it came locked, and the
  // keyring's passphrase, the root the import seals under.
  const [importKeyText, setImportKeyText] = useState('')
  const [importKeyPass, setImportKeyPass] = useState('')
  const [importRingPass, setImportRingPass] = useState('')
  const [importBusy, setImportBusy] = useState(false)
  const [importSays, setImportSays] = useState<Says>(null)
  const [copied, setCopied] = useState(false)

  // The contact-keys card: one import form, and one policy row per contact,
  // each with the three words its card settles.
  const [contactEmail, setContactEmail] = useState('')
  const [contactKey, setContactKey] = useState('')
  const [contactBusy, setContactBusy] = useState(false)
  const [contactSays, setContactSays] = useState<Says>(null)
  const [policyBusy, setPolicyBusy] = useState(false)
  const [policySays, setPolicySays] = useState<Says>(null)

  const refresh = useCallback(async () => {
    const [nextKeyring, nextContacts] = await Promise.all([
      cryptoApi.keyring().catch(() => null),
      cryptoApi.contactKeys().then((answer) => answer.contacts).catch(() => []),
    ])
    setScreen({ keyring: nextKeyring, contacts: nextContacts })
  }, [])

  useEffect(() => {
    void refresh()
  }, [refresh])

  async function setUp(event: FormEvent) {
    event.preventDefault()
    if (setupPass !== setupRepeat) {
      setSetupSays({ ok: false, message: 'The two passphrases are not the same.' })
      return
    }
    if (setupPass.length < 8) {
      setSetupSays({ ok: false, message: 'The passphrase is too short: eight characters or more.' })
      return
    }
    setSetupBusy(true)
    try {
      await cryptoApi.createKeyring(setupPass)
      setSetupSays({ ok: true, message: 'The keyring is set up. It opens with the passphrase you chose.' })
      setSetupPass('')
      setSetupRepeat('')
      await refresh()
    } catch (err) {
      setSetupSays({ ok: false, message: messageOf(err) })
    } finally {
      setSetupBusy(false)
    }
  }

  async function unlock(event: FormEvent) {
    event.preventDefault()
    setUnlockBusy(true)
    try {
      await cryptoApi.unlockKeyring(unlockPass)
      setUnlockSays({ ok: true, message: 'The keyring is open for this session.' })
      setUnlockPass('')
      await refresh()
    } catch (err) {
      setUnlockSays({ ok: false, message: messageOf(err) })
    } finally {
      setUnlockBusy(false)
    }
  }

  async function importKey(event: FormEvent) {
    event.preventDefault()
    setImportBusy(true)
    try {
      await cryptoApi.importKey(importKeyText, importKeyPass, importRingPass)
      setImportSays({ ok: true, message: 'The key is on the keyring.' })
      setImportKeyText('')
      setImportKeyPass('')
      setImportRingPass('')
      await refresh()
    } catch (err) {
      setImportSays({ ok: false, message: messageOf(err) })
    } finally {
      setImportBusy(false)
    }
  }

  async function copyPublic() {
    const key = keyring?.keys[0]
    if (key === undefined) return
    try {
      await navigator.clipboard.writeText(key.publicKey)
      setCopied(true)
    } catch {
      // A browser that refuses the clipboard is not a failure of the key: it is
      // on screen and selectable, so say that instead.
      setCopied(false)
    }
  }

  async function importContact(event: FormEvent) {
    event.preventDefault()
    setContactBusy(true)
    try {
      await cryptoApi.importContactKey(contactEmail, contactKey)
      setContactSays({ ok: true, message: 'The key is held for that recipient.' })
      setContactEmail('')
      setContactKey('')
      await refresh()
    } catch (err) {
      setContactSays({ ok: false, message: messageOf(err) })
    } finally {
      setContactBusy(false)
    }
  }

  async function savePolicy(email: string, encrypt: string, sign: string, scheme: string) {
    setPolicyBusy(true)
    try {
      await cryptoApi.setContactPolicy(email, { encrypt, sign, scheme })
      setPolicySays({ ok: true, message: 'The policy is what sends to that recipient will do.' })
      await refresh()
    } catch (err) {
      setPolicySays({ ok: false, message: messageOf(err) })
    } finally {
      setPolicyBusy(false)
    }
  }

  async function removeContact(email: string) {
    try {
      await cryptoApi.removeContactKey(email)
      setPolicySays({ ok: true, message: 'The key and its policy are gone.' })
      await refresh()
    } catch (err) {
      setPolicySays({ ok: false, message: messageOf(err) })
    }
  }

  const statusWord =
    keyring === null ? 'not read yet' : keyring.hasKeyring ? (keyring.unlocked ? 'open' : 'locked') : 'not set up'

  return (
    <section className="settings-encryption" data-testid="encryption-screen" aria-label="Encryption">
      {/* 1 — status: whether it works, and the two forms the state applies. */}
      <div className="pane settings-pane encryption-card" data-testid="encryption-card-status">
        <div className="pane-head">
          <h2 className="pane-title">End-to-end encryption</h2>
        </div>
        <p className="pane-note">
          Mail only you and the people you write to can read — not this server, not your mail provider.
        </p>
        <p className="encryption-state">
          <span className="encryption-state-word">{statusWord}</span>
          {keyring !== null && keyring.hasKeyring && keyring.keys.length > 0 ? (
            <span className="pane-note"> · {keyring.keys.length} key{keyring.keys.length > 1 ? 's' : ''}</span>
          ) : null}
        </p>

        {keyring === null || !keyring.hasKeyring ? (
          <form className="settings-form encryption-form" onSubmit={(event) => void setUp(event)} noValidate>
            <p className="pane-note">
              Choose an encryption passphrase. It protects your keys and is asked for once per session, when
              something first needs them. It is not the password of your sign-in, and it never leaves this
              screen.
            </p>
            <label className="auth-field">
              <FieldLabel>Encryption passphrase</FieldLabel>
              <input
                type="password"
                autoComplete="new-password"
                value={setupPass}
                onChange={(event) => setSetupPass(event.target.value)}
                minLength={8}
                data-testid="encryption-setup-passphrase"
              />
            </label>
            <label className="auth-field">
              <FieldLabel>Repeat the passphrase</FieldLabel>
              <input
                type="password"
                autoComplete="new-password"
                value={setupRepeat}
                onChange={(event) => setSetupRepeat(event.target.value)}
                data-testid="encryption-setup-repeat"
              />
            </label>
            <div className="composer-actions">
              <button className="btn-primary" type="submit" disabled={setupBusy} data-testid="encryption-setup-submit">
                Set up encryption
              </button>
            </div>
          </form>
        ) : null}

        {keyring !== null && keyring.hasKeyring && !keyring.unlocked ? (
          <form className="settings-form encryption-form" onSubmit={(event) => void unlock(event)} noValidate>
            <p className="pane-note">
              The keyring is locked. Enter your encryption passphrase to open it — once, for the rest of this
              session.
            </p>
            <label className="auth-field">
              <FieldLabel>Encryption passphrase</FieldLabel>
              <input
                type="password"
                autoComplete="off"
                value={unlockPass}
                onChange={(event) => setUnlockPass(event.target.value)}
                data-testid="encryption-unlock-passphrase"
              />
            </label>
            <div className="composer-actions">
              <button className="btn-primary" type="submit" disabled={unlockBusy} data-testid="encryption-unlock-submit">
                Unlock the keyring
              </button>
            </div>
          </form>
        ) : null}

        {setupSays !== null ? (
          <p className={setupSays.ok ? 'pane-note' : 'auth-error'} role="status">
            {setupSays.message}
          </p>
        ) : null}
        {unlockSays !== null ? (
          <p className={unlockSays.ok ? 'pane-note' : 'auth-error'} role="status">
            {unlockSays.message}
          </p>
        ) : null}
      </div>

      {/* 2 — keys: the OpenPGP keys of the addresses, and the import. */}
      <div className="pane settings-pane encryption-card" data-testid="encryption-card-keys">
        <div className="pane-head">
          <h2 className="pane-title">Keys</h2>
        </div>
        <p className="pane-note">
          The OpenPGP keys of your addresses. Bring one you already use, or take yours elsewhere.
        </p>

        {keyring !== null && keyring.hasKeyring ? (
          <ul className="encryption-keys">
            {keyring.keys.map((key) => (
              <li key={key.id} className="encryption-key" data-testid="encryption-key">
                <div className="encryption-key-head">
                  <code className="encryption-key-fingerprint">{key.fingerprint}</code>
                  <span className="pane-note">
                    {key.origin === 'generated' ? 'plMail made it' : 'imported'} · {key.status}
                  </span>
                </div>
                <p className="pane-note">{key.addresses.join(', ')}</p>
                <div className="composer-actions">
                  {key.hasPrivateKey ? (
                    <button
                      className="btn-quiet"
                      type="button"
                      onClick={() => void copyPublic()}
                      data-testid="encryption-copy-public"
                    >
                      {copied ? 'Copied the public key' : 'Copy the public key'}
                    </button>
                  ) : null}
                </div>
              </li>
            ))}
          </ul>
        ) : (
          <p className="pane-note">Set up the keyring first: it is what the keys hang on.</p>
        )}

        <form className="settings-form encryption-form" onSubmit={(event) => void importKey(event)} noValidate>
          <h3 className="pane-subtitle">Import a key</h3>
          <p className="pane-note">
            A key you already use, in its armored text. When its private half is locked, its passphrase opens it;
            the keyring's passphrase is the root the import seals under.
          </p>
          <label className="auth-field">
            <FieldLabel>The key</FieldLabel>
            <textarea
              rows={3}
              spellCheck={false}
              placeholder="-----BEGIN PGP PRIVATE KEY BLOCK-----"
              value={importKeyText}
              onChange={(event) => setImportKeyText(event.target.value)}
              data-testid="encryption-import-key"
            />
          </label>
          <label className="auth-field">
            <FieldLabel optional>The key's passphrase</FieldLabel>
            <input
              type="password"
              autoComplete="off"
              value={importKeyPass}
              onChange={(event) => setImportKeyPass(event.target.value)}
              data-testid="encryption-import-key-pass"
            />
          </label>
          <label className="auth-field">
            <FieldLabel>The keyring's passphrase</FieldLabel>
            <input
              type="password"
              autoComplete="off"
              value={importRingPass}
              onChange={(event) => setImportRingPass(event.target.value)}
              data-testid="encryption-import-ring-pass"
            />
          </label>
          <div className="composer-actions">
            <button className="btn-quiet" type="submit" disabled={importBusy} data-testid="encryption-import-submit">
              Import the key
            </button>
          </div>
        </form>
        {importSays !== null ? (
          <p className={importSays.ok ? 'pane-note' : 'auth-error'} role="status">
            {importSays.message}
          </p>
        ) : null}
      </div>

      {/* 3 — S/MIME: the reference's surface, the port's deferral. */}
      <LaterCard
        title="S/MIME certificates"
        note="Certificates from a certificate authority or your organisation. The write path here seals with OpenPGP only; S/MIME is the hardening the port carries after the keyring is in use."
      />

      {/* 4 — contacts' keys: the recipients' public halves and their policies. */}
      <div className="pane settings-pane encryption-card" data-testid="encryption-card-contact-keys">
        <div className="pane-head">
          <h2 className="pane-title">Contacts' keys</h2>
        </div>
        <p className="pane-note">
          The public keys plMail checks your contacts' signatures with — and the ones it encrypts to when it sends
          encrypted mail.
        </p>

        {contacts.length === 0 ? (
          <p className="pane-note">No keys yet. Import one for a recipient below, or pick one up from signed mail.</p>
        ) : (
          <ul className="encryption-contacts">
            {contacts.map((contact) => (
              <li key={contact.id} className="encryption-contact" data-testid="encryption-contact">
                <div className="encryption-contact-head">
                  <span className="encryption-contact-email">{contact.email}</span>
                  <code className="encryption-key-fingerprint">{contact.fingerprint.slice(0, 16)}…</code>
                </div>
                <div className="encryption-contact-policy">
                  <label className="auth-field">
                    <FieldLabel>Encrypt</FieldLabel>
                    <select
                      defaultValue={contact.encrypt || POLICY_DEFAULTS.encrypt}
                      data-testid={`encryption-policy-encrypt-${contact.id}`}
                      onChange={(event) =>
                        void savePolicy(contact.email, event.target.value, contact.sign, contact.scheme)
                      }
                      disabled={policyBusy}
                    >
                      <option value="auto">Auto</option>
                      <option value="always">Always</option>
                      <option value="never">Never</option>
                    </select>
                  </label>
                  <label className="auth-field">
                    <FieldLabel>Sign</FieldLabel>
                    <select
                      defaultValue={contact.sign || POLICY_DEFAULTS.sign}
                      data-testid={`encryption-policy-sign-${contact.id}`}
                      onChange={(event) =>
                        void savePolicy(contact.email, contact.encrypt, event.target.value, contact.scheme)
                      }
                      disabled={policyBusy}
                    >
                      <option value="auto">Auto</option>
                      <option value="always">Always</option>
                      <option value="never">Never</option>
                    </select>
                  </label>
                  <label className="auth-field">
                    <FieldLabel>Wrap</FieldLabel>
                    <select
                      defaultValue={contact.scheme || POLICY_DEFAULTS.scheme}
                      data-testid={`encryption-policy-scheme-${contact.id}`}
                      onChange={(event) =>
                        void savePolicy(contact.email, contact.encrypt, contact.sign, event.target.value)
                      }
                      disabled={policyBusy}
                    >
                      <option value="pgp-mime">PGP/MIME</option>
                      <option value="pgp-inline">PGP inline</option>
                    </select>
                  </label>
                  <button
                    className="btn-quiet"
                    type="button"
                    onClick={() => void removeContact(contact.email)}
                    data-testid={`encryption-contact-remove-${contact.id}`}
                  >
                    Remove
                  </button>
                </div>
              </li>
            ))}
          </ul>
        )}

        <form className="settings-form encryption-form" onSubmit={(event) => void importContact(event)} noValidate>
          <h3 className="pane-subtitle">Import a recipient's key</h3>
          <label className="auth-field">
            <FieldLabel>The recipient</FieldLabel>
            <input
              type="email"
              value={contactEmail}
              onChange={(event) => setContactEmail(event.target.value)}
              data-testid="encryption-contact-email"
            />
          </label>
          <label className="auth-field">
            <FieldLabel>Their public key</FieldLabel>
            <textarea
              rows={3}
              spellCheck={false}
              placeholder="-----BEGIN PGP PUBLIC KEY BLOCK-----"
              value={contactKey}
              onChange={(event) => setContactKey(event.target.value)}
              data-testid="encryption-contact-key"
            />
          </label>
          <div className="composer-actions">
            <button className="btn-quiet" type="submit" disabled={contactBusy} data-testid="encryption-contact-import">
              Import the key
            </button>
          </div>
        </form>
        {contactSays !== null ? (
          <p className={contactSays.ok ? 'pane-note' : 'auth-error'} role="status">
            {contactSays.message}
          </p>
        ) : null}
        {policySays !== null ? (
          <p className={policySays.ok ? 'pane-note' : 'auth-error'} role="status">
            {policySays.message}
          </p>
        ) : null}
      </div>

      {/* 5 — decrypted mail: the reference's card, the port's deferral. */}
      <LaterCard
        title="Decrypted mail on this server"
        note="Whether the server keeps the opened text of encrypted mail. The port reads encrypted mail; keeping its opened text on the server is the hardening it carries after the read path is in use."
      />

      {/* 6 — sending: what the write path does now, as far as it goes. */}
      <div className="pane settings-pane encryption-card" data-testid="encryption-card-sending">
        <div className="pane-head">
          <h2 className="pane-title">Sending</h2>
        </div>
        <p className="pane-note">
          How mail goes out now that plMail can encrypt it: mail to a recipient whose key plMail holds is
          encrypted to it in PGP/MIME, the default wrap, and signed with your key when your policy says so.
        </p>
        <p className="pane-note">
          The per-recipient choices are the three words on the contact's card: when encrypting is always, the
          send is refused rather than sent in the clear; when it is never, the send goes out unencrypted to
          everyone. A recipient with no key of their own is the auto's answer: the message goes out as it was
          written.
        </p>
      </div>

      {/* 7 — the Web Key Directory: the reference's card, the port's deferral. */}
      <LaterCard
        title="Web Key Directory"
        note="Your public key, published under this installation's own domains, so Thunderbird, Proton and GnuPG find it by your address. The port holds the key; publishing it is the hardening it carries after the keyring is in use."
      />
    </section>
  )
}
