import { useId, type ReactElement } from 'react'

// The product's logo, drawn as the PHP app draws it: one glyph on the mark's 48
// grid, painted per part, and — for a tile — the same glyph on its ground
// (templates/branding/logo.svg.twig, templates/branding/icon.svg.twig).
//
// Geometry is copied from templates/branding/motif/<motif>.svg.twig, which is
// the only place the marks are drawn: every renderer of them (top bar, settings
// tiles, favicon) goes through those ten files, so the port goes through these
// ten functions. The paths are byte for byte the PHP ones; keep them that way.
//
// The colours below are LogoMotif::original() (src/Domain/Enum/Theme/LogoMotif.php:238-262),
// each motif in its own design. A paint is 'background' (the tile behind the
// glyph, not a part of it) plus one colour per entry in parts()
// (LogoMotif.php:114-125). A colourway would repaint the same parts from the
// same table; only the original is carried here, because that is what the port
// wears so far.
//
// A part may be absent: the snail's seal is drawn only when a second colour
// exists (LogoMotif.php:255-258), and the original has one colour, so it has no
// seal. The glyph asks for the colour and draws nothing when it is missing.

/** The ten motifs, in the order clients list them (LogoMotif.php:43-52). */
export type LogoMotif =
  | 'pl'
  | 'blue-horn'
  | 'at-horn'
  | 'love-letter'
  | 'airmail'
  | 'happy-mail'
  | 'snail-mail'
  | 'mailbox'
  | 'pl-stamp'
  | 'wax-seal'

export const LOGO_MOTIFS: LogoMotif[] = [
  'pl',
  'blue-horn',
  'at-horn',
  'love-letter',
  'airmail',
  'happy-mail',
  'snail-mail',
  'mailbox',
  'pl-stamp',
  'wax-seal',
]

/**
 * The icon an account starts on, and the one a page with nobody signed in wears
 * (LogoMotif.php:69). The seal is the pl mark pressed into red wax.
 */
export const DEFAULT_LOGO_MOTIF: LogoMotif = 'wax-seal'

/** A glyph's colours by part, plus the 'background' it sits on. */
export type Paints = Record<string, string | undefined>

/** Each motif in its own design (LogoMotif.php:238-262). */
export const MOTIF_ORIGINAL: Record<LogoMotif, Paints> = {
  // The mark's seven strokes ARE its livery, so its original is a colourway:
  // LogoStyle::DEFAULT (berry) on the mark's off-white ground (LogoMotif.php:242,
  // src/Domain/Enum/Theme/LogoStyle.php:79,142).
  pl: {
    background: '#faf9f7',
    s0: '#6d28d9', s1: '#7c3aed', s2: '#a21caf', s3: '#c026d3',
    s4: '#db2777', s5: '#e11d48', s6: '#f43f5e',
  },
  'blue-horn': { background: '#f4ecdd', horn: '#2a5bd7', throat: '#193e9c' },
  'at-horn': { background: '#2a5bd7', horn: '#f7f1e6', throat: '#cdd9f5' },
  'love-letter': { background: '#ffe4e6', paper: '#ffffff', line: '#9f1239', heart: '#f43f5e' },
  airmail: {
    background: '#e3ebf8', paper: '#ffffff', red: '#d93a2e', blue: '#2a5bd7',
    edge: '#c9d3e6', stamp: '#2a5bd7', text: '#1e3a6e',
  },
  'happy-mail': { background: '#fdeeb5', paper: '#fffaf0', line: '#45372b', cheek: '#fb7185' },
  // No seal: the original gives the envelope one colour, and a seal is what a
  // SECOND colour is for (LogoMotif.php:255-258, 323-330).
  'snail-mail': { background: '#e4f0da', body: '#4b8f3f', paper: '#fffaf0', line: '#8a5a2b' },
  mailbox: { background: '#e6eefb', box: '#2a5bd7', paper: '#ffffff', flag: '#e0452f', post: '#2b2620' },
  'pl-stamp': {
    background: '#f5eaf6', stamp: '#a21caf', frame: '#d18ed7',
    mark0: '#ffffff', mark1: '#ffffff', mark2: '#ffffff', mark3: '#ffffff',
    mark4: '#ffffff', mark5: '#ffffff', mark6: '#ffffff',
  },
  'wax-seal': { background: '#f3eadb', wax: '#b3261e', ring: '#8c1d18', mark: '#fde2d8' },
}

