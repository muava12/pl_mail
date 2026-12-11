// The Drafts folder. It reads the rows the server holds, so a draft written on
// this phone is the same row the next page load lists: nothing here is kept in
// the browser.
//
// A row opens the composer through the draft's own id, and the composer fetches
// the body then, so drawing the folder never downloads the text of every draft.

import { useCallback, useEffect, useState } from 'react'
import { ApiError } from '../auth/api'
import { useCompose } from '../compose/Composer'
import { drafts, formatRecipients, type DraftSummary } from '../compose/api'

export function DraftsList() {
  const { version, openDraft } = useCompose()
  const [rows, setRows] = useState<DraftSummary[]>([])
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(true)

  const load = useCallback(async () => {
    try {
      const answer = await drafts.list()
      setRows(answer.drafts)
      setError('')
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'The drafts folder could not be read.')
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => {
    void load()
  }, [load, version])

  async function open(id: string) {
    try {
      openDraft((await drafts.read(id)).draft)
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'That draft could not be opened.')
    }
  }

  return (
    <section className="list" aria-label="Drafts">
      <div className="list-toolbar">
        <h2 className="list-title">Drafts</h2>
      </div>
      <div className="list-body">
        {error ? (
          <p className="empty" role="alert">
            {error}
          </p>
        ) : loading ? (
          <p className="empty">Loading…</p>
        ) : rows.length === 0 ? (
          <p className="empty">No drafts yet.</p>
        ) : (
          <ul className="list-rows">
            {rows.map((row) => (
              <li key={row.id} className="draft-row">
                <button type="button" className="draft-open" data-testid={`draft-${row.id}`} onClick={() => void open(row.id)}>
                  <span className="draft-to">{formatRecipients(row.to) || 'No recipient'}</span>
                  <span className="draft-subject">{row.subject || '(no subject)'}</span>
                  <span className="draft-preview">{row.preview}</span>
                </button>
              </li>
            ))}
          </ul>
        )}
      </div>
    </section>
  )
}
