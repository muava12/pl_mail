/*
 * Demo rows for the inbox, matching docs/screenshots/inbox.png.
 *
 * The reference screenshot is a run against its own demo data, so the senders,
 * subjects and snippets here are copied from it. What cannot be copied is the
 * date: those rows were drawn on 2 October, and a row's right-hand column says
 * "10:46 am" only while it is still today (thread_row.html.twig:967-973). So the
 * fixtures are anchored to the day the page loads, at the clock times the
 * screenshot shows, and the older rows fall back the same number of days.
 *
 * Each address is chosen so crc32(address) % 8 lands on the tone the screenshot
 * paints for that sender (SenderAvatarExtension.php:208-217) — same rule, same
 * circle. "you@example.com" is the account the reference's sidebar names.
 */
import type { MailRowData } from './MailRow'

const NOW = new Date()

/** The given clock time, that many days back from today. */
function at(daysAgo: number, hour: number, minute: number): Date {
  const date = new Date(NOW)
  date.setDate(date.getDate() - daysAgo)
  date.setHours(hour, minute, 0, 0)
  return date
}

export const INBOX_ROWS: MailRowData[] = [
  {
    id: 'thread-bookshelf',
    sender: 'Priya Raman',
    senderAddress: 'priya@studio-aare.ch',
    subject: 'Bookshelf dimensions',
    snippet: 'The alcove is 182cm from skirting to the shelf above, so a 180 shelf fits with air.',
    date: at(0, 10, 46),
    unread: true,
  },
  {
    id: 'thread-undelivered',
    sender: 'me, Mail Delivery System',
    senderAddress: 'postmaster@mail.you.example.com',
    subject: 'Re: Lieferschein 4471',
    snippet:
      'This is the mail system at plmail.example. Your message could not be delivered to one recipient.',
    date: at(0, 8, 50),
    unread: true,
  },
  {
    id: 'thread-order',
    sender: 'Kleinschmidt Werkzeug',
    senderAddress: 'auftrag@kleinschmidt-tools.de',
    subject: 'Your order has shipped',
    snippet: 'Two of three items are on their way; the last one follows on Monday.',
    labels: ['Receipts'],
    date: at(0, 8, 46),
  },
  {
    id: 'thread-booking-request',
    sender: 'Hotel Aare',
    senderAddress: 'reservation@hotel-aare.ch',
    subject: 'Your booking at Hotel Aare',
    snippet: 'Coming in after 22:00? Reply to this mail and we leave the key in the box.',
    labels: ['Travel'],
    date: at(0, 6, 46),
  },
  {
    id: 'thread-consent',
    sender: 'Hausverwaltung Brunnacker',
    senderAddress: 'verwaltung@hausverwaltung-brunnacker.ch',
    subject: 'Einverständniserklärung',
    snippet: 'Hallo, anbei die Einverständniserklärung für die Fassadenarbeiten. Bitte unterschrieben zurück.',
    date: at(0, 6, 46),
    hasAttachment: true,
  },
  {
    id: 'thread-sunday',
    sender: 'Mum',
    senderAddress: 'mum@gmx.ch',
    subject: 'Re: Sunday',
    snippet: 'Sunday works. Bring nothing, there is far too much food here already.',
    labels: ['Family'],
    date: at(0, 5, 46),
  },
  {
    id: 'thread-booking-confirmed',
    sender: 'Hotel Aare',
    senderAddress: 'reservation@hotel-aare.ch',
    subject: 'Booking confirmed — room 214',
    snippet: 'Room 214, two nights, breakfast included. Check-in from 15:00.',
    labels: ['Travel'],
    date: at(0, 2, 46),
  },
  {
    id: 'thread-invoice',
    sender: 'Steuerbüro Lang',
    senderAddress: 'office@steuerbuero-lang.swiss',
    subject: 'Rechnung 2026-0841',
    snippet: 'Anbei die Rechnung für das Quartal. Zahlbar innert 30 Tagen.',
    labels: ['Receipts'],
    date: at(1, 9, 12),
    hasAttachment: true,
  },
  {
    id: 'thread-rail',
    sender: 'SBB Kundeninfo',
    senderAddress: 'info@sbb-cff.ch',
    subject: 'Rail replacement on the Olten line',
    snippet: 'The 07:41 does not run on the next three Sundays; a bus leaves from the forecourt.',
    labels: ['Travel'],
    date: at(1, 7, 30),
  },
  {
    id: 'thread-photos',
    sender: 'Jonas Weber',
    senderAddress: 'j.weber@mailbox.org',
    subject: 'Photos from the weekend',
    snippet: 'Forty of them, and about six are worth keeping. The rest is mostly blurry lake.',
    labels: ['Family'],
    date: at(2, 18, 4),
  },
  {
    id: 'thread-oak',
    sender: 'Priya Raman, me',
    senderAddress: 'you@example.com',
    subject: 'Oak for the alcove',
    snippet: 'Take it. And yes, let Marek bring the van on Saturday morning.',
    date: at(3, 16, 40),
    count: 4,
  },
  {
    id: 'thread-hike',
    sender: 'Anja Brunner',
    senderAddress: 'anja@gmx.ch',
    subject: 'Wanderung am Samstag',
    snippet: 'Treffpunkt 9:15 beim Bahnhof, ich bringe Kaffee und Gipfeli mit.',
    labels: ['Family'],
    date: at(5, 20, 15),
  },
  {
    id: 'thread-vote',
    sender: 'Gemeinde Murgenthal',
    senderAddress: 'gemeinde@murgenthal.ch',
    subject: 'Abstimmung vom 29. November',
    snippet: 'Die Unterlagen zur Abstimmung liegen ab Montag im Gemeindehaus auf.',
    date: at(6, 11, 2),
  },
]
