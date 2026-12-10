# Slice A — Mail core, IMAP/Gmail/Outlook sync, search, filters, threading

Ref: `/tmp/plmail-ref` @ `476bb7f3` (v0.5.0), read-only. Items marked `[inferred]` are not verified in source.

Endpoints the port must expose: `POST /jmap/api` (`Jmap/Controller/JmapApiController.php:30`), `GET /jmap/session` (`:26` sibling), `GET /jmap/eventsource` SSE (`JmapEventSourceController.php:48`), `POST /jmap/upload/{accountId}` (`JmapUploadController.php:44`), `POST /gmail/push` (`Controller/Webhook/GmailPushController.php:51`), Graph notification POST (`GraphNotificationController.php:25,73`), `POST /webhook/jmap/{accountId}/{token}` (`JmapPushController.php:41`), plus Twig routes `/mail/search`, `/status/{type}/{id}/*`, `/mail/sync`, `/mail/message/{id}/raw` (`Controller/Mail/SearchController.php:26`, `ThreadStatusController.php:43`, `SyncController.php:33`, `MessageSourceController.php:39`).

## 1. JMAP methods — `src/Jmap/Method/Mail/` (22 classes; 79 methods app-wide)

| Method | Behaviour | Evidence |
|---|---|---|
| `Email/get` | by id, null = all; `replyFrom`; non-standard `senderPicture` on request | `EmailGetMethod.php:70`, `:60` |
| `Email/query` | ids matching filter, sorted, windowed; pair with get `#ids` | `EmailQueryMethod.php:20` |
| `Email/changes` | change log → created/updated/destroyed; no `updatedProperties` | `EmailChangesMethod.php:19` |
| `Email/set` | create drafts, patch keywords/mailboxIds, destroy; non-draft destroy → TRASH | `EmailSetMethod.php:41` |
| `Email/import` | RFC 5322 blob → Email; args `fingerprints`/`signer`; refuses forbidden encrypted drafts | `EmailImportMethod.php:28` |
| `EmailSubmission/get` | submissions incl. held/scheduled (`pending`/`canceled`/`final`) | `EmailSubmissionGetMethod.php:48` |
| `EmailSubmission/set` | queue send, cancel held send; identity via IdentityResolver | `EmailSubmissionSetMethod.php:70` |
| `EmailSubmission/changes` | change log of submission transitions | `EmailSubmissionChangesMethod.php:30` |
| `Identity/get` | sendable addresses; same source submission/set reads | `IdentityGetMethod.php:23` |
| `Identity/set` | name/signature/textSignature/bcc tri-state; `replyTo` refused | `IdentitySetMethod.php:50` |
| `Mailbox/get` | mailboxes = Labels, with counts | `MailboxGetMethod.php:21` |
| `Mailbox/query` | `parentId`, `role`; `canCalculateChanges=false` | `MailboxQueryMethod.php:23` |
| `Mailbox/set` | rename/split/join labels, propagates via `LabelStructurePropagator` | `MailboxSetMethod.php:43` |
| `Mailbox/changes` | change log + `updatedProperties` | `MailboxChangesMethod.php:19` |
| `Thread/get` | id + Emails in receivedAt order; extensions `snoozedUntil`,`category`,`inboxTab`,`isNew` | `ThreadGetMethod.php:23` |
| `Thread/changes` | change log; `recordThreadsTouched()` on every Email write | `ThreadChangesMethod.php:31` |
| `Thread/set` | snooze/pin/category only; `create`/`destroy` refused | `ThreadSetMethod.php:72` |
| `InboxTab/get` | tabs via `InboxTabs`, same class the web strip uses | `InboxTabGetMethod.php:27` |
| `InboxTab/changes` | any sortOrder move reports all tabs updated | `InboxTabChangesMethod.php:22` |
| `UnifiedInbox/get` | user's inboxes; every account sees same list | `UnifiedInboxGetMethod.php:39` |
| `UnifiedInbox/changes` | change log scoped to calling accountId | `UnifiedInboxChangesMethod.php:25` |
| `SearchSnippet/get` | subject + 200-char snippet, only the unmarked column fetched | `SearchSnippetGetMethod.php:83`, `MessageSnippet.php:50` |