// templates/branding/motif/pl.svg.twig
function pl(p: Paints, sid: string) {
  return (
    <>
      <g transform="translate(-4.5 -0.5)" fill="none" strokeLinecap="round" strokeLinejoin="round" strokeWidth="5.5"><line x1="13" y1="11" x2="13" y2="42" stroke={p.s0}/><path d="M13 11 Q13 7 17 7 L23 7 Q29 7 29 13" stroke={p.s1}/><line x1="29" y1="13" x2="29" y2="22" stroke={p.s2}/><path d="M29 22 Q29 26 23 26 L17 26 Q13 26 13 22" stroke={p.s3}/><line x1="37" y1="7" x2="37" y2="26" stroke={p.s4}/><line x1="37" y1="26" x2="37" y2="37" stroke={p.s5}/><path d="M37 37 Q37 42 42 42 L44 42" stroke={p.s6}/></g>
    </>
  )
}

// templates/branding/motif/blue-horn.svg.twig
function blueHorn(p: Paints, sid: string) {
  return (
    <>
      <g transform="translate(0.5 -2.6)"><g stroke={p.horn} fill="none" strokeWidth="5.5" strokeLinecap="round" strokeLinejoin="round"><circle cx="17.5" cy="25" r="11"/><path d="M7.5 36 H17.5 C22.5 36 25.2 34.3 27.8 31.5"/></g><path d="M8.40 33.25 L8.28 33.24 L8.16 33.22 L8.04 33.20 L7.91 33.17 L7.79 33.15 L7.67 33.12 L7.55 33.08 L7.43 33.05 L7.31 33.02 L7.19 32.98 L7.06 32.94 L6.94 32.90 L6.82 32.86 L6.70 32.81 L6.58 32.77 L6.46 32.72 L6.34 32.68 L6.21 32.63 L6.09 32.58 L5.97 32.53 L5.85 32.48 L5.73 32.43 L5.61 32.38 L5.49 32.32 L5.36 32.27 L5.24 32.21 L5.12 32.16 L5.00 32.10 L5.00 39.90 L5.12 39.84 L5.24 39.79 L5.36 39.73 L5.49 39.68 L5.61 39.62 L5.73 39.57 L5.85 39.52 L5.97 39.47 L6.09 39.42 L6.21 39.37 L6.34 39.32 L6.46 39.28 L6.58 39.23 L6.70 39.19 L6.82 39.14 L6.94 39.10 L7.06 39.06 L7.19 39.02 L7.31 38.98 L7.43 38.95 L7.55 38.92 L7.67 38.88 L7.79 38.85 L7.91 38.83 L8.04 38.80 L8.16 38.78 L8.28 38.76 L8.40 38.75 Z" fill={p.horn}/><ellipse cx="5.00" cy="36.00" rx="1.3" ry="4.40" transform="rotate(180 5.00 36.00)" fill={p.horn}/><path d="M29.14 34.04 L29.54 33.65 L29.95 33.25 L30.36 32.86 L30.77 32.48 L31.19 32.10 L31.62 31.73 L32.06 31.38 L32.51 31.03 L32.97 30.69 L33.45 30.37 L33.94 30.06 L34.44 29.76 L34.95 29.48 L35.48 29.21 L36.03 28.96 L36.59 28.72 L37.17 28.51 L37.77 28.31 L38.39 28.13 L39.03 27.97 L39.68 27.82 L40.36 27.70 L41.06 27.60 L41.78 27.52 L42.52 27.47 L43.28 27.43 L44.07 27.42 L44.88 27.43 L31.87 14.42 L31.88 15.23 L31.87 16.02 L31.83 16.78 L31.78 17.52 L31.70 18.24 L31.60 18.94 L31.48 19.62 L31.33 20.27 L31.17 20.91 L30.99 21.53 L30.79 22.13 L30.58 22.71 L30.34 23.27 L30.09 23.82 L29.82 24.35 L29.54 24.86 L29.24 25.36 L28.93 25.85 L28.61 26.33 L28.27 26.79 L27.92 27.24 L27.57 27.68 L27.20 28.11 L26.82 28.53 L26.44 28.94 L26.05 29.35 L25.65 29.76 L25.26 30.16 Z" fill={p.horn}/><ellipse cx="38.37" cy="20.93" rx="2.6" ry="9.70" transform="rotate(-45 38.37 20.93)" fill={p.horn}/><ellipse cx="38.37" cy="20.93" rx="1.70" ry="8.30" transform="rotate(-45 38.37 20.93)" fill={p.throat}/></g>
    </>
  )
}

