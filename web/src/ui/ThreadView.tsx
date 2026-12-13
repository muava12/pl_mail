import { useState } from 'react'
import type { ComposeMode } from '../compose/api'
import { Icons } from './icons'
import type { SignatureVerdict } from './signature'

// One message in a thread, in the shape the reference renders inside its framed
// document (templates/mail/_frame_document.html.twig, _thread_message.html.twig):
// sender line, recipient line, body, and a trailing quoted history behind a
// toggle. The toggle here is client state; the server-side collapser wraps the
// same region with data-plmail-quote, so the two agree on where the quote starts.

export type ThreadMessage = {
  id: string
  from: string
  fromAddress: string
  to: string
  receivedAt: string
  bodyHtml: string
  quoteHtml?: string
  color: string
  initials: string
  /**
   * What the server's signature check found, or null for a plain message. The
   * badge is the only thing on the page that says a message is signed: the mail
   * itself cannot draw it, or a forged message would draw it too.
   */
  signature: SignatureVerdict | null
}

type Props = {
  subject: string
  messages: ThreadMessage[]
  /** Seeds the compose dock from one message: Reply, Reply all or Forward. */
  onReply: (messageId: string, mode: ComposeMode) => void
}

function Message({
  message,
  onReply,
}: {
  message: ThreadMessage
  onReply: Props['onReply']
}) {
  const [quoteOpen, setQuoteOpen] = useState(false)

  return (
    <article className="message">
      <div className="message-head">
        <span className="avatar" style={{ background: message.color }} aria-hidden="true">
          {message.initials}
        </span>
        <div className="message-who">
          <span className="message-from">{message.from}</span>
          <span className="message-meta">
            {message.fromAddress} → {message.to}
          </span>
          {/* The badge belongs under the sender, not beside it: on a phone the
              sender line has no width to spare for a second pill, and who
              signed a message is read once, after who wrote it. */}
          {message.signature ? (
            <span
              className={`message-signature is-${message.signature.state}`}
              data-testid="message-signature"
              data-state={message.signature.state}
              title={message.signature.detail}
            >
              {message.signature.label}
            </span>
          ) : null}
        </div>
        <time className="message-time">{message.receivedAt}</time>
        {/* The three answers a message can be given. They only seed the dock:
            the recipients and the quote are the server's answer, so nothing is
            addressed here. */}
        <button
          type="button"
          className="icon-btn small"
          aria-label="Reply"
          data-testid="reply"
          onClick={() => onReply(message.id, 'reply')}
        >
          <Icons.Send size={14} />
        </button>
        <button
          type="button"
          className="icon-btn small"
          aria-label="Reply all"
          data-testid="reply-all"
          onClick={() => onReply(message.id, 'reply-all')}
        >
          <Icons.Send size={14} />
        </button>
        <button
          type="button"
          className="icon-btn small"
          aria-label="Forward"
          data-testid="forward"
          onClick={() => onReply(message.id, 'forward')}
        >
          <Icons.Send size={14} />
        </button>
        <button className="icon-btn small" aria-label="More">
          <Icons.Ellipsis size={14} />
        </button>
      </div>

      <div className="message-body" dangerouslySetInnerHTML={{ __html: message.bodyHtml }} />

      {message.quoteHtml ? (
        <>
          <button
            type="button"
            className="quote-toggle"
            aria-expanded={quoteOpen}
            onClick={() => setQuoteOpen((open) => !open)}
          >
            {quoteOpen ? 'hide quoted text' : '···'}
          </button>
          {quoteOpen ? (
            <div className="message-quote" dangerouslySetInnerHTML={{ __html: message.quoteHtml }} />
          ) : null}
        </>
      ) : null}
    </article>
  )
}

export function ThreadView({ subject, messages, onReply }: Props) {
  return (
    <section className="thread" aria-label="Thread">
      <header className="thread-head">
        <button className="icon-btn small" aria-label="Back">
          <Icons.ChevronLeft size={16} />
        </button>
        <h1 className="thread-subject">{subject}</h1>
        <span className="thread-count">{messages.length} messages</span>
        <div className="spacer" />
        <button className="icon-btn small" aria-label="Archive">
          <Icons.Inbox size={15} />
        </button>
        <button className="icon-btn small" aria-label="Delete">
          <Icons.Drafts size={15} />
        </button>
        <button className="icon-btn small" aria-label="Label">
          <Icons.Cards size={15} />
        </button>
        <button className="icon-btn small" aria-label="More">
          <Icons.Ellipsis size={15} />
        </button>
      </header>

      <div className="thread-body">
        {messages.map((message) => (
          <Message key={message.id} message={message} onReply={onReply} />
        ))}
      </div>
    </section>
  )
}
