/**
 * Settings → AI (#38): what the screen can say about a language model, kept out
 * of the component so the words and the disabled states can be tested without a
 * browser.
 *
 * Two switches per feature and they are not peers. The server's (an operator's)
 * is a ceiling: it names the endpoint, names the models and says which features
 * this box may be used for at all. The person's is a floor underneath it. The
 * screen draws both, and it must never let the second read as the first: "on for
 * you" over a server whose switch is off is the lie this file exists to prevent.
 *
 * NOTHING HERE PRINTS A TOKEN. The endpoint's token goes in write-only, and
 * `hasKey` is the only thing that comes back out.
 */

export type AiFeatureName = 'search' | 'summary'

/**
 * Which wire format the endpoint speaks (#138).
 *
 * Two, and they are two spellings of the same three requests rather than two
 * vendors: an Ollama's own API is at the root of its port, and everything else —
 * llama.cpp, vLLM, LM Studio, LiteLLM, a hosted provider, Ollama itself under
 * /v1 — answers the shape OpenAI published. The choice is stored with the
 * address, because the same host can speak one at its root and the other under
 * /v1.
 */
export type AiProvider = 'openai' | 'ollama'

export type AiConfig = {
  enabled: boolean
  provider: AiProvider
  /** Every dialect the server speaks. Absent from an older server, hence the fallback. */
  providers?: { value: AiProvider; label: string }[]
  baseUrl: string
  hasKey: boolean
  chatModel: string
  embeddingModel: string
  searchEnabled: boolean
  summaryEnabled: boolean
  minSimilarity: number
  queryInstruction: string
  /** The fields still to fill in: 'baseUrl', 'chatModel', 'embeddingModel'. */
  missing: string[]
}

export type AiFeature = {
  feature: AiFeatureName
  label: string
  /** The server may run this feature at all. */
  server: boolean
  /** The person has not switched it off. */
  personal: boolean
  usable: boolean
  problem?: 'off' | 'not_configured' | 'personal_off' | 'query_too_short'
  sentence?: string
}

export type AiScreen = {
  config: AiConfig
  features: AiFeature[]
  /** Whether this person may change the endpoint. */
  operator: boolean
}

export type AiSummary = {
  summary: string
  partial: boolean
  omitted: number
  fingerprint: string
}

export type AiSearchHit = {
  messageId: number
  subject: string
  from: string
  date: string
  score: number
  match: 'semantic'
}

export type AiSearchResult = {
  skipped?: string
  sentence?: string
  hits: AiSearchHit[]
}

/** The endpoint form. The token is write-only, so it always starts empty. */
export type AiForm = {
  enabled: boolean
  provider: AiProvider
  baseUrl: string
  apiKey: string
  chatModel: string
  embeddingModel: string
  searchEnabled: boolean
  summaryEnabled: boolean
  queryInstruction: string
}

/** The mask a stored token shows, in place of a value no route can read back. */
export const SECRET_MASK = '••••••••'

export const DEFAULT_FORM: AiForm = {
  enabled: false,
  provider: 'openai',
  baseUrl: '',
  apiKey: '',
  chatModel: '',
  embeddingModel: '',
  searchEnabled: false,
  summaryEnabled: false,
  queryInstruction: '',
}

/** What the form starts from: the stored row, and an empty token field. */
export function formOf(config: AiConfig): AiForm {
  return {
    enabled: config.enabled,
    provider: config.provider ?? 'openai',
    baseUrl: config.baseUrl,
    apiKey: '',
    chatModel: config.chatModel,
    embeddingModel: config.embeddingModel,
    searchEnabled: config.searchEnabled,
    summaryEnabled: config.summaryEnabled,
    queryInstruction: config.queryInstruction,
  }
}

/** The two dialects, in the order the screen offers them, with what each expects of the address. */
export const PROVIDER_CHOICES: { value: AiProvider; label: string; address: string }[] = [
  {
    value: 'openai',
    label: 'OpenAI-compatible (/chat/completions)',
    address: 'The address with its version segment, usually ending in /v1',
  },
  {
    value: 'ollama',
    label: "Ollama (its own API)",
    address: 'The root of the Ollama port, with no /v1 on the end',
  },
]

/**
 * The dialects the select offers.
 *
 * The server's own list where it sent one, because a screen with its own copy
 * would offer a dialect a release behind it, or one nothing implements. The
 * fallback is what an older server answered, and it is the two this screen was
 * built with.
 */
export function providersOf(config: AiConfig): { value: AiProvider; label: string }[] {
  const sent = config.providers
  if (sent && sent.length > 0) return sent
  return PROVIDER_CHOICES.map(({ value, label }) => ({ value, label }))
}