// templates/branding/motif/at-horn.svg.twig
function atHorn(p: Paints, sid: string) {
  return (
    <>
      <g stroke={p.horn} fill="none" strokeWidth="5.5" strokeLinecap="round" strokeLinejoin="round"><circle cx="21.5" cy="21.5" r="5.4"/><path d="M26.9 16.1 V24.4 C26.9 27.6 28.6 29.2 31 29.2 C33.8 29.2 35.5 26.8 35.5 21.5 A14 14 0 1 0 21.5 35.5 H25"/></g>
      <path d="M23.50 38.25 L24.11 38.25 L24.73 38.26 L25.34 38.26 L25.96 38.28 L26.57 38.31 L27.19 38.34 L27.80 38.38 L28.41 38.44 L29.03 38.50 L29.64 38.58 L30.26 38.68 L30.87 38.79 L31.49 38.91 L32.10 39.05 L32.71 39.21 L33.33 39.38 L33.94 39.58 L34.56 39.79 L35.17 40.02 L35.79 40.27 L36.40 40.55 L37.01 40.84 L37.63 41.16 L38.24 41.50 L38.86 41.86 L39.47 42.25 L40.09 42.66 L40.70 43.10 L40.70 27.90 L40.09 28.34 L39.47 28.75 L38.86 29.14 L38.24 29.50 L37.63 29.84 L37.01 30.16 L36.40 30.45 L35.79 30.73 L35.17 30.98 L34.56 31.21 L33.94 31.42 L33.33 31.62 L32.71 31.79 L32.10 31.95 L31.49 32.09 L30.87 32.21 L30.26 32.32 L29.64 32.42 L29.03 32.50 L28.41 32.56 L27.80 32.62 L27.19 32.66 L26.57 32.69 L25.96 32.72 L25.34 32.74 L24.73 32.74 L24.11 32.75 L23.50 32.75 Z" fill={p.horn}/>
      <ellipse cx="40.70" cy="35.50" rx="2.6" ry="8.10" transform="rotate(0 40.70 35.50)" fill={p.horn}/>
      <ellipse cx="40.70" cy="35.50" rx="1.70" ry="6.70" transform="rotate(0 40.70 35.50)" fill={p.throat}/>
    </>
  )
}

// templates/branding/motif/love-letter.svg.twig
function loveLetter(p: Paints, sid: string) {
  return (
    <>
      <rect x="6" y="11" width="36" height="26" rx="4.5" fill={p.paper} stroke={p.line} strokeWidth="5.5" strokeLinejoin="round"/>
      <path d="M10.5 15.5 L24 25.5 L37.5 15.5" stroke={p.line} fill="none" strokeWidth="5.5" strokeLinecap="round" strokeLinejoin="round"/>
      <g transform="translate(24 27) scale(0.95)"><path d="M0 7.25 C-2.2 5.55 -8 1.95 -8 -2.45 C-8 -5.45 -5.9 -7.25 -3.6 -7.25 C-1.9 -7.25 -0.6 -6.25 0 -4.85 C0.6 -6.25 1.9 -7.25 3.6 -7.25 C5.9 -7.25 8 -5.45 8 -2.45 C8 1.95 2.2 5.55 0 7.25 Z" fill={p.paper} stroke={p.paper} strokeWidth="3.368" strokeLinejoin="round"/><path d="M0 7.25 C-2.2 5.55 -8 1.95 -8 -2.45 C-8 -5.45 -5.9 -7.25 -3.6 -7.25 C-1.9 -7.25 -0.6 -6.25 0 -4.85 C0.6 -6.25 1.9 -7.25 3.6 -7.25 C5.9 -7.25 8 -5.45 8 -2.45 C8 1.95 2.2 5.55 0 7.25 Z" fill={p.heart} stroke={p.heart} strokeWidth="1.263" strokeLinejoin="round"/></g>
    </>
  )
}

