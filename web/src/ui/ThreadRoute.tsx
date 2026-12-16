/*
 * One conversation, read from the server.
 *
 * The root list links here through a thread id, and this route asks
 * GET /api/mail/thread, which runs Thread/get and Email/get inside the Go
 * server and reads each message's body from the store. The answer carries what
 * the reader needs: the sender, the date, the sanitised body, the reply history
 * apart from it, and the parts the message has.
 *
 * Nothing is invented here. A message whose body the server holds nothing for
 * draws no body, and the view says nothing about it rather than printing text
 * the sender never wrote.
 */
import { useEffect, useState } from 'react'
import { useParams, useSearchParams } from 'react-router-dom'
import { ApiError } from '../auth/api'
import { useCompose } from '../compose/Composer'
import { readThread, type ThreadAnswer } from '../mail/api'
import { accountFromParam } from './accountScope'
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
    bodyHtml: message.bodyHtml ?? '',
    // Absent rather than empty: the view draws its toggle only when there is a
    // history to open.
    quoteHtml: (message.quoteHtml ?? '') === '' ? undefined : message.quoteHtml,
    attachments: message.attachments ?? [],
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
  // The account the address names (#246): a conversation is one account's mail,
  // and the sidebar's highlight is read from the same query.
  const [params] = useSearchParams()
  const account = accountFromParam(params.get('account'))
  const { openReply } = useCompose()
  const [answer, setAnswer] = useState<ThreadAnswer | null>(null)
  const [error, setError] = useState('')

  useEffect(() => {
    const controller = new AbortController()
    readThread(id, controller.signal, account)
      .then(setAnswer)
      .catch((cause: unknown) => {
        if (controller.signal.aborted) return
        setError(cause instanceof ApiError ? cause.message : 'That conversation could not be read.')
      })
    return () => controller.abort()
  }, [id, account])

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
