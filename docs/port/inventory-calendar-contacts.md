# Slice B — calendar, contacts, files/integrations, keys/crypto

Goal: inventory the facts a full-parity Go + React port needs for these four areas.
Reference: `/tmp/plmail-ref` @ `476bb7f3b0b18abee8594c70bd0a1ca67644451b` (read-only, nothing run inside it).
Method: `rg`/`find` with bounded output. Every claim cites `file:line`. `[inferred]` marks a Go-side judgement.

## Size, measured (PHP lines, `grep -c ''`)

| Area | Files | Lines | Where |
|---|---|---|---|
| Calendar services | 113 | 29,783 | `src/Service/Calendar/**` |
| Calendar sync drivers | 15 | ~5,000 | `src/Service/Calendar/Sync/**` |
| Calendar extraction | 19 | 2,610 | `src/Service/Calendar/Extraction/**` |
| Calendar entities+repos+DTO+enums | 66 | 7,886 | `src/Entity/Calendar`, `src/Repository/Calendar`, `src/Domain/{DTO,Enum}/Calendar` |
| Calendar JMAP | 13 | 2,561 | `src/Jmap/Method/Calendar`, `src/Jmap/Calendar`, `src/Jmap/Mapper/Calendar*`, `src/Jmap/Query/CalendarEvent*` |
| Calendar + contacts controllers | 12 | 4,858 | `src/Controller/{Calendar,Contacts,CalDav,Sharing}` |
| Calendar + contacts templates | 47 | 7,073 | `templates/{calendar,contacts}` |
| Contacts services | 35 | 8,980 | `src/Service/{Contacts,AddressBook}/**` |
| Files/integrations | 27 | 7,740 | `src/Service/Integration/**`, `src/Jmap/Method/Integration` |
| Crypto services + JMAP keys | 38 | 6,203 | `src/Service/Crypto/**`, `src/Jmap/Method/Keys` |
| Crypto frontend | 12 | 4,088 | `assets/crypto/*.js` |
| Tests touching these areas | 203 | 58,482 | `tests/**` (filtered by name) |

## 1. Calendar

Storage model: entity holds canonical JSCalendar (RFC 8984) in a jsonb column, queryable fields projected out.
`src/Entity/Calendar/CalendarEvent.php:24` (JSCalendar canonical), `:250-255` (`public array $jscalendar`).
Occurrences materialised to a bounded horizon, live expansion outside it: `src/Entity/Calendar/CalendarEventOccurrence.php:26-28`.