// templates/branding/motif/airmail.svg.twig
function airmail(p: Paints, sid: string) {
  return (
    <>
      <defs><pattern id={`stripes-${sid}`} patternUnits="userSpaceOnUse" width="9" height="9" patternTransform="rotate(45)"><rect width="9" height="9" fill={p.paper}/><rect x="0" width="3" height="9" fill={p.red}/><rect x="4.5" width="3" height="9" fill={p.blue}/></pattern></defs>
      <path d="M9 10 H39 Q43 10 43 14 V34 Q43 38 39 38 H9 Q5 38 5 34 V14 Q5 10 9 10 Z M10.5 15.5 H37.5 V32.5 H10.5 Z" fillRule="evenodd" fill={`url(#stripes-${sid})`}/>
      <path d="M10.5 15.5 H37.5 V32.5 H10.5 Z" fill={p.paper}/>
      <path d="M9 10 H39 Q43 10 43 14 V34 Q43 38 39 38 H9 Q5 38 5 34 V14 Q5 10 9 10 Z" fill="none" stroke={p.edge} strokeWidth="1.6" strokeLinejoin="round"/>
      <rect x="29.5" y="18.5" width="5.5" height="6.5" rx="0.8" fill={p.stamp}/>
      <g stroke={p.text} fill="none" strokeWidth="2.6" strokeLinecap="round"><path d="M14.5 24.5 H23.5"/><path d="M14.5 28.6 H20.5"/></g>
    </>
  )
}

// templates/branding/motif/happy-mail.svg.twig
function happyMail(p: Paints, sid: string) {
  return (
    <>
      <rect x="6" y="11" width="36" height="26" rx="4.5" fill={p.paper} stroke={p.line} strokeWidth="5.5" strokeLinejoin="round"/>
      <path d="M10.5 15.5 L24 24 L37.5 15.5" stroke={p.line} fill="none" strokeWidth="5.5" strokeLinecap="round" strokeLinejoin="round"/>
      <ellipse cx="13.4" cy="30.4" rx="2.7" ry="1.9" fill={p.cheek}/>
      <ellipse cx="34.6" cy="30.4" rx="2.7" ry="1.9" fill={p.cheek}/>
      <g stroke={p.line} fill="none" strokeLinecap="round"><path d="M17.4 27.6 L17.41 27.6" strokeWidth="4.6"/><path d="M30.6 27.6 L30.61 27.6" strokeWidth="4.6"/><path d="M20.8 29.8 Q24 33.2 27.2 29.8" strokeWidth="3"/></g>
    </>
  )
}

// templates/branding/motif/snail-mail.svg.twig
function snailMail(p: Paints, sid: string) {
  return (
    <>
      <path d="M5.5 39 H31 Q38.5 39 38.5 31.5 V27.5" stroke={p.body} fill="none" strokeWidth="5.5" strokeLinecap="round" strokeLinejoin="round"/>
      <g stroke={p.body} fill="none" strokeWidth="3" strokeLinecap="round"><path d="M37.2 27.2 L34.2 18.4"/><path d="M39.8 27.2 L43.2 19.2"/></g>
      <circle cx="34" cy="17.6" r="2.6" fill={p.body}/>
      <circle cx="43.4" cy="18.4" r="2.6" fill={p.body}/>
      <g transform="rotate(-7 19.5 26)"><rect x="7" y="16.5" width="25" height="19" rx="3.5" fill={p.paper} stroke={p.line} strokeWidth="5.5" strokeLinejoin="round"/><path d="M10.5 20 L19.5 27 L28.5 20" stroke={p.line} fill="none" strokeWidth="5.5" strokeLinecap="round" strokeLinejoin="round"/>{p.seal ? (<><circle cx="19.5" cy="27.4" r="3.6" fill={p.paper}/><circle cx="19.5" cy="27.4" r="2.7" fill={p.seal}/></>) : null}</g>
    </>
  )
}

// templates/branding/motif/mailbox.svg.twig
function mailbox(p: Paints, sid: string) {
  return (
    <>
      <path d="M22 36 V43.5" stroke={p.post} fill="none" strokeWidth="5.5" strokeLinecap="round" strokeLinejoin="round"/>
      <path d="M8 36 V20.5 Q8 12.5 16 12.5 H32 Q40 12.5 40 20.5 V36 Z" fill={p.paper} stroke={p.box} strokeWidth="5.5" strokeLinejoin="round"/>
      <path d="M14.5 13.5 V35" stroke={p.box} fill="none" strokeWidth="3" strokeLinecap="round"/>
      <path d="M31.5 29.5 V7" stroke={p.flag} fill="none" strokeWidth="3.4" strokeLinecap="round"/>
      <rect x="31.5" y="4.6" width="11.5" height="8" rx="1.6" fill={p.flag}/>
    </>
  )
}

