/*
 * One conversation, read from the server.
 *
 * The root list links here through a thread id, and this route asks
 * GET /api/mail/thread, which runs Thread/get and Email/get inside the Go
 * server. Bodies are not ported yet (server/internal/jmap/mail/email.go
 * publishes no htmlBody), so the answer carries the headers and the view prints
 * no invented text: what is not on the server stays off the page.
 */
import { useEffect, useState } from 'react'
import { useParams } from 'react-router-dom'
import { ApiError } from '../auth/api'
import { useCompose } from '../compose/Composer'
import { readThread, type ThreadAnswer } from '../mail/api'
import { formatRowDate, senderInitial, senderShade } from './MailRow'
import { signatureOf } from './signature'
import { ThreadView, type ThreadMessage } from './ThreadView'

/** One answer message in the shape the framed document draws. */
export function threadMessages(answer: ThreadAnswer, now = new Date()): ThreadMessage[] {
  return answer.messages.map((message) => ({
    id: message.id,
    from: message.sender,
    fromAddress: message.senderAddress,
    to: message.to,
    receivedAt: formatRowDate(new Date(message.receivedAt), now),
    // No body is published yet, so the document draws the headers only.
    bodyHtml: '',
    color: senderShade(message.senderAddress),
    initials: senderInitial(message.sender, message.senderAddress),
    signature: signatureOf({
      fromAddress: message.senderAddress,
      crypto: message.crypto,
      signatureState: message.signatureState,
      signer: message.signer,
    }),
  }))
}

export function ThreadRoute() {
  const { id = '' } = useParams()
  const { openReply } = useCompose()
  const [answer, setAnswer] = useState<ThreadAnswer | null>(null)
  const [error, setError] = useState('')

  useEffect(() => {
    const controller = new AbortController()
    readThread(id, controller.signal)
      .then(setAnswer)
      .catch((cause: unknown) => {
        if (controller.signal.aborted) return
        setError(cause instanceof ApiError ? cause.message : 'That conversation could not be read.')
      })
    return () => controller.abort()
  }, [id])

  if (error !== '') {
    return (
      <section className="list" aria-label="Conversation">
        <div className="list-body">
          <p className="empty" role="alert">
            {error}
          </p>
        </div>
      </section>
    )
  }

  if (answer === null) {
    return (
      <section className="list" aria-label="Conversation">
        <div className="list-body">
          <p className="empty">Loading…</p>
        </div>
      </section>
    )
  }

  return (
    <ThreadView
      subject={answer.subject}
      messages={threadMessages(answer)}
      onReply={(messageId, mode) => void openReply(messageId, mode)}
    />
  )
}