/** What the address field is called for this dialect, and the example in it. */
export function addressField(provider: AiProvider): { label: string; placeholder: string } {
  if (provider === 'ollama') {
    return {
      label: 'Base URL (the root of the port, with no /v1)',
      placeholder: 'http://192.168.1.9:11434',
    }
  }
  return {
    label: 'Base URL (with its version segment, usually ending in /v1)',
    placeholder: 'http://192.168.1.9:11434/v1',
  }
}

/** The configured address cannot be anything but http(s): a bare host:port is not dialled. */
export function addressIsUseable(baseUrl: string): boolean {
  const value = baseUrl.trim().toLowerCase()
  return value.startsWith('http://') || value.startsWith('https://')
}

/**
 * Save needs an address and nothing else.
 *
 * Deliberately not "an address and both models": a half-filled configuration is
 * saved and then reported by `missingWords`, which names the field to fill in.
 * A save button that refuses until every field is right makes an operator guess
 * which one the server wanted.
 */
export function saveIsReady(form: AiForm): boolean {
  return addressIsUseable(form.baseUrl)
}

/** The fields still missing, in the words a person acts on. */
const FIELD_WORDS: Record<string, string> = {
  baseUrl: 'the endpoint address',
  chatModel: 'a chat model, for summaries',
  embeddingModel: 'an embedding model, for search by meaning',
}

export function missingWords(missing: string[]): string[] {
  return missing.map((field) => FIELD_WORDS[field] ?? field)
}

/** One feature of the screen, or nothing when the server did not send it. */
export function featureOf(screen: AiScreen, name: AiFeatureName): AiFeature | null {
  return screen.features.find((entry) => entry.feature === name) ?? null
}

/**
 * Why the feature will do nothing, or null when it will work.
 *
 * A feature with no answer is reported as unusable rather than as fine: a screen
 * that drew a working switch for a row it never received would be promising a
 * call that answers 409.
 */
export function whyUnusable(feature: AiFeature | null): string | null {
  if (!feature) return 'The server did not report this feature, so nothing here can be used.'
  if (feature.usable) return null
  return feature.sentence ?? 'This feature is not available.'
}

/**
 * Whether the person's own switch can be pressed.
 *
 * It cannot while the server has the feature off or half set up: a switch that
 * saves a preference nothing can act on is worse than a disabled one beside the
 * reason. The person's own "off" is always theirs to undo, so `personal_off`
 * still leaves the switch live.
 */
export function switchDisabled(feature: AiFeature | null): boolean {
  if (!feature) return true
  return feature.problem === 'off' || feature.problem === 'not_configured'
}

/** The line under the person's switch: whose answer is holding the door shut. */
export function switchNote(feature: AiFeature | null): string {
  if (!feature) return 'This feature is not available.'
  if (feature.usable) return 'On, and set up. It runs only when you ask for it.'
  if (feature.problem === 'personal_off') return 'Off for you. The server offers it; this is your own switch.'
  if (feature.problem === 'not_configured') {
    return 'On, but this server has not finished setting it up. The endpoint or the model is missing.'
  }
  return 'Off for this server, so nothing here reaches a model.'
}

/** The request body for the person's two switches. */
export function prefsBody(search: boolean, summary: boolean): { search: boolean; summary: boolean } {
  return { search, summary }
}

/**
 * What a partial summary has to say about itself.
 *
 * A summary is read INSTEAD of the conversation, so one that hides its own cut
 * is worse than none: the reader cannot check it against the messages they did
 * not read. The count is named rather than "some", because two dropped messages
 * and forty are different documents.
 */
export function summaryNote(result: AiSummary): string | null {
  if (!result.partial) return null
  if (result.omitted > 0) {
    return `This summary leaves out ${result.omitted} ${
      result.omitted === 1 ? 'message' : 'messages'
    } from the middle of the conversation. Open the thread for those.`
  }
  return 'One message was too long to send whole, so its end was not summarised. Open the thread for the rest.'
}

/**
 * What the search page prints under the box when the semantic pass did not run.
 *
 * Null means the pass ran. The sentence comes from the server, so the screen and
 * the route cannot disagree about why nothing came back.
 */
export function searchNotice(result: AiSearchResult): string | null {
  if (!result.skipped) return null
  return result.sentence ?? 'Search by meaning did not run.'
}

/** How many semantic matches came back, for the label above them. */
export function semanticLabel(result: AiSearchResult): string {
  const count = result.hits.length
  if (count === 0) return 'No matches by meaning.'
  return `${count} ${count === 1 ? 'match' : 'matches'} by meaning, after the exact matches.`
}
