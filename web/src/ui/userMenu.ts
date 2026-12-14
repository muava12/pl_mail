// The avatar's menu, entry for entry from the reference (#145).
//
// ── Where this list comes from ─────────────────────────────────────────────
// It is not invented. The reference's menu is `#user-menu` in
// templates/_partials/_topbar.html.twig (lines 700-855), and the words are the
// `header.user_menu.*`, `sync_now.label` and `whats_new.*` keys of
// translations/messages.en.yaml. `userMenu.test.mjs` reads both files and fails
// when this list drops an entry, adds one, reorders one, renames one, loses its
// icon, or sends it somewhere the reference does not.
//
// ── Two conditions the reference has, kept ─────────────────────────────────
// - **Admin** is inside `{% if is_granted('ROLE_ADMIN') %}`. The Go server has
//   one person and no roles: whoever signs in owns the server, so the entry is
//   always drawn. The other five roles the reference knows have no counterpart
//   here.
// - **The last block** (Sync now, What's new, Send feedback, the Android app and
//   the version line) is inside `class="sm:hidden"` in the reference: the bar
//   above `sm` already carries Sync now and the help menu, so the menu repeats
//   them only on a phone. The same class name hides the same block here.
//
// ── Four entries the Go server cannot serve yet ────────────────────────────
// Run setup again, Sync now, Send feedback and the version line belong to
// screens and endpoints this server does not have (onboarding, a sync runner,
// the feedback dialog, a version string). They are drawn, disabled and named,
// rather than dropped or given a link that leads nowhere: `available: false` is
// the same promise `settings/sections.ts` makes with its coming-soon pages.

/** Which glyph a row draws. The names are `Icons`' own, in ui/icons.tsx. */
export type UserMenuIcon =
  | 'user'
  | 'settings'
  | 'admin'
  | 'wand'
  | 'sign-out'
  | 'sync'
  | 'star'
  | 'comment'
  | 'android'

export type UserMenuEntry = {
  /** The reference's own element id, for the three rows whose markup has one. */
  id?: string
  /** The reference's translation key, and its English words. */
  labelKey: string
  label: string
  /** The Font Awesome class the reference sets on the row's `<i>`. */
  iconClass: string
  icon: UserMenuIcon
  /** The reference's destination, verbatim: a Symfony route name, or an address. */
  reference: string
  /** This app's destination, when the Go server has a screen behind the entry. */
  to?: string
  /** An address outside this app. */
  href?: string
  /** What the row does instead of navigating. */
  action?: 'sign-out'
  /** Rendered only below `sm` in the reference (`class="sm:hidden"`). */
  phoneOnly?: boolean
  /** false when the Go server has no screen, endpoint or string behind the row. */
  available: boolean
  /** The line in templates/_partials/_topbar.html.twig the entry was read from. */
  phpLine: number
}

/** The reference's phone address for its Android app (topbar line 842). */
export const ANDROID_APP_URL = 'https://play.google.com/store/apps/details?id=de.pluetzner.plmail'

export const USER_MENU_ENTRIES: readonly UserMenuEntry[] = [
  {
    id: 'user-menu-profile',
    labelKey: 'header.user_menu.profile',
    label: 'Profile',
    iconClass: 'fa-solid fa-user',
    icon: 'user',
    // The reference's `path('app_settings_page', { page: 'profile' })`.
    reference: 'app_settings_page',
    to: '/settings/profile',
    available: true,
    phpLine: 711,
  },
  {
    id: 'user-menu-settings',
    labelKey: 'header.user_menu.settings',
    label: 'Settings',
    iconClass: 'fa-solid fa-gear',
    icon: 'settings',
    // `path('app_settings_index')`, or the health page while the account dot is
    // lit. The Go server reports no account health, so the dot never is.
    reference: 'app_settings_index',
    to: '/settings',
    available: true,
    phpLine: 725,
  },
  {
    id: 'user-menu-admin',
    labelKey: 'header.user_menu.admin',
    label: 'Admin',
    iconClass: 'fa-solid fa-gauge-high',
    icon: 'admin',
    // `path('app_admin_dashboard')`, or its logs tab when the avatar's outline
    // says something was logged.
    reference: 'app_admin_dashboard',
    to: '/admin',
    available: true,
    phpLine: 743,
  },
  {
    id: 'user-menu-rerun-setup',
    labelKey: 'header.user_menu.rerun_setup',
    label: 'Run setup again',
    iconClass: 'fa-solid fa-wand-magic-sparkles',
    icon: 'wand',
    // A button in the reference: it opens onboarding in the shared modal.
    reference: 'app_onboarding_start',
    available: false,
    phpLine: 761,
  },
  {
    labelKey: 'header.user_menu.sign_out',
    label: 'Sign out',
    iconClass: 'fa-solid fa-right-from-bracket',
    icon: 'sign-out',
    // A POST form in the reference, because logout checks a CSRF token.
    reference: 'app_logout',
    action: 'sign-out',
    available: true,
    phpLine: 786,
  },
  {
    labelKey: 'sync_now.label',
    label: 'Sync now',
    iconClass: 'fa-solid fa-rotate',
    icon: 'sync',
    reference: 'app_mail_sync_run',
    phoneOnly: true,
    available: false,
    phpLine: 799,
  },
  {
    labelKey: 'whats_new.title',
    label: "What's new",
    iconClass: 'fa-regular fa-star',
    icon: 'star',
    reference: 'app_whats_new',
    to: '/settings/whats-new',
    phoneOnly: true,
    available: true,
    phpLine: 816,
  },
  {
    labelKey: 'whats_new.feedback.title',
    label: 'Send feedback',
    iconClass: 'fa-regular fa-comment',
    icon: 'comment',
    // `path('app_whats_new', { pane: 'feedback' })`: the same dialog, one pane on.
    reference: 'app_whats_new',
    phoneOnly: true,
    available: false,
    phpLine: 831,
  },
  {
    labelKey: 'whats_new.menu.android',
    label: 'plMail for Android',
    iconClass: 'fa-brands fa-android',
    icon: 'android',
    reference: ANDROID_APP_URL,
    href: ANDROID_APP_URL,
    phoneOnly: true,
    available: true,
    phpLine: 842,
  },
]

/**
 * The line under the phone block (topbar line 849): `whats_new.menu.version`,
 * the reference's `plMail %version%`. It is a sentence, not an entry, so it sits
 * beside the list rather than in it. No version reaches this page — the shell is
 * handed no build string — so the words carry the product name and no number.
 */
export const USER_MENU_VERSION_KEY = 'whats_new.menu.version'
export const USER_MENU_VERSION_LINE = 'plMail'
export const USER_MENU_VERSION_PHP_LINE = 849