Port-first support: `Jmap/Mail/EmailPatchApplier.php:37` (shared with submission), `EmailImporter.php:56`, `JmapDraftWriter.php:32`, `Jmap/Query/EmailFilterCompiler.php:26`, `Jmap/State/StateManager.php:20`, `Jmap/Mapper/{EmailMapper,MailboxMapper,InboxTabMapper}.php`.

## 2. Data model

| Table | Entity | Key columns / notes |
|---|---|---|
| `account` | `Entity/Mail/Account.php` (1976 ln) | imap/smtp host+port+enc, `oauth_*`, `syncIntervalMinutes=15`, `lastSyncedAt`, `syncFailureCount`, `fullResyncCount`, `imapServerAlert`; owner `usr`; self-ref `gmailCollectedBy`; credentials via `Service/Crypto/Keyring.php` |
| `mailbox` | `Mailbox.php:71-293` | `uidValidity`, `lastSeenUid`, `importFloorUid`, `importTotal/Remaining`, `failedUid(+Attempts)`, `unstoredUids` json, `missingSyncs`, `specialUse`, `labelBinding` |
| `message` | `Message.php` (1584 ln) | `imap_uid`, `gmail_id`, `graph_id`, `jmap_id`, `message_id`, `provider_thread_key`, `subject`, `from_*`, `to/cc/bcc` json, `headers` json, `body_text`, `body_html_text`, `search_vector`, `received_at`, `seen_at`, `starred_at`, `pinned_at`, `snoozed_until`, `vanished_at`, `thread_id` |
| uniques | `Message.php:36-42` | `(mailbox_id,imap_uid)`, `(gmail_id,account_id)`, `(graph_id,account_id)`, `(jmap_id,account_id)` |
| `message_part` | `MessagePart.php` | `contentType`, `filename`, `contentId`, `disposition`, `size`, `storagePath`, `isInline`, `sealed`; blobs on disk |
| `message_location` | `MessageLocation.php:36` | `(mailbox_id,imap_uid)` unique, `server_flags` json; one row per folder copy |
| `message_thread` | `MessageThread.php` | `normalizedSubject`, `threadingMethod`, `providerThreadKey`, `lastMessageAt`, `messageCount`, `unreadCount`, `binned`, `category`, `listedAt`; messages ordered receivedAt then id |
| `label`, `label_binding` | `Entity/Label/` | `gmailLabelId`, `graphFolderId`, `graphCategoryId` (`LabelBinding.php:56-104`) |
| `mail_rule` | `Entity/Rule/MailRule.php:39` | `conditions` **jsonb**, `actions` jsonb, `sortOrder`, `stopProcessing`, `runState`/`runProcessed` (`:33,73`) |
| `inbox_category`, `unified_inbox`, `unified_inbox_account` | `Entity/Mail/` | per-user tabs, `isOther` |
| `purged_copy`, `gmail_skipped_message`, `pop3_uidl`, `uploaded_blob` | ledgers | resumption + blob store |
| `jmap_change_log` | `Jmap/State/ChangeLog.php` | `sequence, account_id, object_type, entity_id, change_type, created_at` — `migrations/Version20260726155733.php:23`, sequence trigger `Version20260923140100.php:54` |
| `message_embedding` | `Entity/Ai/` | pgvector, §4 |

Postgres-specific (hard port cost):

| Feature | Evidence |
|---|---|
| `search_vector tsvector` (generated, then trigger), GIN | `Version20260716100955.php:23`, `20260720080158.php:34`, `20261110200000.php:57` |
| `plmail_message_search_vector()` + `plmail_token_parts()`; body capped 200k chars, weights A–D | `Version20261110200000.php:57-90`, `20261105120000.php:79` |
| `pg_trgm` GIN `gin_trgm_ops` on subject/body/from | `Version20260811161000.php:53-58` |
| `pgvector` + `plmail_embed_distance(a real[], b real[])` | `Version20260901120000.php:146,171` |
| Triggers `plmail_message_binned_deleted`, `plmail_refresh_thread_binned`, `plmail_message_label_binned`, `plmail_thread_label_binned` | `Version20261022160000.php:58-143`, `20261119150000.php:45` |
| 20+ partial indexes `WHERE … IS NOT NULL` on `message` | `Message.php:49-93` |
| Queue is a table: `MESSENGER_TRANSPORT_DSN=doctrine://default` | `compose.yaml:14`, `.env:92` |

