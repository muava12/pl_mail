// Settings → Profile (#159): the name, the picture and the saved handwritten
// signature.
//
// ── The two cards, from the reference ─────────────────────────────────────
// templates/settings/_profile.html.twig draws a card per subject: `card-profile`
// ("Your profile") and `card-handwriting` ("Handwritten signature"). Its third
// card, Libravatar, is drawn only where the installation serves Libravatar, and
// this server does not, so it is absent rather than present and dead.
//
// ── Why the signature is a card of its own ────────────────────────────────
// The reference's own note: the pad hands a file input a PNG it just drew, and
// mixing that into the profile form would send a half-drawn signature along with
// a name change. So it is saved by its own press, and it is NOT the Signatures
// page, which is the block of text appended to outgoing mail.
//
// ── What talks to the server ──────────────────────────────────────────────
// Four routes, all of them the signed-in person's own: GET /api/profile,
// POST /api/profile (the two names and, when one was picked, the picture),
// POST /api/profile/signature, and DELETE /api/profile/signature. The pictures
// come back from /api/profile/avatar and /api/profile/signature, which answer
// whoever the session names — no filename is ever in an address.

import { useEffect, useRef, useState, type FormEvent, type PointerEvent as ReactPointerEvent } from 'react'
import { ApiError } from '../auth/api'
import { messageOf } from '../auth/AuthGate'
import {
  AVATAR_ACCEPT,
  blankProfile,
  nameProblem,
  pictureProblem,
  profileForm,
  signatureForm,
  type ProfileRow,
} from './profile'
import './profile.css'
import { FieldLabel } from '../ui/FieldLabel'

/** A sentence the screen says back: what happened, or what went wrong. */
type Says = { ok: boolean; message: string } | null