| Concern | File:line | Notes for Go | React surface |
|---|---|---|---|
| Horizon constants | `src/Service/Calendar/RecurrenceMaterialiser.php:53-54` (`HORIZON_PAST = '-1 year'`, `HORIZON_FUTURE = '+2 years'`), used at `:255-256` | nightly sweep: `src/Command/Calendar/CalendarMaterialiseCommand.php:89` calls `findNeedingHorizonExtension` (`src/Repository/Calendar/CalendarEvent/CalendarEventRepository.php:298`) | none |
| Recurrence expansion | `RecurrenceMaterialiser.php:46`, iterator is sabre `RRuleIterator` (`:15`) | Go needs an RFC 5545 expander; no drop-in parity for sabre | none |
| Rule conversion JSCalendar↔RRULE | `src/Service/Calendar/RecurrenceRuleConverter.php:220` (`toRrule`), `:297` (`fromRrule`), `:415` (`overrideKey`), `:434` (`exclusionOverrides`) | hand-ported logic, ~500 lines, keep verbatim tests | none |
| Sync engine | `src/Service/Calendar/CalendarSyncService.php:102`, `:142` sync, `:180` run, `:265` pullOnce, `:323` recordFailure | driver registry + per-calendar state token | none |
| Driver interface | `src/Domain/Interface/CalendarSyncDriverInterface.php:104` | 5 impls: Google `Sync/Google/GoogleCalendarSyncDriver.php:70`, Graph `Sync/Graph/GraphCalendarSyncDriver.php:139`, CalDAV `Sync/CalDav/CalDavCalendarDriver.php:88`, ICS feed `Sync/IcsUrl/IcsUrlCalendarDriver.php`, JMAP `Sync/Jmap/JmapCalendarSyncDriver.php:58`; registry `CalendarSyncDriverRegistry.php` | none |
| Two-way push/pull | `src/Service/Calendar/CalendarPuller.php`, `CalendarPusher.php` | ordering + conflict rules live here | none |
| Google API | `Sync/Google/GoogleCalendarApiClient.php`, mapper `Sync/Google/GoogleEventMapper.php`, recurrence `GoogleRecurrenceMapper.php` | Go: `google.golang.org/api/calendar/v3` | none |
| Microsoft Graph | `Sync/Graph/GraphCalendarSyncDriver.php`, `GraphEventMapper.php`, `GraphRecurrenceMapper.php`, `GraphTimeZoneMapper.php` | Graph has no mature Go SDK; hand-written client or `msgraph-sdk-go` [inferred] | none |
| CalDAV client | `Sync/CalDav/{CalDavClient,CalDavCollectionReader,CalDavDiscovery,CalDavEventConverter,MultiStatusParser,DavService}.php`; `CalDavEventConverter.php` alone is 1,177 lines | XML multistatus + per-resource etag; Go: `emersion/go-webdav/caldav` covers transport, not the converter | none |
| CalDAV **server** (plMail serves its own) | `src/Controller/CalDav/CalDavController.php:69`, routes `:96-353` (OPTIONS, PROPFIND root/principal/home/collection, GET, REPORT sync-collection/multiget/calendar-query), `src/Controller/CalDav/WellKnownCalDavController.php`, `Sync/CalDav/MultiStatusBuilder.php`, `Dav/DavEtag.php`, `Dav/DavPaths.php`, `Dav/DavReportReader.php` | server-side DAV stack is a whole sub-project in Go [inferred] | settings shows the URL |
| Push subscriptions (Google/Graph channels) | `src/Domain/Interface/CalendarPushSubscriptionManagerInterface.php:51-85`; `Push/GoogleCalendarPushManager.php:61`, `Push/GraphCalendarPushManager.php`, `Push/CalendarPushRegistry.php`, `Push/PushCallbackUrl.php` | renew loop + webhook receiver (`src/Controller/Webhook/`) | none |
| Invitations inbound (iMIP) | no dedicated iMIP transport: `.ics` in a message is extracted (`src/Service/Calendar/Extraction/IcsEventExtractor.php:21-24`) then reconciled by `src/Service/Calendar/EventReconciler.php:73`, fed from `src/Infrastructure/Messaging/Handler/ExtractEventsHandler.php:42`; link row `src/Entity/Calendar/EventSourceLink.php`; METHOD stripped on read `src/Service/Calendar/Ics/IcsDocumentReader.php:245` | message→event pipeline, not a mail transport | invite card `templates/calendar/_invite_card.html.twig` |
| Invitations outbound (iTIP REPLY) | `src/Service/Calendar/ItipReplyBuilder.php:51` build, `:117` `METHOD:REPLY`; responder `src/Service/Calendar/InviteResponder.php:19`; reader `InviteReader.php:59`; controller `src/Controller/Calendar/InviteController.php:45-46` | sabre VCalendar used to build the part | `_invite_response.stream.html.twig` |
| Share links | `src/Service/Calendar/Sharing/ShareLinkWriter.php:66,96,123,140`, token `PublicLinkToken.php:68` (32 random bytes, URL-safe b64) hashed SHA-256 `:82-84`; reader `ShareLinkReader.php`; public route `src/Controller/Sharing/SharedCalendarController.php:73`; ICS export `Sharing/SharedIcsBuilder.php` | token digest column, no plaintext stored | public page, not app UI |
| Booking links | `src/Service/Calendar/Booking/BookingService.php:106`, availability `BookingAvailabilityReader.php`, slots `BookingSlotGenerator.php`, week `BookingWeekBuilder.php`, mailer `BookingConfirmationMailer.php`; entity horizon `src/Entity/Calendar/BookingPage.php:89` (`MAX_HORIZON_DAYS = 366`), `:195` default 30; route `src/Controller/Sharing/BookingController.php:78,123,147,234` | timezone-heavy; `CalendarTimeResolver.php` | public booking page |
| Extraction from mail (structured data) | `Extraction/StructuredData/*Mapper.php` (10 mappers: flight, lodging, train, bus, rental car, food, parcel, order, event) + `JsonLdReader.php` | JSON-LD + schema.org handling | proposal cards |
| Proposals | `Proposal/{ProposalDetector,DeterministicDateDetector,EventProposer,ProposalResponder}.php` | deterministic date detection | `_proposal_card.html.twig` |
| Alerts | `Alert/{DueAlertReader,AlertDeliverer,EmailAlertChannel,PushAlertChannel}.php` | probe for due alerts + notify | settings |
| Frontend | templates only; Stimulus controllers `assets/controllers/calendar/*.js` (9 files: time_grid, month_tap, event_form, when, now, invite, span_link, visitor_zone, event_color) | no React today; React surface is new work | full calendar UI to build |
| JMAP | 6 methods `src/Jmap/Method/Calendar/*`, capability `urn:ietf:params:jmap:calendars` `src/Jmap/Protocol/Capability.php:37`; draft-shape adapter `src/Jmap/Calendar/IetfCalendarShape.php:37`, `calendarId`↔`calendarIds` `:40-46`, server-set strip list `:60-64` | adapter is subtle, port with its tests | JMAP clients (apps) |