// templates/branding/motif/pl-stamp.svg.twig
function plStamp(p: Paints, sid: string) {
  return (
    <>
      <path d="M9.1 5 L9.15 5 A2.1 2.1 0 0 0 13.35 5 L13.4 5 A2.1 2.1 0 0 0 17.6 5 L17.65 5 A2.1 2.1 0 0 0 21.85 5 L21.9 5 A2.1 2.1 0 0 0 26.1 5 L26.15 5 A2.1 2.1 0 0 0 30.35 5 L30.4 5 A2.1 2.1 0 0 0 34.6 5 L34.65 5 A2.1 2.1 0 0 0 38.85 5 L38.9 5 A2.1 2.1 0 0 0 41 7.1 L41 7.122 A2.1 2.1 0 0 0 41 11.322 L41 11.344 A2.1 2.1 0 0 0 41 15.544 L41 15.567 A2.1 2.1 0 0 0 41 19.767 L41 19.789 A2.1 2.1 0 0 0 41 23.989 L41 24.011 A2.1 2.1 0 0 0 41 28.211 L41 28.233 A2.1 2.1 0 0 0 41 32.433 L41 32.456 A2.1 2.1 0 0 0 41 36.656 L41 36.678 A2.1 2.1 0 0 0 41 40.878 L41 40.9 A2.1 2.1 0 0 0 38.9 43 L38.85 43 A2.1 2.1 0 0 0 34.65 43 L34.6 43 A2.1 2.1 0 0 0 30.4 43 L30.35 43 A2.1 2.1 0 0 0 26.15 43 L26.1 43 A2.1 2.1 0 0 0 21.9 43 L21.85 43 A2.1 2.1 0 0 0 17.65 43 L17.6 43 A2.1 2.1 0 0 0 13.4 43 L13.35 43 A2.1 2.1 0 0 0 9.15 43 L9.1 43 A2.1 2.1 0 0 0 7 40.9 L7 40.878 A2.1 2.1 0 0 0 7 36.678 L7 36.656 A2.1 2.1 0 0 0 7 32.456 L7 32.433 A2.1 2.1 0 0 0 7 28.233 L7 28.211 A2.1 2.1 0 0 0 7 24.011 L7 23.989 A2.1 2.1 0 0 0 7 19.789 L7 19.767 A2.1 2.1 0 0 0 7 15.567 L7 15.544 A2.1 2.1 0 0 0 7 11.344 L7 11.322 A2.1 2.1 0 0 0 7 7.122 L7 7.1 A2.1 2.1 0 0 0 9.1 5 Z" fill={p.stamp}/>
      <rect x="11.5" y="9.5" width="25" height="29" rx="1.5" fill="none" stroke={p.frame} strokeWidth="1.4"/>
      <g transform="translate(24 24) scale(0.56) translate(-24 -24)"><g transform="translate(-4.5 -0.5)" fill="none" strokeLinecap="round" strokeLinejoin="round" strokeWidth="6.6"><line x1="13" y1="11" x2="13" y2="42" stroke={p.mark0}/><path d="M13 11 Q13 7 17 7 L23 7 Q29 7 29 13" stroke={p.mark1}/><line x1="29" y1="13" x2="29" y2="22" stroke={p.mark2}/><path d="M29 22 Q29 26 23 26 L17 26 Q13 26 13 22" stroke={p.mark3}/><line x1="37" y1="7" x2="37" y2="26" stroke={p.mark4}/><line x1="37" y1="26" x2="37" y2="37" stroke={p.mark5}/><path d="M37 37 Q37 42 42 42 L44 42" stroke={p.mark6}/></g></g>
    </>
  )
}