async function send<T>(path: string, init?: RequestInit): Promise<T> {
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

export function Profile() {
  const [row, setRow] = useState<ProfileRow>(blankProfile())
  const [loaded, setLoaded] = useState(false)
  const [says, setSays] = useState<Says>(null)
  const [busy, setBusy] = useState(false)

  // The picture waiting to be sent, and the tick that clears the one already
  // saved. Both are cleared when a save lands, because the row then says what the
  // server kept.
  const [picture, setPicture] = useState<File | null>(null)
  const [removePicture, setRemovePicture] = useState(false)
  const pictureInput = useRef<HTMLInputElement | null>(null)

  const [signatureSays, setSignatureSays] = useState<Says>(null)
  const [signatureBusy, setSignatureBusy] = useState(false)

  useEffect(() => {
    let cancelled = false
    void (async () => {
      try {
        const next = await send<ProfileRow>('/api/profile')
        if (!cancelled) setRow(next)
      } catch (err) {
        if (!cancelled) setSays({ ok: false, message: messageOf(err) })
      } finally {
        if (!cancelled) setLoaded(true)
      }
    })()
    return () => {
      cancelled = true
    }
  }, [])

  async function save(event: FormEvent) {
    event.preventDefault()
    const problem = nameProblem(row.nameFirst, row.nameLast)
    if (problem !== '') {
      setSays({ ok: false, message: problem })
      return
    }
    if (picture !== null) {
      const refusal = pictureProblem(picture)
      if (refusal !== '') {
        setSays({ ok: false, message: refusal })
        return
      }
    }

    setBusy(true)
    setSays(null)
    try {
      const next = await send<ProfileRow>('/api/profile', {
        method: 'POST',
        body: profileForm(row, picture, removePicture),
      })
      setRow(next)
      setPicture(null)
      setRemovePicture(false)
      if (pictureInput.current !== null) pictureInput.current.value = ''
      setSays({ ok: true, message: 'Saved.' })
    } catch (err) {
      setSays({ ok: false, message: messageOf(err) })
    } finally {
      setBusy(false)
    }
  }

  async function removeSignature() {
    setSignatureBusy(true)
    setSignatureSays(null)
    try {
      setRow(await send<ProfileRow>('/api/profile/signature', { method: 'DELETE' }))
      setSignatureSays({ ok: true, message: 'Signature removed.' })
    } catch (err) {
      setSignatureSays({ ok: false, message: messageOf(err) })
    } finally {
      setSignatureBusy(false)
    }
  }

  return (
    <section className="settings-profile" data-testid="profile-screen" aria-label="Profile">
      <div className="pane settings-pane profile-card" data-testid="profile-card-profile">
        <div className="pane-head">
          <h2 className="pane-title" id="profile-head">
            Your profile
          </h2>
        </div>
        <p className="pane-note">The name and picture shown on the mail you send.</p>

        {says !== null && !says.ok ? (
          <p className="auth-error" role="alert" data-testid="profile-error">
            {says.message}
          </p>
        ) : null}
        {says !== null && says.ok ? (
          <p className="pane-note" role="status" data-testid="profile-saved">
            {says.message}
          </p>
        ) : null}

        <form className="settings-form" onSubmit={(event) => void save(event)} noValidate>
          <label className="auth-field">
            <FieldLabel>First name</FieldLabel>
            <input
              name="nameFirst"
              autoComplete="given-name"
              value={row.nameFirst}
              disabled={!loaded || busy}
              onChange={(event) => setRow({ ...row, nameFirst: event.currentTarget.value })}
            />
          </label>

          <label className="auth-field">
            <FieldLabel>Last name</FieldLabel>
            <input
              name="nameLast"
              autoComplete="family-name"
              value={row.nameLast}
              disabled={!loaded || busy}
              onChange={(event) => setRow({ ...row, nameLast: event.currentTarget.value })}
            />
          </label>

          {row.hasAvatar ? (
            <div className="profile-picture">
              {/* alt is empty on purpose: the line beside it says what the picture is. */}
              <img src="/api/profile/avatar" alt="" className="profile-picture-image" />
              <span className="pane-note">Current picture</span>
            </div>
          ) : null}

          <label className="auth-field">
            <FieldLabel optional>Picture</FieldLabel>
            <input
              ref={pictureInput}
              name="avatar"
              type="file"
              accept={AVATAR_ACCEPT}
              disabled={!loaded || busy}
              data-testid="profile-picture-field"
              onChange={(event) => setPicture(event.currentTarget.files?.[0] ?? null)}
            />
          </label>
          <p className="pane-note">PNG, JPEG, GIF or WebP, up to 4 MB.</p>

          {row.hasAvatar ? (
            <label className="profile-tick">
              <input
                name="removeAvatar"
                type="checkbox"
                checked={removePicture}
                disabled={!loaded || busy}
                onChange={(event) => setRemovePicture(event.currentTarget.checked)}
              />
              <span>Remove the current picture</span>
            </label>
          ) : null}

          <div>
            <button className="btn-primary" type="submit" disabled={!loaded || busy}>
              {busy ? 'Saving…' : 'Save profile'}
            </button>
          </div>
        </form>
      </div>

      <HandwritingCard
        hasSignature={row.hasSignature}
        says={signatureSays}
        busy={signatureBusy}
        onSave={setRow}
        onSays={setSignatureSays}
        onRemove={() => void removeSignature()}
      />
    </section>
  )
}

/** The pad's drawing context, or null when the browser gives it none. */
function contextOf(element: HTMLCanvasElement | null): CanvasRenderingContext2D | null {
  if (element === null) return null
  return element.getContext('2d')
}

/**
 * The handwritten signature card: the one that is saved, and the pad that draws
 * the next one.
 *
 * The pad is a canvas with the pointer events the reference binds
 * (settings/signature_pad_controller.js): stroke while the button is down, stop on
 * up, on leave and on cancel. `touch-action: none` in profile.css is what stops a
 * finger stroke scrolling the pane instead of drawing on the pad.
 */
function HandwritingCard(props: {
  hasSignature: boolean
  says: Says
  busy: boolean
  onSave: (row: ProfileRow) => void
  onSays: (says: Says) => void
  onRemove: () => void
}) {
  const canvas = useRef<HTMLCanvasElement | null>(null)
  const drawing = useRef(false)
  const [inked, setInked] = useState(false)

  // The canvas is sized in device pixels and drawn in CSS ones, so a stroke lands
  // where the pointer is on a phone as well as on a laptop. It is sized again when
  // the card changes height, which is what a saved signature does.
  useEffect(() => {
    const element = canvas.current
    if (element === null) return

    const size = () => {
      const box = element.getBoundingClientRect()
      const ratio = window.devicePixelRatio || 1
      element.width = Math.max(1, Math.round(box.width * ratio))
      element.height = Math.max(1, Math.round(box.height * ratio))
      const context = element.getContext('2d')
      if (context === null) return
      context.scale(ratio, ratio)
      context.lineWidth = 2
      context.lineCap = 'round'
      context.lineJoin = 'round'
      context.strokeStyle = '#1c1917'
    }

    size()
    const observer = new ResizeObserver(size)
    observer.observe(element)
    return () => observer.disconnect()
  }, [props.hasSignature])

  function point(event: ReactPointerEvent<HTMLCanvasElement>) {
    const element = canvas.current
    if (element === null) return { x: 0, y: 0 }
    const box = element.getBoundingClientRect()
    return { x: event.clientX - box.left, y: event.clientY - box.top }
  }

  function start(event: ReactPointerEvent<HTMLCanvasElement>) {
    const element = canvas.current
    const context = contextOf(element)
    if (element === null || context === null) return
    element.setPointerCapture(event.pointerId)
    drawing.current = true
    const at = point(event)
    context.beginPath()
    context.moveTo(at.x, at.y)
  }

  function stroke(event: ReactPointerEvent<HTMLCanvasElement>) {
    if (!drawing.current) return
    const context = contextOf(canvas.current)
    if (context === null) return
    const pen = point(event)
    context.lineTo(pen.x, pen.y)
    context.stroke()
    setInked(true)
  }

  function end(event: ReactPointerEvent<HTMLCanvasElement>) {
    const element = canvas.current
    drawing.current = false
    if (element !== null && element.hasPointerCapture(event.pointerId)) {
      element.releasePointerCapture(event.pointerId)
    }
  }

  function clear() {
    const element = canvas.current
    const context = contextOf(element)
    if (element === null || context === null) return
    context.clearRect(0, 0, element.width, element.height)
    setInked(false)
  }

  async function saveSignature() {
    const element = canvas.current
    if (element === null) return
    props.onSays(null)
    try {
      const png = await new Promise<Blob | null>((resolve) => element.toBlob(resolve, 'image/png'))
      if (png === null) throw new ApiError(0, 'The pad could not be read. Draw it again.')
      props.onSave(await send<ProfileRow>('/api/profile/signature', { method: 'POST', body: signatureForm(png) }))
      clear()
      props.onSays({ ok: true, message: 'Signature saved.' })
    } catch (err) {
      props.onSays({ ok: false, message: messageOf(err) })
    }
  }

  return (
    <div className="pane settings-pane profile-card" data-testid="profile-card-handwriting">
      <div className="pane-head">
        <h2 className="pane-title">Handwritten signature</h2>
      </div>
      <p className="pane-note">
        Draw it once, and place it on a PDF without drawing it again. It is a picture of your name, not
        a digital certificate.
      </p>

      {props.says !== null && !props.says.ok ? (
        <p className="auth-error" role="alert" data-testid="signature-error">
          {props.says.message}
        </p>
      ) : null}
      {props.says !== null && props.says.ok ? (
        <p className="pane-note" role="status" data-testid="signature-saved">
          {props.says.message}
        </p>
      ) : null}

      {props.hasSignature ? (
        <div className="profile-signature-saved">
          <img
            src="/api/profile/signature"
            alt="Your saved signature"
            className="profile-signature-image"
          />
          <button
            className="btn-quiet"
            type="button"
            disabled={props.busy}
            data-testid="signature-remove"
            onClick={props.onRemove}
          >
            Remove saved signature
          </button>
        </div>
      ) : null}

      <canvas
        ref={canvas}
        className="profile-pad"
        data-testid="signature-pad"
        onPointerDown={start}
        onPointerMove={stroke}
        onPointerUp={end}
        onPointerLeave={end}
        onPointerCancel={end}
      />

      <div className="profile-pad-actions">
        <button
          className="btn-primary"
          type="button"
          disabled={!inked || props.busy}
          data-testid="signature-save"
          onClick={() => void saveSignature()}
        >
          Save signature
        </button>
        <button className="btn-quiet" type="button" data-testid="signature-clear" onClick={clear}>
          Clear
        </button>
      </div>
    </div>
  )
}