## 3. Sync engine

| Piece | Behaviour | Evidence |
|---|---|---|
| `app:mail:sync --due` | scheduler every minute; picks accounts past `syncIntervalMinutes` | `Command/Mail/MailSyncCommand.php:26,44`, `Infrastructure/Scheduler/MaintenanceSchedule.php:51` |
| `SyncAccountMessage` | one handler for all providers on `ingest` transport | `Infrastructure/Messaging/Handler/SyncImapMailboxMessageHandler.php:46` |
| `AccountSyncerInterface` ×4 | IMAP, Gmail, Graph, POP3; structure first, then messages | `Service/Imap/ImapAccountSyncer.php:21`, `Gmail/GmailAccountSyncer.php:15`, `Graph/GraphAccountSyncer.php:19`, `Pop3/Pop3AccountSyncer.php` |
| `app:imap:listen` | one process holds IDLE on all IDLE folders; folder set re-read every 60 s; heartbeat 30 s | `Command/Imap/ImapListenCommand.php:26,29,34,47` |
| Transports / retries | `export`,`ingest`,`enrich_live`,`bulk`,`maintenance`; failure transport `failed`; ingest 5 s ×3 ×5, cap 300 s | `config/packages/messenger.yaml:10,12-60,285+` |
| Stall guard | `AbortStalledImap` middleware arms 300 s deadline on received messages only | `Infrastructure/Messaging/Middleware/AbortStalledImap.php:30`, `Service/Imap/ImapDeadline.php:76` |

Per-mailbox state machine (all state on `mailbox`):

| Step | Behaviour | Evidence |
|---|---|---|
| Discovery | `LIST`/`STATUS`; renames recognised by name + `UIDVALIDITY`, not delete+create | `MailboxSyncer.php:355,369-385` |
| First import | mark at top (`importFloorUid`), paged importer walks down, `PAGE_SIZE=50`, `MAX_PAGE_ATTEMPTS=5`; a page is `UID SEARCH` below the floor minus stored UIDs then `UID FETCH` of the highest 50 | `ImapMailboxImporter.php:20-38,53,56` |
| Incremental | `UID FETCH (lastSeenUid+1):*`, dedup via `findSyncedUids()`, batches of 50, `lastSeenUid` advances only to the top of a fully-stored run | `MessageSyncer.php:41,127,145,159,195,227` |
| Sweep | one `UID FETCH 1:* (FLAGS)` gives presence + flags + sizes together, believed together or not at all | `VanishedMessageReconciler.php:176-260`, `ImapFolderListing.php:92-190` |
| `UIDVALIDITY` change | folder rebuilt: stored UIDs voided, `lastSeenUid=0`, `sweptAt=null`, `importFloorUid=null`, re-read planned as first import, rows re-matched by Message-ID | `VanishedMessageReconciler.php:373-405` |
| Vanished | absent here but present elsewhere = lost location, not lost mail; only the last copy is marked | `:210` |
| Ghosts | epoch-dated rows reaped by a deliberately conservative predicate | `GhostMessageReaper.php:25-31` |

**No CONDSTORE, no QRESYNC.** `ImapFolderListing.php:65` names CONDSTORE as unused; nothing mentions `VANISHED`.
Delta detection is "compare full UID+FLAGS listing". [inferred] That is the most portable choice: no modseq cache.

