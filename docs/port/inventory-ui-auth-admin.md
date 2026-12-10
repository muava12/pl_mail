# Slice C — plMail web UI surface, auth/security, admin, settings, themes, i18n, build/deploy
Inventory only. Ref clone: /tmp/plmail-ref @ 476bb7f (v0.5.0). All claims cite file:line. [inferred] = Go-port guess.

## 1. Frontend stack (measured)
| Fact | Evidence |
|---|---|
| No JS bundler. Browser runs an importmap of CDN packages (Stimulus 3.2.2, Turbo 8.0.23, tom-select, sortablejs, idiomorph, emoji-picker, html-to-image, pdf-lib, pako) | importmap.php:28-49 |
| Entry module loads plain side-effect files in fixed order before Stimulus bootstrap | assets/app.js:2-13 |
| Tailwind compiled in PHP (symfonycasts/tailwind-bundle), no PostCSS pipeline | composer.json:64, config/packages/symfonycasts_tailwind.yaml |
| 167 Stimulus controllers + 28 top-level JS files under assets/ (215 JS total) | find assets -name '*.js' |
| 411 twig files: 350 are `_`-prefixed partials, 61 are non-partial (layouts, forms, error pages); 125 files use `<turbo-frame>` | find templates -name '_*.twig'; grep -rl turbo-frame templates |
| Full page = one doctype extending `_layout/app.html.twig`; everything else is Turbo partial swapped into frames | templates/_layout/app.html.twig:1 |

