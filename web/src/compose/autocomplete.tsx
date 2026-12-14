// The composer's address autocomplete. The server ranks the rows; this file only
// splits the To line into "what is already there" and "what is being typed", and
// puts a picked address back in the same place.
//
// The ranking rule lives on the server (internal/contacts/suggest.go) so the
// composer, a future mobile client and a test cannot disagree about which address
// comes first.

// The To field with its suggestion menu. The input and the menu live in one
// component because the keyboard belongs to both: ArrowDown moves the highlight
// while the caret stays in the field, so the component must see the key event and
// own the focus.
//
// The list is a combobox, not a menu (WAI-ARIA 1.2 §3.4): the field keeps focus,
// aria-activedescendant names the highlighted row, and Enter takes it. Escape
// closes the list and leaves the typed text alone.

import { useEffect, useId, useState } from 'react'
import { ApiError } from '../auth/api'
import { usePresence } from '../ui/presence'
import './autocomplete.css'

/** One address the server offers. It is the body of /api/contacts/autocomplete. */
export type Suggestion = {
  contactId: number
  name: string
  email: string
}

/**
 * The part of the To line that is being typed: everything after the last comma.
 * A comma is how the field separates one recipient from the next, and the field
 * shows a picked address in the same "Ada Lovelace <ada@example.test>" form it
 * parses back.
 */
export function typedFragment(value: string): { head: string; typed: string } {
  const cut = value.lastIndexOf(',')
  const head = cut < 0 ? '' : value.slice(0, cut + 1)
  const typed = (cut < 0 ? value : value.slice(cut + 1)).trim()
  return { head, typed }
}

/** The To line with the typed fragment replaced by the picked address. */
export function applyPick(value: string, picked: Suggestion): string {
  const { head } = typedFragment(value)
  const written = picked.name ? `${picked.name} <${picked.email}>` : picked.email
  return head === '' ? `${written}, ` : `${head} ${written}, `
}

/**
 * Asks the server for the addresses that match the text.
 *
 * The caller passes its own signal so a keystroke can cancel the request the
 * keystroke before it made: without that, a slow answer for "ad" can land after
 * the answer for "ada" and replace it.
 */
export async function suggestAddresses(typed: string, signal?: AbortSignal): Promise<Suggestion[]> {
  const query = typed.trim()
  if (query === '') return []

  let response: Response
  try {
    response = await fetch(`/api/contacts/autocomplete?q=${encodeURIComponent(query)}`, {
      signal,
      credentials: 'same-origin',
    })
  } catch (err) {
    // A cancelled request is the normal case: the next keystroke replaced it.
    if (err instanceof DOMException && err.name === 'AbortError') return []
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

  const rows =
    body && typeof body === 'object' && 'suggestions' in body && Array.isArray(body.suggestions)
      ? (body.suggestions as Suggestion[])
      : []
  // The server already ranked and deduplicated. Keeping only well-formed rows is
  // the one thing this side refuses to trust.
  return rows.filter((row) => row && typeof row.email === 'string' && row.email !== '')
}

/** How long typing must pause before the server is asked. One keystroke is not a query. */
const DEBOUNCE_MS = 120

type Props = {
  value: string
  onChange: (value: string) => void
  disabled?: boolean
  name?: string
  placeholder?: string
  testId?: string
}

export function AddressField({ value, onChange, disabled, name, placeholder, testId }: Props) {
  const [rows, setRows] = useState<Suggestion[]>([])
  const [open, setOpen] = useState(false)
  // The list leaves the way it arrived, anchored under its field: it stays one
  // exit duration longer than `open` so the fade-out can play.
  const menu = usePresence(open)
  const [active, setActive] = useState(-1)
  const listId = useId()

  const { typed } = typedFragment(value)

  useEffect(() => {
    if (disabled || typed === '') {
      setRows([])
      setOpen(false)
      setActive(-1)
      return
    }

    // One controller per query: the next keystroke aborts this request, so a slow
    // answer for a shorter prefix cannot overwrite a newer one.
    const controller = new AbortController()
    const timer = window.setTimeout(() => {
      suggestAddresses(typed, controller.signal)
        .then((suggestions) => {
          setRows(suggestions)
          setOpen(suggestions.length > 0)
          setActive(-1)
        })
        .catch(() => {
          // A suggestion list that fails is not worth an error banner over the
          // draft: the person can still type the whole address.
          setRows([])
          setOpen(false)
        })
    }, DEBOUNCE_MS)

    return () => {
      window.clearTimeout(timer)
      controller.abort()
    }
  }, [typed, disabled])

  const pick = (picked: Suggestion) => {
    onChange(applyPick(value, picked))
    setRows([])
    setOpen(false)
    setActive(-1)
  }

  const onKeyDown = (event: React.KeyboardEvent<HTMLInputElement>) => {
    if (!open || rows.length === 0) return
    switch (event.key) {
      case 'ArrowDown':
        event.preventDefault()
        setActive((index) => (index + 1) % rows.length)
        return
      case 'ArrowUp':
        event.preventDefault()
        setActive((index) => (index <= 0 ? rows.length - 1 : index - 1))
        return
      case 'Enter': {
        // Only a highlighted row takes the Enter. Otherwise Enter is the composer's,
        // as it was before this list existed.
        const highlighted = active >= 0 ? rows[active] : undefined
        if (highlighted) {
          event.preventDefault()
          pick(highlighted)
        }
        return
      }
      case 'Escape':
        event.preventDefault()
        setOpen(false)
        setActive(-1)
        return
    }
  }

  return (
    <span className="address-field">
      <input
        type="text"
        name={name}
        data-testid={testId}
        placeholder={placeholder}
        value={value}
        disabled={disabled}
        role="combobox"
        aria-expanded={open}
        aria-controls={listId}
        aria-autocomplete="list"
        aria-activedescendant={open && active >= 0 ? `${listId}-${active}` : undefined}
        autoComplete="off"
        onChange={(event) => onChange(event.target.value)}
        onKeyDown={onKeyDown}
        // A tap elsewhere closes the list. The pick itself runs on mousedown, so a
        // blur that arrives first cannot swallow the click.
        onBlur={() => setOpen(false)}
      />
      {menu.mounted ? (
        <ul
          className={menu.closing ? 'address-menu is-closing' : 'address-menu'}
          id={listId}
          role="listbox"
          aria-label="Contacts"
          data-state={menu.closing ? 'closed' : 'open'}
          data-testid="address-menu"
        >
          {rows.map((row, index) => (
            <li
              key={`${row.contactId}-${row.email}`}
              id={`${listId}-${index}`}
              role="option"
              aria-selected={index === active}
              className={index === active ? 'address-option active' : 'address-option'}
              data-testid="address-option"
              // mousedown, not click: the input's blur fires before a click lands.
              onMouseDown={(event) => {
                event.preventDefault()
                pick(row)
              }}
            >
              <span className="address-name">{row.name}</span>
              <span className="address-email">{row.email}</span>
            </li>
          ))}
        </ul>
      ) : null}
    </span>
  )
}
