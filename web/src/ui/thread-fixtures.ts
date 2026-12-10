import type { ThreadMessage } from './ThreadView'

// Demo thread for the scaffold. Same shape the API will return once Email/get is
// wired; the quoted history is what the server-side collapser wraps.
export const threadFixture: { subject: string; messages: ThreadMessage[] } = {
  subject: 'Bookshelf dimensions',
  messages: [
    {
      id: 'm1',
      from: 'Priya Raman',
      fromAddress: 'priya@example.test',
      to: 'me',
      receivedAt: '10:46 am',
      color: '#8a7f3f',
      initials: 'P',
      bodyHtml:
        '<p>The alcove is 182cm from skirt, 34cm deep. Do you have a shelf that fits?</p>',
    },
    {
      id: 'm2',
      from: 'me',
      fromAddress: 'me@plmail.test',
      to: 'Priya Raman',
      receivedAt: '11:02 am',
      color: '#7d6b4f',
      initials: 'E',
      bodyHtml: '<p>Yes, the 180cm oak one fits with 2cm to spare.</p>',
      quoteHtml:
        '<p>The alcove is 182cm from skirt, 34cm deep. Do you have a shelf that fits?</p>',
    },
  ],
}