| Provider | Mechanism | Evidence |
|---|---|---|
| IMAP IDLE | conn per folder in one process; re-issue every 29 min (RFC 2177); 5 s waits; backoff 5→300 s; no-IDLE servers retried hourly; sync min gap 5 s | `ImapIdleListener.php:72,78,90,92,99,117,123`, `ImapIdle.php:20-47` |
| Gmail | Pub/Sub → `/gmail/push?token=…` with `emailAddress`+`historyId`; handler only dispatches `SyncAccountMessage(SyncTrigger::Push)`, stamps `gmailLastPushAt`; watch renewed by `GmailWatchService`; quota paced | `GmailPushController.php:51-105`, `Gmail/GmailWatchService.php:30`, `GmailPushSubscriptionManager.php:36`, `GmailQuotaPacer.php:85-91` |
| Outlook/Graph | subscription push, `clientState` constant-time compared, must answer fast (Graph retries then drops); delta listing paged by `GraphImportStep` | `GraphNotificationController.php:25-73`, `Graph/GraphSubscriptionManager.php:29-33`, `GraphImportStep.php:5-20` |

All three converge on one `SyncAccountMessage` handler; there is no Gmail/Graph polling loop, the `--due` tick
is the fallback. Resumption is at-least-once:

| Mechanism | Evidence |
|---|---|
| Folder ledger persists floor/total/remaining/attempts/failedUid mid-import | `Mailbox.php:217-293` |
| `MAX_UID_ATTEMPTS=5` then give up, floor advances | `MessageSyncer.php:47` |
| Sync claim is a DB cache item so a crash expires instead of sticking | `Service/Imap/MailboxSyncQueue.php:16,52,67-89`, `config/packages/cache.yaml:64` |
| Change log `record()` does not flush, commits with caller; `PurgedCopy` ledger stops re-import of purged mail | `Jmap/State/StateManager.php:14-19`, `Entity/Mail/PurgedCopy.php:44-64`, `PurgedCopies.php:122` |

Duplicates are absorbed by `(mailbox_id,imap_uid)` and by Message-ID in the threader. Nothing is exactly-once.

## 4. Search

| Operator | SQL | Evidence |
|---|---|---|
| `from:` | `from_address`/`from_name ILIKE` | `Search/SearchQueryParser.php:13`, `EmailFilterCompiler.php:602` |
| `to:`/`cc:` | JSON array contains | `SearchQueryParser.php:14-15` |
| `subject:` | ILIKE | `:16`, `EmailFilterCompiler.php:704` |
| `label:` | user label by name | `:17` |
| `has:attachment` | `has_attachments`, or `EXISTS message_part … filename ILIKE` | `:18`, `EmailFilterCompiler.php:368` |
| `is:*`, `in:*` | direct predicates | `:19-23` |
| `after:`/`before:` | `received_at` range | `:24-25` |
| anything unrecognised | falls back to free text, never dropped | `:27-31` |

Free text compiled by `Search/FreeTextCompiler.php:35-60` into three arms: prefix tsquery, trigram `%needle%`
(≥3 chars, else seq scan), raw string for `websearch_to_tsquery`. Terms stripped to inert characters and
single-quoted before `to_tsquery`, and bound anyway (`:12-34`).

| Layer | Evidence |
|---|---|
| FTS on `message.search_vector`, `websearch_to_tsquery('english', …)`, language hard-coded to match trigger | `EmailFilterCompiler.php:570-585` |
| Thread-level SQL + ranking; cheap pass → body rescue → total recovery past end | `Repository/Mail/MessageThread/MessageThreadSearchRepository.php:208,223,239,289,388,435` |
| Type-ahead (~90–110 ms in-file budgets) | `Search/TypeAheadSearch.php:33-34,44` |
| Highlighting | `Search/SearchHighlighter.php:57`, `SearchResultHighlights.php:29-57` |
| Index backfill where `search_vector IS NULL` | `Search/SearchIndexRebuilder.php:15-36`, partial index `Message.php:92` |

Semantic (LLM) arm — a bounded **suggestion**, not the answer:

