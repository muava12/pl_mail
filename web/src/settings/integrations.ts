/**
 * Settings → Integrations (#94): what the screen can say about one provider, kept
 * out of the component so the words and the disabled state can be tested without a
 * browser.
 *
 * Three states, and the screen must not blur them. Not configured is the honest
 * one: the server names the fields still to fill in and the button stays disabled
 * with a reason beside it, instead of a Connect that fails at Google with a blank
 * client_id. Configured means the credentials are stored and the redirect URI is
 * ready to paste. Connected means an account is linked, and the screen says which.
 */

export type IntegrationLink = { account: string; connectedAt: string }

export type IntegrationProvider = {
  provider: string
  label: string
  consoleUrl: string
  clientId: string
  hasClientSecret: boolean
  configured: boolean
  /** The fields still to fill in: 'clientId', 'clientSecret'. */
  missing: string[]
  /** The address to register in the provider's console, exactly as the flow sends it. */
  redirectUri: string
  linked: IntegrationLink | null
}

/** The mask the secret field shows, in place of a value no route can read back. */
export const SECRET_MASK = '••••••••'

/** What the form starts from: a stored secret is masked, never printed. */
export type IntegrationForm = { clientId: string; clientSecret: string }

export function formOf(provider: IntegrationProvider): IntegrationForm {
  return { clientId: provider.clientId, clientSecret: '' }
}

/** The names of the missing fields, in the words a person reads. */
const FIELD_WORDS: Record<string, string> = {
  clientId: 'client ID',
  clientSecret: 'client secret',
}

/**
 * whyConnectIsBlocked is the reason beside the disabled Connect button, or null
 * when it can be pressed. One function: the disabled state and its sentence can
 * never disagree.
 */
export function whyConnectIsBlocked(provider: IntegrationProvider): string | null {
  if (provider.configured) return null
  const words = provider.missing.map((field) => FIELD_WORDS[field] ?? field)
  if (words.length === 0) {
    return `${provider.label} is not set up yet on this server.`
  }
  return `Save the ${joinWords(words)} first.`
}

/** saveIsReady reports whether the Save button has anything to send. */
export function saveIsReady(form: IntegrationForm): boolean {
  return form.clientId.trim() !== ''
}

/** joinWords is "a", "a and b", "a, b and c": the sentence, not a comma list. */
export function joinWords(words: string[]): string {
  const [first, ...rest] = words
  if (first === undefined) return ''
  if (rest.length === 0) return first
  const last = rest[rest.length - 1] ?? ''
  return `${[first, ...rest.slice(0, -1)].join(', ')} and ${last}`
}

/**
 * linkedLine is what the screen says once an account is connected, and '' when
 * none is. The date is the server's, in the reader's own locale.
 */
export function linkedLine(provider: IntegrationProvider): string {
  if (!provider.linked) return ''
  const when = new Date(provider.linked.connectedAt)
  if (Number.isNaN(when.getTime())) {
    return `Connected as ${provider.linked.account}.`
  }
  return `Connected as ${provider.linked.account}, since ${when.toLocaleDateString()}.`
}

/** The labels the banner can name, so a callback from another provider still reads. */
const PROVIDER_LABELS: Record<string, string> = { google: 'Google' }

/**
 * returnBanner reads what the callback put in the address. 'linked' is the sentence
 * to confirm, 'problem' the one to show as an error, and both '' when the person
 * arrived here on their own.
 */
export function returnBanner(params: URLSearchParams): { linked: string; problem: string } {
  const provider = params.get('integration') ?? ''
  const account = params.get('linked') ?? ''
  const problem = params.get('integrationError') ?? ''
  const label = PROVIDER_LABELS[provider] ?? 'The provider'
  return {
    linked: account ? `${label} is connected as ${account}.` : '',
    problem,
  }
}