## 2. Screen inventory (templates/, per area)
Counts = twig files under each dir (measured). Area → screen.
| Dir (twig) | Screens |
|---|---|
| settings/ (90) | 52 settings screens, hub at /settings + /settings/search; subdirs accounts, contacts, filters, integrations, labels, sharing, templates (src/Controller/Settings/*, 52 controllers; hub: src/Controller/Settings/SettingsController.php:54,140,153) |
| mail/ (45) | inbox/thread list views, message panes; mostly Turbo partials (templates/mail/_message_details.html.twig, _thread_message.html.twig) |
| admin/ (44) | admin dashboard + sub-panels: address, ai, backfills, backup, demo, insight_reports, integrations, performance, push, sender_pictures, sso, updates, user; frames `_live_frame`, `_logs_frame`, `_queue_messages`, `_db_frame`, `_reset_frame` |
| _partials/ (43) | shared cards, chrome, toasts |
| calendar/ (29) | month/week/day views, event dialogs, invites |
| onboarding/ (19) | step wizard; /onboarding, /onboarding/{step}, /skip, /finish (src/Controller/Onboarding/OnboardingController.php:37,65,83,168,188) |
| contacts/ (18), compose/ (18) | contact editor; compose window + dock partials |
| thread/ (16) | thread panes, status fragments (thread/status/) |
| tasks/ (13), branding/ (13) | tasks list; branding tiles/motifs |
| _layout/ (8), integration/ (8) | app chrome (sidebar, dock frames); integration pages |
| sharing/ (6), label/ (5), insight/ (5), account/ (5) | shared calendar/booking, labels, insight panes, account health |
| demo/ (4), whats_new/ (3), security/ (3), bundles/ (3, error pages) | demo landing, release notes, login/2fa/password-required, TwigBundle exception |
| setup/ (2) | first install + config restore (templates/setup/install.html.twig, restore.html.twig; src/Controller/Setup/*) |
| search/ (2), crypto/ (2), alias/ (2), layout/ (1), shortcuts/ (1), push_device/ (1), device_pair/ (1), api_token/ (1) | misc full pages |

## 3. Frontend behaviour (assets/)
What each area owns (controller names at assets/controllers/…):
| Behaviour | Files |
|---|---|
| Back-button layers (openLayer pushes history entries) | assets/history_layer.js:1-3 |
| Motion/animation tiers (`data-motion` on <html>, CSS-first, data-enter) | assets/motion.js:1-6, assets/styles/motion.css |
| Optimistic row removal before server answer | assets/optimistic_rows.js:1-5 |
| Cross-page selection (selection survives page swaps) | assets/mail_selection.js:1-5 |
| List scope + per-row action buttons | assets/list_view.js:1-5; assets/tab_icon_count.js:1-5 (tab badge) |
| Panes open/close/show | assets/panes.js:1-6 |
| Drag-and-drop (mail rows, DnD to folders) + sortablejs | assets/controllers/mail/dnd_controller.js:1; importmap.php:37 |
| Keyboard shortcuts | assets/controllers/ui/shortcuts_controller.js:1 (uses Turbo + selection); prefs in src/Controller/Settings/KeyboardShortcutsController.php |
| Live updates via Mercure (inbox push, status) | assets/controllers/core/mercure_controller.js:3-4, stream_status_controller.js, session_guard_controller.js |
| Web push notifications | assets/controllers/settings/web_push_controller.js:1; src/Entity/User/PushSubscription.php, src/Entity/Push/FcmConfig.php |
| Theme live switch | assets/controllers/settings/appearance_controller.js:1-4 (POSTs with stateless CSRF token) |
| Compose (dock, schedule, send-hold, undo, encryption, emoji, AI assist, templates) | assets/controllers/compose/* (15 files) |
| Crypto/keyring UI (browser-side KDF, password generator) | assets/password_kdf.js, assets/password_generator.js, assets/controllers/crypto/* |
| Settings search | assets/settings_search.js; src/Controller/Settings/SettingsController.php:153 |
| Admin panels (log viewer, queue browser, backfill, AI status) | assets/controllers/admin/* (13 files) |
| CSRF helpers for fetches (X-CSRF-Token, meta tag / data attrs) | assets/csrf.js:1 |

## 4. Auth / security
| Item | Evidence |
|---|---|
| Firewalls: main (password+OIDC), jmap (stateless, app passwords+JWT), caldav, branding+wkd (security: false, public-cacheable), dev | config/packages/security.yaml:15-60,80-86 |
| Login: LoginFormAuthenticator + OidcAuthenticator on one firewall; same token either way; UserChecker refuses suspended/removed accounts after password check | config/packages/security.yaml:80-96, src/Security/LoginFormAuthenticator.php, src/Security/UserChecker.php |
| OIDC: env OIDC_ISSUER/CLIENT_ID/CLIENT_SECRET/BUTTON_LABEL/SCOPES/AUTO_CREATE/REQUIRE_VERIFIED_EMAIL/DISPLACE… (.env:197-220) OR DB entity OidcConfig (Admin → SSO); authenticator declines when neither is set | src/Security/OidcAuthenticator.php:1-9 (comment), src/Entity/Oidc/OidcConfig.php:46, src/Controller/Admin/SsoSettingsController.php |
| 2FA TOTP via SchebTwoFactorBundle: issuer "plMail", leeway 15s, backup codes, trusted devices 30d in `trusted_device` table (DB manager, revocable); remember-me tokens also challenged | config/packages/scheb_2fa.yaml:1-45, src/Security/TwoFactor/DatabaseTrustedDeviceManager.php, TwoFactorThrottle.php; UI: templates/security/2fa_login.html.twig |
| Rate limits (8 limiters, fixed/sliding windows): two_factor_code 5/15m per user; login_user_ip 5, login_ip 25, login_user 20 (15m); login_prelogin 60/15m (KDF salt probe); keyring_unlock 5/15m; wkd_lookup 60/10m; wkd_serve 300/h; booking_attempt 6/h; client_error_report 30/h; libravatar 600/10m; demo_provision 30/h | config/packages/rate_limiter.yaml:2-60, src/Security/LoginRateLimiter.php:7 |
| Pre-login KDF stretching in browser (salt+iterations fetched before password form; also client-side password KDF) | src/Controller/Auth/PreloginController.php (rate_limiter.yaml:41-46 comment), src/Security/PasswordKdf.php, assets/password_kdf.js |
| App passwords for JMAP/CalDAV: `plmail_xxx` Bearer/Basic on jmap+caldav firewalls; owner verified, 5-min lastUsedAt TTL; revocation stops both protocols; UI in Settings | src/Security/ApiTokenAuthenticator.php:20-40,60, src/Entity/User/ApiToken.php, src/Controller/Settings/ApiTokenController.php |
| Sessions: lazy start, cookie SameSite=lax (explicitly NOT strict — OAuth callbacks are top-level cross-site, state stored in session) | config/packages/framework.yaml:1-25 |
| Remember-me: 60d, secure/auto, samesite lax, DOCTRINE token provider (row per device; signing out deletes the row — comment explains the in-flight re-login race) | config/packages/security.yaml:104-128 |
| Logout: POST + CSRF (GET logout refused as img-tag vector) | config/packages/security.yaml:152-158 |
| CSRF: stateless tokens (SameOrigin via Sec-Fetch-Site); ids: submit, authenticate, logout, compose, ajax, layout_workspaces + 15 per-object ids (compose autosave, insights, labels, …); no double-submit cookie (removed, documented) | config/packages/csrf.yaml:1-60, assets/csrf.js:1; tests/Security/StatelessCsrfOriginTest, PageTokensAreStatelessTest |
| CSP with nonces for every script | src/Security/Csp/CspNonce.php, ContentSecurityPolicyListener.php; assets/app.js:11-30 (why CSS is <link>ed, not importmap data: modules) |
| Public access_control list: /healthz, /csp-report, /avatar/ (Libravatar), /gmail/push, /webhook/graph, /webhook/google/calendar, /webhook/jmap/ | config/packages/security.yaml:186-215 |
| JWT config present but "nothing issues it yet" (reserved) | config/packages/lexik_jwt_authentication.yaml, src/Security/JwtBearerTokenExtractor.php |

## 5. Admin area (src/Controller/Admin/, 15 controllers)
| Area | Evidence |
|---|---|
| Dashboard: /admin (index 73), /admin/live (104, Mercure-streamed), /admin/queues/waiting (140), /admin/logs (158, clear 220, level 273), /admin/client-errors/clear (249), /admin/db (304, reset-stats 318, stat-statements 336) | src/Controller/Admin/AdminDashboardController.php:30,73-336 |
| System actions: restart-workers (74), restart-app (97), run/{task} (110), failed/retry-all (128), failed/purge (138), heartbeats/prune (153) | src/Controller/Admin/SystemActionController.php:39-153 |
| Push health: /admin/push settings + /admin/push/deliveries | src/Controller/Admin/PushSettingsController.php:47,128; templates/admin/push/_frame.html.twig |
| Release notices: /admin/updates (channel + check), backed by UpdateCheck entity and changelog.d notes; bin/release-notes.sh, bin/changelog-release.sh | src/Controller/Admin/UpdatesController.php:29,59, src/Entity/System/UpdateCheck.php:29 |
| Other panels: AI provider/settings, backfill runs, config backup/restore, data reset, demo stats, insight reports, integration providers, performance, public address, sender pictures (Libravatar DNS), SSO, user management | src/Controller/Admin/{AiSettings,BackfillAdmin,ConfigBackup,DataReset,DemoStats,InsightReport,IntegrationProvider,Performance,PublicAddress,SenderPictureAdmin,SsoSettings,User/Default}Controller.php |
| UI: 13 Stimulus controllers (log viewer, queue browser, restart-return, AI warmup/status, backfill runs, report selection, prompt field) | assets/controllers/admin/* |

## 6. Settings: what exists and where it persists
| Store | Contents | Evidence |
|---|---|---|
| `user` table, fixed embeddables | Appearance (theme, colours, font, density, layout, motion, logo motif/style, background), AiPreferences, MessageList, CategorySorting | src/Entity/User/User.php:107-108, src/Entity/Embeddable/{Appearance,AiPreferences,MessageList,CategorySorting}.php |
| `user.settings` jsonb bag | long-tail per-user prefs (clock, search autoscope, mail sidebar, swipe, pin, …) | src/Entity/User/User.php:356-357, 718-756 |
| Account entity settings bag | per-mail-account prefs | src/Entity/Mail/Account.php (docblock referenced from User.php:348) |
| Instance DB entities | OidcConfig, FcmConfig, WorkerSettings, SenderPictureSettings, UpdateCheck, Ai/AiSettings | src/Entity/Oidc/OidcConfig.php:46, src/Entity/Push/FcmConfig.php, src/Entity/System/{WorkerSettings,SenderPictureSettings,UpdateCheck}.php |
| YAML config | mail presets, mercure identifiers | config/mail_presets.yaml, config/services.yaml |
| Env | OIDC_*, MERCURE_*, APP_ENCRYPTION_KEY, DATABASE_URL, TRUSTED_PROXIES | .env:197-220, compose.yaml:6-21 |
52 settings controllers (src/Controller/Settings/, listed in §2) → 52 Go API groups + 90 settings templates.

## 7. Themes (39, not 41), icons (10), languages (5)
| Item | Definition | Application |
|---|---|---|
| 39 Theme cases (7 classic + 32 named logo palettes: ProductBlue…BlueTonal, lines 24-55) | src/Domain/Enum/Theme/Theme.php:9-55, logoStyle():58-63 | Server-rendered: `data-theme` on <html> (templates/_layout/app.html.twig:28-29) via Twig fns appearance_theme/appearance_class/appearance_motion/appearance_vars (src/Twig/AppearanceExtension.php:49-54); CSS blocks generated into assets/styles/app.css (generator referenced in Theme.php comment, swept by bin/theme-sweep.sh:1); anonymous visitors: cookie fallback (AppearanceExtension.php:28-33, src/Infrastructure/Event/Subscriber/AppearanceCookieSubscriber.php) |
| 10 LogoMotif cases (pl, blue-horn, at-horn, love-letter, airmail, happy-mail, snail-mail, mailbox, pl-stamp, wax-seal) | src/Domain/Enum/Theme/LogoMotif.php:43-52 | rendered as tiles; /branding/* is security-free public-cached (config/packages/security.yaml:57-67) |
| 5 languages (en, de, fr, zh_CN, ja) + en_PI test pseudo-locale | translations/messages.{en,de,fr,zh_CN,ja,en_PI}.yaml; enabled_locales list | config/packages/translation.yaml:6; request locale in <html lang> (templates/_layout/app.html.twig:25-27); emoji packs per language assets/emoji/{de,en,fr,ja,zh}/ |
Also per-area Theme enums: FontFamily, UnreadEmphasis, Layout, Density, BackgroundPreset/Kind, MotionLevel, ActionButtonStyle, Colourway (src/Domain/Enum/Theme/*).

## 8. Build / deploy / CI
| Item | Evidence |
|---|---|
| Image: dunglas/frankenphp:1-php8.4; Mercure hub embedded as v1 Go binary in the worker (app:work) for RFC 9068 1.0 protocol | Dockerfile:4-20 |
| Caddy: frankenphp/Caddyfile (web) + worker.Caddyfile; generate-secrets.sh, tls-default-sni.sh; entrypoint runs `php bin/console app:db:migrate --no-interaction` on boot (one connection, ledger-safe), then verifies encryption key | frankenphp/docker-entrypoint.sh:246-267 |
| 248 migrations in migrations/ (measured) | find migrations |
| Compose: compose.yaml (prod: php + worker + Postgres 18 + secrets-init, volumes var/secrets, var/attachments, var/raw, var/uploads), compose.dev/demo/test/pgvector.yaml | compose.yaml:1-50 |
| CI: docker.yml (main/milestone/tag builds, amd64+arm64 on v*), e2e.yml (the expensive gate: builds the FrankenPHP image, PHPStan+PHPUnit+Playwright; milestone-branch + PR-into-main + tag triggers), pages.yml (docs), pr-hygiene.yml, wiki.yml, close-milestone-issues.yml | .github/workflows/*.yml |
| Release plumbing: bin/release-notes.sh, bin/changelog-release.sh (changelog.d fragments), bin/build-site.php | bin/ |
| No JS build step at all: importmap + CDN + PHP-side Tailwind | importmap.php, composer.json:64 |

## 9. Test surface
| Suite | Size (measured) | React-port fate |
|---|---|---|
| PHPUnit: 1001 *Test.php in 1049 files; top dirs tests/Service/Mail (89), tests/Controller/Mail (68), tests/Controller/Settings (53), tests/Service/Imap (49), tests/Controller (32), tests/Migrations (19), tests/Security (14), tests/Twig (14) | phpunit.dist.xml:16-20 | Controller/Service/Security/Migrations tests move to Go; tests/Twig (14) deleted |
| Playwright e2e: 193 spec files in tests/e2e (auth, admin-*, appearance/*, calendar, compose, mail, settings, …), runs against compose.test.yaml stack (the production image), worker-scoped user fixtures | tests/e2e (find), playwright.config.ts:11-34, package.json:4 | All 193 specs REWRITE-AS-IS against the React app; e2e.yml comment "≈690 tests across ~95 files" is stale (measured 193 files) |
| JS coverage hook for e2e | package.json:14 (E2E_JS_COVERAGE + bin/js-coverage.mjs) | keep concept, new tooling [inferred] |

## 10. React route + Go concern mapping (summary)
| plMail surface | React route | Go concern |
|---|---|---|
| / (inbox), /mail/threads/* | /inbox, /threads/:id | JMAP method group + list view state |
| /compose/* | /compose/:id | compose autosave API (stateless CSRF id "compose") |
| /calendar/* | /calendar/… | CalDAV + mirrored events |
| /settings/* (52 controllers) | /settings/*  | user.settings bag + embeddables + instance entities |
| /admin/* | /admin/* | admin roles + queue/log/live streams |
| /login, /2fa, /password_required, /onboarding, /setup | same paths | authenticators + 2FA + KDF prelogin |
| themes/motion | <html data-theme> | AppearanceRenderer → CSS var JSON endpoint [inferred] |

## 11. Top 5 risks for the React port
1. **Stateless CSRF + same-origin contract** (config/packages/csrf.yaml:1-60): React SPA fetches must all carry derived tokens (ajax, compose, per-object ids, 15 of them). One stored token reintroduces the session-overwrite races the comments describe (compose autosave flake, expired-page POSTs).
2. **Server-rendered first paint of appearance** (templates/_layout/app.html.twig:27-33, AppearanceExtension.php:49-54): 39 themes × 10 motifs × motion tiers must paint before JS, incl. anonymous-cookie fallback; Go must emit the same <html> attrs or React re-skins flash on every navigation.
3. **Turbo semantics baked into JS** (assets/history_layer.js, optimistic_rows.js, mail_selection.js, 125 turbo-frame templates): back-button layers, optimistic row removal, cross-page selection, idiomorph DOM merge all assume Turbo; React Router must re-implement all four, e2e specs assert the behaviours.
4. **Realtime layer = self-hosted Mercure 1.0 hub** (Dockerfile:11-20, config/packages/mercure.yaml:1-60): inbox push, admin /admin/live, push-device topics with per-user grants; Go port needs mercure-go (or WS) + topic-grant token minting, else "Live updates unavailable" state ships.
5. **Auth surface is 8 limiters + 4 credential kinds, each documented with an incident** (rate_limiter.yaml:2-120, ApiTokenAuthenticator.php:20-40, scheb_2fa.yaml:1-45, security.yaml:104-128): porting "just the login form" silently drops prelogin KDF throttling, 2FA-per-user keys, doctrine remember-me revocation, and app-password revocation stopping JMAP+CalDAV.

## 12. Suggested PR slices for this area (guess)
9 slices, ~61 dev-days total:
1. React scaffold: router, layout chrome (panes/sidebar/workspace), importmap-replace bundler — 6d
2. Auth screens + Go security core (login, 2FA, prelogin KDF, OIDC UI, 8 rate limiters, stateless CSRF, remember-me) — 8d
3. Settings hub + settings part 1 (appearance, message list, labels, filters, aliases, clock, locale) — 10d
4. Settings part 2 (accounts, integrations, crypto/keyring, push/web-push, API tokens, signatures, templates) — 8d
5. Admin console (live/queues/logs/dashboard, push health, updates, SSO, system actions, user mgmt) — 8d
6. Theme system port (CSS-var pipeline, 39 themes, 10 motifs, motion tiers, anonymous cookie fallback) — 5d
7. i18n (5 locales) + onboarding wizard + setup/install screens — 4d
8. Realtime: Mercure 1.0 hub (or WS) + web-push notifications + tab icon count + admin live frames — 6d
9. Build/CI/deploy: docker image w/ migration runner, compose, CI gates, e2e harness rewrite of 193 specs (staggered; slice itself — 4d) — 4d