| Piece | Behaviour | Evidence |
|---|---|---|
| `Ai/SemanticQuery.php:19-49` | embeds query ONCE per search, outside SQL/transaction; carries skip reason to UI | same |
| `message_embedding` + `plmail_embed_distance()` (pgvector) | vector store | `Version20260901120000.php:146,171` |
| Bounds | only N most recent messages scanned, ≤10 hits, marked `semantic_only`, own timeout `SEARCH_SEMANTIC_TIMEOUT_MS` | `MessageThreadSearchRepository.php:32-43,90,119,156-175,260-270` |
| Gate/model + UI | `AiSettings`, `AiFeature`, `OllamaClient`/`OpenAiClient`, `MessageEmbedder`, `EmbeddingBackfill`; skip reason shown by `templates/search/_semantic_notice.html.twig` | `src/Service/Ai/` |

## 5. Filters (rules)

| Piece | Behaviour | Evidence |
|---|---|---|
| Model | `mail_rule`: `conditions` jsonb operator tree (shape validated by `Domain/Filter/FilterAstValidator.php`, never trusted from the client), `actions` jsonb, `sortOrder`, `stopProcessing`, `isEnabled`, optional account scope | `Entity/Rule/MailRule.php:39,66-73,79-90` |
| Two evaluators that must agree | `EmailFilterCompiler` → SQL (existing mail), `MailRuleEngine` → PHP (arriving mail) | `MailRule.php:28-30`, `Rule/MailRuleEngine.php:41-49` |
| Apply-to-existing | queued; progress on `runState`/`runProcessed` survives reload; re-run refused while busy | `Controller/Settings/MailRuleController.php:313-330`, `Handler/ApplyMailRuleHandler.php:35` |
| Count + plain-English restatement | `POST /settings/filters/preview` → `{count, capped, description}`, one account scope so number and sentence cannot disagree | `MailRuleController.php:253-301`, `Rule/FilterDescriber.php:21-36,67-91` |
| Describer server-side only | editor once built its own sentence and they drifted; `RuleMessageCheck::check()` mirrors engine order, spam exclusion, stop-after for "test on this message" | `FilterDescriber.php:26-30`, `Rule/RuleMessageCheck.php:23-53`, `Controller/Mail/MessageFilterCheckController.php` |
| Spam semantics | unnamed Spam is skipped; named under NOT inverts; Trash not excluded | `Rule/RuleConditions.php:27-34` |
| Actions | entity mutated first, provider push jobs fanned out second; thread labels re-synced once | `Rule/RuleActionExecutor.php:25-33` |
| Routes | `/settings/filters/{new,edit,list,reorder,cancel,save,delete,toggle,preview,run}` | `MailRuleController.php:50-253` |

## 6. Body handling

| Concern | Implementation / library | Evidence |
|---|---|---|
| MIME parse | `MessageParser` wraps `zbateson/mail-mime-parser ^4.0` so no service learns its quirks; malformed mail is the hard part | `Domain/Helper/MessageParser.php:27-58`, `composer.json` |
| Charset | `CharsetHelper`, converts every part from its declared charset | `MessageParser.php:43` |
| HTML→text | PHP 8.4 `Dom\HTMLDocument` | `MailBodySanitizer.php:8` |
| Sanitise → `bodyHtmlSafe` | Symfony HtmlSanitizer, `defaultAction=Block`, `img[src,alt,title,width,height,style]`, `a[href,title,style]`, forced `target=_blank` + `rel=noopener noreferrer` | `MailBodySanitizer.php:485-552` |
| CSS inlining | `Html5CssInliner` (tijsverkoyen/css-to-inline-styles) + escaping/relative-URL attribute sanitizers; inline styles become the sole carrier of design | `MailBodySanitizer.php:21-32`, `Html5CssInliner.php` |
| `cid:` images | resolved at ingest AFTER parts flushed (needs part ids) to a lazy attachment route | `MailBodySanitizer.php:21-31`, `InlineAttachmentLinker.php`, `InlineAttachmentSigner.php` |
| Remote images | blocked at RENDER time, not ingest, because the answer depends on the reader | `RemoteContentBlocker.php:9-27` |
| Image proxy + trust list | signed `?u=&s=<hmac>`; per-user `trusted_image_sender`, `POST /mail/images/trust/{id}` | `ImageProxySigner.php:25,41,66`, `ImageProxyFetcher.php:49`, `Entity/Mail/TrustedImageSender.php`, `RemoteImageController.php:45` |
| Snippets | 200 chars from stored body columns, no extra query | `MessageSnippet.php:50,288`, `ThreadRows.php:70` |
| Quote folding / frame | `<details>` collapse; body renders in framed doc with own script | `QuoteCollapser.php:58`, `templates/mail/_frame_document.html.twig`, `MessageFrameScript.php` |

