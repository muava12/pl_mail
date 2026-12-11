/*
 * The search results under the toolbar, drawn from GET /api/mail/search.
 *
 * That route runs Email/query and then SearchSnippet/get inside the Go server.
 * The browser cannot call /jmap/api itself: it holds no app password, which is
 * the same reason the month view reads /api/calendar/events (web/README.md,
 * server/cmd/plmail/handleCalendarMonth).
 *
 * A matched word arrives wrapped in the sentinels \x02 and \x03 and is drawn as
 * a <mark> by snippet.ts. The row keeps the list's own markup (mail-row,
 * row-content, row-subject, row-snippet), so a result looks like a message and
 * not like a second design.
 */
import { useEffect, useState } from 'react'
import { snippetSegments } from './snippet'

/** One row of the answer: the two fields that can carry a mark. */
type SearchHit = {
  emailId: string
  subject: string
  preview: string
}

type SearchPayload = {
  query: string
  total: number
  emails: SearchHit[]
}

type Props = {
  /** The text in the search box. Empty means no results panel at all. */
  query: string
  /** How long to wait after the last keystroke, in ms. */
  debounceMs?: number
}

/** A string with its sentinels turned into marks. */
function Marked({ value }: { value: string }) {
  return (
    <>
      {snippetSegments(value).map((segment, index) =>
        segment.marked ? (
          <mark key={index}>{segment.text}</mark>
        ) : (
          <span key={index}>{segment.text}</span>
        ),
      )}
    </>
  )
}

export function SearchResults({ query, debounceMs = 220 }: Props) {
  const [payload, setPayload] = useState<SearchPayload | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [loading, setLoading] = useState(false)

  const trimmed = query.trim()

  useEffect(() => {
    if (trimmed === '') {
      setPayload(null)
      setError(null)
      setLoading(false)
      return
    }

    const controller = new AbortController()
    const timer = setTimeout(() => {
      setLoading(true)
      setError(null)
      fetch(`/api/mail/search?q=${encodeURIComponent(trimmed)}`, { signal: controller.signal })
        .then(async (response) => {
          if (!response.ok) {
            const body = (await response.json().catch(() => null)) as { error?: string } | null
            throw new Error(body?.error ?? `Request failed (${response.status})`)
          }
          return (await response.json()) as SearchPayload
        })
        .then((data) => {
          setPayload(data)
          setLoading(false)
        })
        .catch((cause: unknown) => {
          if (controller.signal.aborted) return
          setError(cause instanceof Error ? cause.message : 'Could not search')
          setLoading(false)
        })
    }, debounceMs)

    return () => {
      clearTimeout(timer)
      controller.abort()
    }
  }, [trimmed, debounceMs])

  if (trimmed === '') return null

  if (error !== null) {
    return (
      <p className="empty search-status" role="status">
        Search failed: {error}
      </p>
    )
  }

  // The spinner is a line of text, not an overlay: an empty answer must end in
  // the empty state below, and a spinner that outlives its request is worse
  // than none.
  if (loading || payload === null) {
    return (
      <p className="empty search-status" role="status">
        Searching…
      </p>
    )
  }

  if (payload.emails.length === 0) {
    return (
      <p className="empty search-empty" role="status">
        No messages match “{payload.query}”.
      </p>
    )
  }

  return (
    <ul className="list-rows search-rows">
      {payload.emails.map((hit) => (
        <li className="mail-row" key={hit.emailId}>
          <div className="row-content">
            <div className="row-line">
              <span className="row-subject">
                <Marked value={hit.subject} />
              </span>
              <span className="row-snippet">
                <Marked value={hit.preview} />
              </span>
            </div>
          </div>
        </li>
      ))}
    </ul>
  )
}