## 2. Contacts

Two parallel object models: plMail's own `Contact` (autocomplete/merge) and RFC 9610 `ContactCard`/JSContact.

| Concern | File:line | Notes for Go | React surface |
|---|---|---|---|
| Capabilities | `src/Jmap/Protocol/Capability.php:104` (`urn:plmail:params:jmap:contacts`), `:117` (`urn:ietf:params:jmap:contacts`) | vendor URN kept beside RFC | none |
| JSContact model | `src/Jmap/Contact/ContactCards.php`, driver `src/Service/AddressBook/Jmap/JsContactMapper.php` | RFC 9553 mapping | ContactCard JMAP |
| vCard read/write | `src/Service/Contacts/VCardMapper.php:68`, `parseAll :146`, `read :191`, `apply :210`, `write :266`, `export :326`; sabre `VCard` at `:11` | Go: `emersion/go-vcard` [inferred]; custom fields, group labels `:593-617` are plMail-specific | editor form |
| csv import/export | `CsvImporter.php`, `CsvExporter.php`, `ImportRunner.php` | none |
| Autocomplete | `src/Jmap/Method/Contact/ContactAutocompleteMethod.php:91`, suggester `src/Service/AddressBook/ContactSuggester.php`, harvesting `src/Service/HarvestContactsService.php`, reference emails `ContactReferenceEmailsMethod.php`, `Contact/ReferenceEmailFinder.php` | search ranking + harvested table | compose recipient chips |
| Duplicates | `src/Service/Contacts/DuplicateFinder.php:76` (confidence/reasons, `:171` finalize), `DuplicatePair.php` | scoring rules must be ported verbatim | `templates/contacts/duplicates.html.twig` |
| Merge + undo | `src/Service/Contacts/ContactMerger.php`, `src/Entity/Contacts/ContactMergeRecord.php`, JMAP `ContactMergeMethod.php:43`, `ContactMergeUndoMethod.php` | undo depends on the record snapshot | merge UI |
| JMAP contact set (own model) | `src/Jmap/Method/Contact/{ContactGet,ContactQuery,ContactSet,ContactChanges,ContactDuplicates,...}Method.php` (9 files), mapper `ContactObjectMapper.php` | answered by same store | phone apps |
| Address book sync | registry `src/Service/AddressBook/AddressBookDriverRegistry.php`, 4 drivers: `CardDav/CardDavDriver.php`, `Google/GoogleContactsDriver.php:28`, `Graph/GraphContactsDriver.php`, `Jmap/JmapContactsDriver.php`; engine `AddressBookSync.php`, lock `AddressBookLock.php` | CardDAV client, Google People, Graph contacts | sources settings |
| Entities | `src/Entity/Contacts/` 7 files (Contact, ContactEmail, ContactPhone, ContactAddress, ContactRelation, ContactChangeLog, ContactMergeRecord) | | |

## 3. Files / integrations