Ingest order is a documented precondition: persist+flush → sanitise (needs part ids) → post-ingest.
`PostIngestPipeline::run()` (`Service/Mail/PostIngestPipeline.php:82`): contacts, sanitize, raw resolve,
categorise, import state, classification hold, threading, rules, change log, notify, then tagged
`app.post_ingest_step` — `HarvestContactsStep`, `SenderPicturesStep`, `ReadReceiptStep`, `ClassifyMailStep`,
`CollectContactKeysStep`, `VerifySignaturesStep`, `ExtractEventsStep`, `ExtractInsightsStep` (`:46-63`).
Threading: provider key → `References`/`In-Reply-To` → normalised-subject fallback
(`Domain/Enum/Mail/ThreadingMethod.php:9-13`), 12 reply-prefix languages (`MessageThreader.php:26`),
merges in `ThreadMerger.php:70`.

## 7. Port mapping

| PHP area | Go concern | Table | Endpoint | React surface |
|---|---|---|---|---|
| `JmapApiController`+processor | method registry, goroutine per request | — | `POST /jmap/api` | JMAP client in SPA |
| `Email/query`+`EmailFilterCompiler` | SQL builder, pgx | `message`,`message_thread`,`message_label`,`message_part` | same | thread list, search |
| `Email/get`+`EmailMapper` | loader with explicit projection | `message`,`message_part` | same | thread view |
| `Email/set`+`EmailPatchApplier` | writer + provider propagator queue | `message`,`message_label`,`message_location` | same | star/read/label/trash/snooze |
| `SearchQueryParser`/`FreeTextCompiler` | pure Go parser → tsquery text | — | `GET /mail/search` | search box/results |
| `SearchSnippet/get` | one query, Go highlight | `message` | `/jmap/api` | result rows |
| `SemanticQuery` | goroutine out of request txn, bounded | `message_embedding` | `/jmap/api` | "by meaning" strip |
| `ImapIdleListener` | goroutine per folder + supervisor, re-issue 29 min | `mailbox.isIdleEnabled` | internal | none |
| `MessageSyncer`/`ImapMailboxImporter` | worker per account, batches of 50 | `mailbox`,`message`,`message_location` | internal | none |
| `MailboxSyncer` | worker, listing + rename matching | `mailbox`,`label_binding` | internal | settings → folders |
| Gmail/Graph push handlers | HTTP → enqueue only | `account.gmailLastPushAt` | `/gmail/push`, graph webhook | none |
| Watch/subscription managers | cron goroutine renewal | `mail_provider_config` | internal | settings → push toggle |
| `MailRuleEngine`+`FilterDescriber` | one AST, two visitors | `mail_rule` | `/settings/filters/*` | filter list + editor w/ live count |
| `StateManager`/`ChangeLog` | table + SSE broadcaster | `jmap_change_log` | `/jmap/eventsource` | live list updates |

Library substitutions [inferred, all need a bake-off]: IMAP `github.com/emersion/go-imap/v2`; MIME
`github.com/emersion/go-message`; HTML5 + allowlist `golang.org/x/net/html` + `microcosm-cc/bluemonday`;
CSS inline `github.com/vanng822/go-premailer`; vectors `pgvector-go`. Gmail/Graph REST clients stay HTTP and
port mechanically; `GmailQuotaPacer` maps to a rate limiter.

## 8. Five riskiest items