// templates/branding/motif/wax-seal.svg.twig
function waxSeal(p: Paints, sid: string) {
  return (
    <>
      <path d="M24.00 4.80 Q29.80 2.36 33.60 7.37 Q39.84 8.16 40.63 14.40 Q45.64 18.20 43.20 24.00 Q45.64 29.80 40.63 33.60 Q39.84 39.84 33.60 40.63 Q29.80 45.64 24.00 43.20 Q18.20 45.64 14.40 40.63 Q8.16 39.84 7.37 33.60 Q2.36 29.80 4.80 24.00 Q2.36 18.20 7.37 14.40 Q8.16 8.16 14.40 7.37 Q18.20 2.36 24.00 4.80 Z" fill={p.wax} stroke={p.wax} strokeWidth="1.5" strokeLinejoin="round"/>
      <circle cx="24" cy="24" r="15" fill="none" stroke={p.ring} strokeWidth="1.8"/>
      <g transform="translate(24 24) scale(0.56) translate(-24 -24)"><g transform="translate(-4.5 -0.5)" fill="none" strokeLinecap="round" strokeLinejoin="round" strokeWidth="6.6"><line x1="13" y1="11" x2="13" y2="42" stroke={p.mark}/><path d="M13 11 Q13 7 17 7 L23 7 Q29 7 29 13" stroke={p.mark}/><line x1="29" y1="13" x2="29" y2="22" stroke={p.mark}/><path d="M29 22 Q29 26 23 26 L17 26 Q13 26 13 22" stroke={p.mark}/><line x1="37" y1="7" x2="37" y2="26" stroke={p.mark}/><line x1="37" y1="26" x2="37" y2="37" stroke={p.mark}/><path d="M37 37 Q37 42 42 42 L44 42" stroke={p.mark}/></g></g>
    </>
  )
}

const GLYPHS: Record<LogoMotif, (p: Paints, sid: string) => ReactElement> = {
  'pl': pl,
  'blue-horn': blueHorn,
  'at-horn': atHorn,
  'love-letter': loveLetter,
  'airmail': airmail,
  'happy-mail': happyMail,
  'snail-mail': snailMail,
  'mailbox': mailbox,
  'pl-stamp': plStamp,
  'wax-seal': waxSeal,
}

type GlyphProps = { motif: LogoMotif; paints?: Paints; size?: number; className?: string }

/**
 * The glyph alone, standing on the app's chrome instead of on its tile
 * (templates/branding/logo.svg.twig): the pl mark's 48 grid, no ground.
 */
export function MotifGlyph({ motif, paints, size = 36, className }: GlyphProps) {
  const sid = useId().replace(/:/g, '')
  const p = paints ?? MOTIF_ORIGINAL[motif]
  const glyph = GLYPHS[motif]
  return (
    <svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 48 48" width={size} height={size} className={className} aria-hidden="true">
      {glyph(p, sid)}
    </svg>
  )
}

/**
 * One icon tile: the glyph on its ground, clipped to the rounded square the
 * shape has on a phone's home screen (templates/branding/icon.svg.twig). The
 * numbers are Android's adaptive icon: a 108 canvas of which the middle 72 are
 * shown, the glyph's 48 grid scaled by 1.2 and centred in it
 * (25.2 = (108 - 48 * 1.2) / 2).
 */
export function LogoTile({ motif, paints, size = 72, className }: GlyphProps) {
  const sid = useId().replace(/:/g, '')
  const p = paints ?? MOTIF_ORIGINAL[motif]
  const glyph = GLYPHS[motif]
  return (
    <svg xmlns="http://www.w3.org/2000/svg" viewBox="18 18 72 72" width={size} height={size} className={className} aria-hidden="true">
      <defs>
        <clipPath id={`tile-${sid}`}>
          <rect x="18" y="18" width="72" height="72" rx="16" />
        </clipPath>
      </defs>
      <g clipPath={`url(#tile-${sid})`}>
        <rect width="108" height="108" fill={p.background ?? 'none'} />
        <g transform="translate(25.2 25.2) scale(1.2)">{glyph(p, sid)}</g>
      </g>
    </svg>
  )
}

/**
 * The seal disc: the product default icon, drawn the way public/icons/favicon.svg
 * draws it — LogoMotif::DEFAULT in its own paint on its tile, which is the red
 * wax disc with the pl mark pressed into it.
 */
export function LogoDisc({ size = 36, className }: { size?: number; className?: string }) {
  return <LogoTile motif={DEFAULT_LOGO_MOTIF} paints={MOTIF_ORIGINAL[DEFAULT_LOGO_MOTIF]} size={size} className={className} />
}