| Item | File:line |
|---|---|
| Provider enum, 13 cases | `src/Domain/Enum/Integration/Provider.php:28-127` (`nextcloud, openCloud, immich, paperless, googleDrive, googlePhotos, oneDrive, dropbox, webdav, caldav, ics, carddav`) |
| Auth per provider | `Provider.php:273-320`; `AppPassword` for Nextcloud/OpenCloud/Immich/Paperless/CalDav/WebDav/CardDav/Ics, `OAuth2` for Drive/Photos/OneDrive/Dropbox; enum `src/Domain/Enum/Integration/AuthKind.php:19,27` |
| Scopes | `Provider.php:471-495` — Drive `auth/drive`; Photos `photoslibrary.readonly`+`appendonly`; OneDrive `Files.ReadWrite`,`offline_access`; Dropbox `files.metadata.read`,`files.content.read`,`files.content.write`,`sharing.write`; endpoint override for Dropbox `:587-597` |
| Base URL required | `Provider.php:604-607` (`needsBaseUrl()`) |
| Driver contract | `src/Domain/Interface/IntegrationDriverInterface.php:40` (`list :48`, `download`, `upload`, `shareLink`, + `verify` from `VerifiableDriverInterface`) |
| Side interfaces | `SearchableDriverInterface`, `DestinationDriverInterface`, `OriginalFileDriverInterface`, `TimelineDriverInterface` (all in `src/Domain/Interface/`) |
| Drivers, 10 | `src/Service/Integration/Driver/`: `GoogleDriveDriver.php:36`, `GooglePhotosDriver.php:42`, `OneDriveDriver.php:30`, `DropboxDriver.php:32` (all extend `AbstractOAuthDriver.php:30`); `NextcloudDriver.php:30`, `OpenCloudDriver.php:55`, `WebDavDriver.php:35` (extend `AbstractWebDavDriver.php:52`); `ImmichDriver.php:56`, `PaperlessDriver.php:66`; third-party WebDAV via `WebDavDriver` |
| Registry / resolution | `src/Service/Integration/IntegrationDriverRegistry.php:30,42-59`; tokens: `IntegrationTokenManager.php:54,94,125`; OAuth factory `IntegrationOAuthProviderFactory.php:68-70,89-108`; connect flows `BrowserLogin/{BrowserLoginService,NextcloudLoginFlow}.php` |
| Safety rails | `IntegrationUrlValidator.php`, `TrustedHostList.php`, `HttpLimits.php` (size caps) |
| JMAP | 4 methods `src/Jmap/Method/Integration/*`: `Integration/browse :48`, `/get :40`, `/fetch :52`, `/upload :54` |
| React surface | file picker + settings: `src/Controller/Integration/FilePickerController.php`, `OAuthController.php`, `src/Controller/Settings/IntegrationController.php` |

## 4. Keys / crypto

| Concern | File:line | Implemented? |
|---|---|---|
| PGP engine | `src/Service/Crypto/GnupgHome.php:33` shells out to `gpg` via Symfony Process (`:84`), deliberately not ext-gnupg (`:24-30`) | implemented |
| Keyring (own keys) | `Keyring.php:44` create/add/rewrap/passphrase/lock (`:102,145,201,290,323`), `KeyringView.php:190` | implemented |
| WKD publish directory | `WkdDirectory.php:51` (`find :130`, `check :245`, `setPublished :217`), export `WkdKeyExport.php:130` | plMail serves its own WKD |
| WKD lookup (remote) | `WkdLookup.php:35`, URLs `:54-78` (advanced + direct), hash `:85` Z-Base-32(SHA-1(local)) | implemented |
| Key servers | `KeyServerLookup.php:46` (`find :113`), drivers `KeyServer/MailvelopeKeyServer.php`, `KeyServer/OpenPgpOrgKeyServer.php`, interface `src/Domain/Interface/KeyServerInterface.php`; publishing `KeyPublishing.php:57,111,144,174` | implemented |
| Autocrypt | `Autocrypt.php:79`, header builder `AutocryptHeader.php:46` | implemented |
| PGP/MIME parse | `MessageCryptoDetector.php:34-35`, `PgpMimeSplitter.php:59`, `SignatureVerifier.php:376` (gpg `--verify`), `SignatureRecheck.php:43` | implemented |
| S/MIME certs | `CertificateReader.php:50-58` (`openssl_x509_parse`, chain check `:116`), `SmimeCertificates.php:50,133,154`, `ContactCertificates.php:62,138` | server stores/reads certs; **signing/encrypting happens in the browser** |
| S/MIME sign/verify server-side | verify only: `openssl_pkcs7_verify` at `SignatureVerifier.php:111,115` | sign/encrypt = stub on server |
| Recipient policy | `src/Domain/Enum/Crypto/RecipientPolicy.php` (auto/always/never), `RecipientPolicies.php:43,62`, guard `SealGuard.php:61,100,121` | implemented |
| Sealed drafts | `SealedDrafts.php:98,128,154` (scheme pgp/smime) | implemented |
| JMAP keys | 8 classes `src/Jmap/Method/Keys/*`: `ContactKey/get`, `ContactKey/lookup`, `ContactKey/smimeSigner :55`, `DecryptedMail/pending`, `DecryptedMail/store`, `Keyring/get`, `RecipientPolicy/set` | implemented; `smimeSigner` only inspects a client-supplied cert (`:89`) |
| Browser crypto | `importmap.php:61` openpgp 6.3.2; `:71` pkijs 3.4.1; `:58-65` @noble/hashes, @noble/ciphers; `assets/crypto/{aead,keyring,message,mime,smime,session,device,recovery_phrase,pkcs12_legacy,compose,unlock_dialog,pairing}.js` | decryption/encryption of mail bodies happens client-side; private keys wrapped by password-derived keys (`assets/crypto/aead.js:116` HKDF, `:66,100` AES-GCM) |