1. **`search_vector` trigger + `plmail_token_parts` + trigram arms.** Two weight sets (`english` A–C,
   `simple` D over subword tokens), 200k cap, and a trigram fallback the parser must pick correctly or
   queries silently return nothing — `Version20261110200000.php:57-90`, `20260811161000.php:53-58`,
   `FreeTextCompiler.php:12-34`. Port the SQL verbatim first.
2. **IMAP client correctness.** No CONDSTORE/QRESYNC, so sweeps compare full UID+FLAGS listings; a Go client
   that surfaces untagged responses differently corrupts `VanishedMessageReconciler` (`:176-260`) silently.
   Gmail-over-IMAP duplicates into All Mail (`ImapMailboxImporter.php:20-38`).
3. **Sanitiser + CSS-inline parity.** `defaultAction=Block`, forced `rel`/`target`, escaping-style and
   relative-URL rules decide whether stored mail renders identically (`MailBodySanitizer.php:485-552`).
   A weaker sanitiser breaks layout or opens XSS.
4. **Rule AST with two evaluators.** `MailRuleEngine` and `EmailFilterCompiler` are an acknowledged drift
   trap (`MailRule.php:28-30`, `FilterDescriber.php:26-30`). One AST + two visitors; two hand-written paths
   will drift during the port.
5. **Post-ingest ordering.** Rules match in SQL against `search_vector`, so rows must be flushed first;
   sanitising needs flushed part ids for `cid:`; 8 tagged steps follow (`PostIngestPipeline.php:46-82`).
   Reordering changes what users see for years of existing mail.

Runner-up: 20+ partial indexes and 4 binned/thread triggers (`Message.php:49-93`,
`Version20261022160000.php:58-143`). "Simplifying" them changes plans and counts, not just speed.

## 9. Suggested PR slices

Dev-days [guess] for one dev who knows the domain; full parity, not MVP.

| # | Slice | Contents | Days |
|---|---|---|---|
| A1 | Schema + change log | 20 mail tables, partial indexes, `jmap_change_log`, triggers verbatim, migration harness | 4 |
| A2 | IMAP client | select/status/fetch-by-UID-set/flags listing/IDLE/APPEND/UTF-7 + deadline | 6 |
| A3 | Sync state machine | mailbox ledger, first-import paging, incremental, sweep, UIDVALIDITY invalidation, vanished, ghosts | 7 |
| A4 | Ingest + MIME + body | parse, charset, parts to disk, sanitise, css inline, `cid:`, snippets | 6 |
| A5 | Threading + labels | provider key → references → subject, merges, thread aggregates, `binned` parity | 4 |
| A6 | JMAP read | Session, `Email/get|query|changes`, `Mailbox/*`, `Thread/get|changes`, `SearchSnippet/get`, SSE | 7 |
| A7 | JMAP write | `Email/set|import`, `Thread/set`, `Mailbox/set`, `Identity/*`, `EmailSubmission/*`, provider propagation | 8 |
| A8 | Search | operator parser, free-text compiler, tsquery+trigram arms, typeahead, highlight, semantic arm | 6 |
| A9 | Filters | AST+validator, SQL evaluator, engine evaluator, describer, preview count, apply-to-existing, test-on-message | 6 |
| A10 | Gmail + Graph sync/push | REST/delta clients, label/category sync, watch renewal, webhooks, quota pacer, import steps | 8 |
| A11 | React surfaces | thread list, thread view, body iframe, search, filter editor, account/folder settings, sync status | 9 |

Total ≈ 71 days [guess], 11 PRs, each ending in a check: A1–A3 differential DB against the PHP importer; A4–A5 golden-file body/thread fixtures; A6–A9 differential `/jmap/api` responses vs `plmail-ref`; A10 recorded-fixture replay; A11 Playwright parity vs the Twig screens.

## 10. Not checked

`EmailQueryRunner` sort keys/anchors beyond the filter compiler. Read receipts, S/MIME, encrypted/sealed drafts and contact harvesting were only examined where the post-ingest pipeline touches them. POP3 sync (`Service/Pop3/Pop3AccountSyncer.php`) not read line by line. Every library claim in §7 is `[inferred]` and unverified.