## 5. OAuth providers, scopes, credential encryption

| Provider | Client | Scopes source | Notes |
|---|---|---|---|
| Google (mail/calendar/contacts/tasks) | `league/oauth2-google` | `src/Domain/Enum/Account/MailProvider.php:92 scopesFor`, `:185 contactScopes` (`auth/contacts`), `:289 calendarScopes` (`auth/calendar`, read-write by design), `:208 taskScopes` ([] for Google) | one grant covers mail+calendar+contacts |
| Microsoft (Graph) | `thenetworg/oauth2-azure`, v2 endpoint | same file: `Contacts.ReadWrite`, `Calendars.ReadWrite`, `Tasks.ReadWrite`, `offline_access` | IMAP/SMTP scopes deliberately not requested, see class doc `MailProvider.php:14-21` |
| Google Drive / Photos (integrations) | `league/oauth2-google`, `accessType=offline` | `Provider.php:474-482` | Photos read scopes restricted since Mar 2025 (`GooglePhotosDriver.php:23-26`) |
| OneDrive (integrations) | Azure client, endpoint v2, `graph.microsoft.com` | `Provider.php:483-486` | separate app registration from mail (`OneDriveDriver.php:20`) |
| Dropbox | `GenericProvider` with endpoints inline | `Provider.php:487-492` | `sharing.write` for shareLink |

Credential encryption: single Doctrine type `encrypted_string` (`src/Infrastructure/Doctrine/Type/EncryptedStringType.php:39`, mapped `config/packages/doctrine.yaml`), value = `enc:v1:` + base64(nonce‖`sodium_crypto_secretbox`) with XSalsa20-Poly1305 (`src/Infrastructure/Encryption/Encryptor.php:29,85-110`). Key: env `APP_ENCRYPTION_KEY`, base64 of 32 bytes (`Encryptor.php:31-72`), generated by `frankenphp/generate-secrets.sh` into the `app_secrets` volume `/app/var/secrets` (`compose.yaml:28,34-37`), exposed by `config/bootstrap_generated_secrets.php`. Encrypted columns: mailbox passwords, OAuth refresh/access tokens, `User::$totpSecret` (`docs/internals/security-model.md:54`), every integration credential (`src/Entity/Integration/Integration.php:33`). Config backups re-wrap with a separate cipher (`src/Infrastructure/Backup/ConfigBackupCipher.php`). Public share/booking links store only a SHA-256 digest (`PublicLinkToken.php:82-84`).

## Go mapping, one line each

| PHP shape | Go concern |
|---|---|
| Doctrine jsonb + projected columns | struct with `json.RawMessage` for the JSCalendar/JSContact document + explicit columns (pgx) |
| Tagged iterators (`app.integration_driver`, `app.calendar_sync_driver`) | explicit registry maps, no reflection |
| sabre/vobject (12 files use it) | biggest single gap: need RFC 5545 build/parse + RRULE expander; `emersion/go-ical`, `teambition/rrule-go` cover parts [inferred] |
| sabre VCard | `emersion/go-vcard` [inferred] |
| Symfony Process + `gpg` binary | same pattern works in Go (`os/exec`), keeps binary dependency |
| `sodium_crypto_secretbox` | `golang.org/x/crypto/nacl/secretbox` is byte-compatible [inferred] |
| openpgp 6.x + pkijs in browser | unchanged; React keeps the same JS crypto modules |
| Twig + Turbo + Stimulus calendar/contacts UI | full React rebuild, no port path |

## 5 riskiest for a Go port

1. **sabre/vobject coverage** — 12 files depend on it (`rg -ln 'Sabre\\' src`), incl. the 1,177-line `CalDavEventConverter.php:1` and `RRuleIterator` recurrence expansion (`RecurrenceMaterialiser.php:15`). No Go library matches its quirks (VTIMEZONE handling, `MultiStatusParser`, iTIP building).
2. **CalDAV server** (`src/Controller/CalDav/CalDavController.php:69-353`) — plMail is a DAV *server* for external clients, not only a client. Go has client libraries, not this.
3. **Recurrence materialisation semantics** — bounded horizon `-1y/+2y` (`RecurrenceMaterialiser.php:53-54`) + nightly sweep + per-instance overrides/exclusions (`RecurrenceRuleConverter.php:415,434`). Two implementations of the same rule must agree or occurrences drift.
4. **Client-side crypto parity** — private keys are wrapped in the browser (`assets/crypto/aead.js:116`, HKDF + AES-GCM) and OpenPGP runs on openpgp 6.3.2. Any backend change to the wrapped-key format or the sealed-draft envelope (`SealedDrafts.php:98-170`) breaks existing keyrings irreversibly.
5. **Microsoft Graph** — no official Go SDK parity with `thenetworg/oauth2-azure` + Graph calendar/contacts/file surfaces; calendar sync, contacts sync, and OneDrive all cross the same client. One client rewrite, three features at risk.

Honourable mentions: JMAP draft-vs-RFC calendar shape translation (`IetfCalendarShape.php:37-64`), 10 integration drivers with 4 auth styles, duplicate-merge scoring (`DuplicateFinder.php:76-171`).

## Suggested PR slices [guess]

| Group | Slices | Dev-days each | Notes |
|---|---|---|---|
| Calendar core (store, JSCalendar model, recurrence materialiser + converter, JMAP methods + IETF adapter) | 4 | 3-5 | highest test density to port first |
| Calendar sync (engine + puller/pusher, Google, Graph, CalDAV client, ICS feed, JMAP driver) | 4 | 3-5 | one slice per driver |
| Calendar server surfaces (CalDAV server + REPORT, ICS export/import, share links, booking, invites/iTIP, alerts) | 5 | 2-4 | CalDAV server slice is the outlier: 5-8 d |
| Calendar/booking React UI | 3 | 3-5 | replaces 29 templates + 9 Stimulus controllers |
| Contacts (vCard mapper + JSContact/ContactCard JMAP, address-book sync 4 drivers, autocomplete/harvest, duplicates/merge/undo, CSV import/export) | 5 | 2-4 | |
| Contacts React UI | 2 | 2-4 | replaces 17 templates |
| Files/integrations (contract + registry + token manager + OAuth factory, OAuth drivers x4, WebDAV family x4, Immich + Paperless, picker UI + settings, JMAP x4) | 6 | 2-4 | |
| Crypto (gpg wrapper + keyring, WKD publish + lookup, key servers + publishing, Autocrypt + detection + verify, S/MIME cert store + verify, recipient policy + seal guard, JMAP keys x8, browser crypto retarget) | 7 | 2-5 | browser crypto should port with near-zero change |

Total: **36 slices**, ~110-150 dev-days [guess] for slice B alone.

## Open questions / not verified

- Test-to-feature mapping: counted 203 test files / 58k lines by name filter only; not attributed per service.
- Did not open `src/Jmap/README.md` (831+ lines) for method-contract detail.
- Did not verify whether any crypto service is a placeholder; `rg -i 'TODO|not implemented|stub'` in `src/Service/Crypto` and `src/Jmap/Method/Keys` returned no matches, which I read as "no stubs", not as "everything works".
- Booking/share public pages are unauthenticated routes; rate-limiting and abuse controls not inspected.
