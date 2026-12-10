# SLICE C — Email/query + EmailFilterCompiler (inventaris)

Referensi read-only: `/home/mimin/projects/pl_mail` @ `476bb7f3` (v0.5.0).
Working tree = v0.5.0 + 1 commit (`100d5304`, hanya `.gitignore`) ⇒ `476bb7f3` ≡ HEAD (`git diff --stat 476bb7f3 HEAD` → `1 file changed, .gitignore`).
Acuan: `src/Jmap/Method/Mail/EmailQueryMethod.php` (107 baris), `src/Jmap/Query/EmailQueryRunner.php` (125),
`src/Jmap/Query/EmailFilterCompiler.php` (765), `src/Repository/Mail/Message/MessageJmapRepository.php`.

## 1. Argumen `Email/query`

Urutan validasi = urutan error. Server berhenti di error pertama.

| Arg | Default | Sah | Error | Bukti |
|---|---|---|---|---|
| `accountId` | — | lewat `AccountResolver` | ditangani resolver | `EmailQueryMethod.php:36` |
| `filter` | `null` | object/null | `invalidArguments` `"filter" must be an object or null.` | `:41-45` |
| `sort` | `null` | array/null | `invalidArguments` `"sort" must be an array or null.` | `:47-51` |
| `position` | `0` | int ≥ 0 | `invalidArguments` `"position" must be a non-negative integer.` | `:53-58` |
| `limit` | `null`→500 | int ≥ 0 / null | `invalidArguments` `"limit" must be a non-negative integer or null.` | `:60-64` |
| `limit` clamp | — | `null` atau `>500` ⇒ **500** (`MAX_LIMIT`) | — | `:22`, `:66-68` |
| `collapseThreads` | `false` | bool | `invalidArguments` `"collapseThreads" must be a boolean.` | `:70-74` |
| `anchor` | `null` | **hanya null** | `unsupportedFilter` `Anchor-based paging is not supported; use "position".` | `:76-80` |
| `calculateTotal` | `true` | bool | `invalidArguments` `"calculateTotal" must be a boolean.` | `:82-86` |

Respons (`:89-104`), urutan key persis: `accountId` (string), `queryState`,
`canCalculateChanges: false` (selalu, `:95`), `position`, `ids` (list<string>), `limit`
(nilai **setelah** clamp), `total` (key **tidak ada**, bukan null, saat `calculateTotal:false`, `:100-102`).
`queryState` = `StateManager::stateFor(accountId, Email)` → `(string) latestSequence()` (`State/StateManager.php:208-211`).
`position` negatif **ditolak** walau RFC 8621 mengizinkan (lihat `src/Jmap/README.md:766`).

## 2. Operator filter → SQL

Tree: filter kosong di top-level ⇒ `TRUE` (`EmailFilterCompiler.php:40-57`). Node = operator bila
key `operator` ada (`:65-75`). Kondisi = semua property di-AND jadi **satu grup** (`:109-121`);
kondisi kosong ⇒ `TRUE` (`:117-119`). Property tak dikenal ⇒ `unsupportedFilter`
`Filter condition "%s" is not supported.` (`:171`).

| Operator | SQL | line |
|---|---|---|
| `AND` / `OR` | `(c1 AND c2 …)` / `(c1 OR c2 …)` | `:98-99` |
| `NOT` | `NOT (c1 OR c2 …)` — OR dulu, baru dinegasi | `:100` |
| operator lain | `invalidArguments` `FilterOperator must be AND, OR or NOT.` | `:101` |
| `conditions` kosong/bukan array | `invalidArguments` | `:82-86` |

| Kondisi | Predikat SQL | line |
|---|---|---|
| `inMailbox` | `EXISTS (SELECT 1 FROM message_label ml WHERE ml.message_id=m.id AND ml.label_id=(SELECT lb.label_id FROM label_binding lb WHERE lb.id=:f))` | `:178-192` |
| `inMailboxOtherThan` | `EXISTS (… ml.label_id NOT IN (SELECT lb.label_id FROM label_binding lb WHERE lb.id IN (:f)))`, array param | `:195-217`, tipe `CompiledFilter.php:26-37` |
| `before` / `after` | `m.received_at < :f` / `>= :f` (di-normalisasi UTC) | `:132-133`, `:478-495` |
| `minSize` / `maxSize` | `m.size >= :f` / `m.size < :f` (eksklusif) | `:134-135`, `:498-508` |
| `hasKeyword $seen` | `m.seen_at IS NOT NULL`; `notKeyword` ⇒ `IS NULL` | `:32-35`, `:527-531` |
| `hasKeyword $flagged` | `m.starred_at IS NOT NULL` / `IS NULL` | `:33` |
| `$draft` / `$answered` | `m.flags::jsonb @> :f::jsonb`, param `json_encode([flag])`; negatif ⇒ `NOT …` | `:533-540`, `:544-552` |
| `$pinned` | `PINNED_SQL` / `NOT PINNED_SQL` | `:519-524`; `MessageThreadPinRepository.php:48-51` |
| keyword lain | `unsupportedFilter` `Keyword "%s" is not supported.` | `:550` |
| `hasAttachment true` | `m.has_attachments = TRUE` | `:559` |
| `hasAttachment false` | `COALESCE(m.has_attachments, FALSE) = FALSE` | `:562` |
| `text` | `m.search_vector @@ websearch_to_tsquery('english', :f)` | `:585` |
| `body` | `(m.body_text ILIKE :f OR m.body_html_text ILIKE :f)` | `:141`, `:592-608` |
| `subject` | `m.subject ILIKE :f` | `:142` |
| `from` | `(m.from_address ILIKE :f OR m.from_name ILIKE :f)` | `:143` |
| `fromAddress` | `LOWER(m.from_address) = :f` (param di-lowercase) | `:616-630` |
| `fromDomain` | `LOWER(m.from_address) LIKE :f`, param `'%@'.domain` | `:636-652` |
| `fromAddressPattern` | `COALESCE(LOWER(m.from_address) LIKE :f, FALSE)` | `:658-674` |
| `fromDomainPattern` | `COALESCE(SUBSTRING(LOWER(m.from_address) FROM '@([^@]*)$') LIKE :f, FALSE)` | `:680-692` |
| `subjectPattern` | `COALESCE(m.subject ILIKE :f, FALSE)` | `:696-708` |
| `to` / `cc` / `bcc` | `m.{to,cc,bcc}_addresses::text ILIKE :f` | `:153-155`, `:725-733` |
| `hasLabel` / `notLabel` | `EXISTS (SELECT 1 FROM message_label ml WHERE ml.message_id=m.id AND ml.label_id=:f)` / `NOT ` + itu | `:220-233` |
| `filename` | `EXISTS (SELECT 1 FROM message_part mp WHERE mp.message_id=m.id AND mp.filename ILIKE :f)` | `:359-374` |
| `listId` | `headerValues('list-id', '%v%')` | `:378-390` |
| `header` | `headerValues(canonicalName(n), null)` bila `[name]`; `(…, '%text%')` bila `[name,text]` | `:393-410` |
| `headerPattern` | `headerValues(canonicalName(n), pattern)` | `:414-430` |
| `headerValues` | `EXISTS (SELECT 1 FROM jsonb_array_elements_text(CASE jsonb_typeof(m.headers::jsonb -> :k) WHEN 'array' THEN … WHEN 'string' THEN jsonb_build_array(…) ELSE '[]'::jsonb END) AS hv(value))` + `WHERE hv.value ILIKE :f` | `:453-476` |
| `threadCategory` | `EXISTS (SELECT 1 FROM message_thread mt WHERE mt.id=m.thread_id AND mt.category=:f)` | `:264-290` |
| `threadInboxTab cN` | `EXISTS (… mt.user_category_id=:f)`, `N` via `/^c([1-9][0-9]*)$/` | `:322-330` |
| `threadInboxTab builtin` | `EXISTS (… mt JOIN account ta ON ta.id=mt.account_id JOIN "user" u ON u.id=ta.usr_id WHERE mt.id=m.thread_id AND mt.user_category_id IS NULL AND …)`; `primary` ⇒ `(mt.category=:f OR jsonb_exists(u.category_disabled::jsonb, mt.category))`, tab lain ⇒ `mt.category=:f AND NOT jsonb_exists(u.category_disabled::jsonb, :f)` | `:338-353` |
| nilai kategori di luar enum | `invalidArguments`, pesan menyebut `primary, social, promotions, updates, forums` | `:271-283`, `:332-343`; `src/Domain/Enum/Mail/MessageCategory.php:16-20` |

Mekanik: `escapeLike()` melindungi `\`, `%`, `_` (`:736-739`); `pattern()` = `escapeLike` **dulu**,
lalu `*`→`%` (`:714-721`); parameter selalu `f0, f1, …` (`:757-764`).

## 3. Sort, default, collapseThreads

| property (`SORTABLE`, `EmailQueryRunner.php:26-37`) | ekspresi |
|---|---|
| `receivedAt` / `sentAt` / `size` / `subject` / `from` | `m.received_at` / `m.sent_at` / `m.size` / `m.subject` / `m.from_address` |
| `to` | `m.to_addresses::text` |
| `pinned` (ekstensi plMail) | `(CASE WHEN PINNED_SQL THEN 1 ELSE 0 END)` |
| properti lain | `unsupportedSort` `Cannot sort on "%s".` (`:111-113`) |

- Tiap comparator ⇒ `"%s %s NULLS LAST"`, `isAscending` default `true` (`:115-121`); `m.id DESC` **selalu** ditambahkan (`:123`).
- `sort` null/kosong ⇒ `m.received_at DESC NULLS LAST, m.id DESC` (`:92-95`).
- `collapseThreads` (`MessageJmapRepository.php:60-72`): `SELECT m.id FROM message m WHERE m.id IN (SELECT DISTINCT ON (COALESCE(m.thread_id, -m.id)) m.id FROM message m WHERE <where> ORDER BY COALESCE(m.thread_id, -m.id), <orderBy>) ORDER BY <orderBy>`. `-m.id` untuk pesan tanpa thread.
- `position`/`limit` selalu di SQL (`:74-81`), dan untuk collapse diterapkan ke baris yang sudah dikolaps (`tests/Jmap/Method/Mail/EmailQueryMethodTest.php:43-49`: `position 1` = percakapan kedua).
- `total` (`:99-107`): `COUNT(DISTINCT COALESCE(m.thread_id, -m.id))` bila collapse, `COUNT(*)` bila tidak. WHERE dasar selalu `m.account_id = :accountId` (`:117-127`).

## 4. `search_vector` vs ILIKE/trigram

| Jalur | Bukti |
|---|---|
| **tsvector** hanya `text` (di slice ini) | `EmailFilterCompiler.php:585` |
| Kolom dijaga **trigger** (bukan generated column); bobot A subject, B from_name+from_address, C body, D `plmail_token_parts(...)`; body = `coalesce(body_html_text, body_text)` dipotong `left(…,200000)` | `migrations/Version20261110200000.php:57-89`, `:46` |
| GIN index `idx_message_search_vector`; baris `search_vector IS NULL` dilewati trigger (jalur rebuild) | `Version20260818120000.php:108`, `src/Entity/Mail/Message.php:43`, `Version20261110200000.php:64-66` |
| **Trigram** untuk `subject`, `body_text`, `from_name`, `from_address` | `Version20260811161000.php:53-58` |
| Trigram untuk `body_html_text` | `Version20261105120000.php:99` |
| `fromDomain`/`fromAddressPattern`/`subjectPattern` anchored → tanpa bantuan trigram | `:643`, `:668`, `:704` |
| `to`/`cc`/`bcc` = `::text ILIKE` → **tanpa index** | `:731`; index hanya `Message.php:43-93` |
| `header`/`headerPattern`/`listId` = `jsonb_array_elements_text` + ILIKE → **tanpa index** | `:453-476` |
| `filename` → **tanpa index** (tak ada `#[ORM\Index]` di `MessagePart.php`) | `:369-372` |

## 5. Minimum di Go + tes diferensial

1. Urutan validasi, kode, dan teks error persis §1 (`:41-86`).
2. `limit` clamp 500, key `limit` balik berisi nilai clamp (`:66-68`, `:98`).
3. `position` di-echo apa adanya (`:96`); `total` dihilangkan saat `calculateTotal:false` (`:100-102`).
4. `ids` string, urutan apa adanya (`MessageJmapRepository.php:88-90`); `queryState` = `latestSequence` sebagai string.
5. Sort: default di atas, `NULLS LAST` per kunci, `m.id DESC` penutup (`EmailQueryRunner.php:92-95`, `:121-123`).
6. Collapse: kunci `COALESCE(thread_id, -id)`, window di luar collapse (`MessageJmapRepository.php:60-72`).
7. Semantik filter = Postgres (`websearch_to_tsquery('english')`, jsonb `@>`, `jsonb_array_elements_text`, `SUBSTRING(... FROM '@([^@]*)$')`). Kembar di memori Go akan menyimpang. Negasi aman-NULL: `COALESCE(…, FALSE)` di tiga `*Pattern` dan `hasAttachment false`, supaya pesan tanpa nilai tidak keluar dari kedua sisi (`:644-668`, `:562`).

Tes diferensial termurah = pakai ulang korpus yang sudah ada:
`tests/Domain/Filter/EmailFilterCompilerTest.php:73-200` berisi `kasus → himpunan index korpus`
(subject, from, fromAddress, fromDomain, to, cc, body, hasAttachment, filename, minSize, maxSize,
before, after, hasKeyword, notKeyword, text, listId, 3 pattern, header, headerPattern, `none of:`).

1. Seed satu Postgres dari fixture korpus itu (4 pesan: invoice, standup, sizeless, shipping-alert).
2. Kirim `Email/query` identik ke `/jmap/api` PHP dan ke Go, satu request per baris provider. Bandingkan `ids`, `position`, `total`, `limit` (bukan seluruh body; `queryState` beda wajar).
3. Variasi: `collapseThreads` true/false × `limit` 1/500 × `position` 0/1; lalu matriks sort 7 properti × asc/desc, plus `sort: []` dan tanpa `sort`.

## Temuan

| # | Temuan | Bukti |
|---|---|---|
| 1 | `NOT` = `NOT (c1 OR c2 …)`, bukan negasi per-kondisi; kondisi dalam satu objek di-AND jadi satu grup | `EmailFilterCompiler.php:98-100`, `:117` |
| 2 | `anchor` dan `position` negatif **ditolak** walau RFC mengizinkan — port harus menolak juga | `EmailQueryMethod.php:76-80`, `:53-58`, `src/Jmap/README.md:766` |
| 3 | `total` hilang dari respons saat `calculateTotal:false`, bukan `null` | `EmailQueryMethod.php:100-102` |
| 4 | `$pinned` diterima compiler tapi absen dari `FilterVocabulary::KEYWORDS`; dua permukaan berbeda | `EmailFilterCompiler.php:519-524` vs `src/Domain/Filter/FilterVocabulary.php:147-152` |
| 5 | `text` satu-satunya jalur tsvector; `to`/`cc`/`bcc`/header/filename tanpa index | `:585` vs `:731`, `:453-476`, `:369-372` |
| 6 | `search_vector` trigger-maintained, body dipotong 200k, ada arm `token_parts` di bobot D — Go harus mereproduksi trigger, bukan ekspresi generated | `Version20261110200000.php:57-89` |
| 7 | `threadInboxTab` membaca settings penerima di SQL yang sama (`account`→`"user"`), compiler tetap bebas identitas | `EmailFilterCompiler.php:338-353` |

## Usul slice PR

| Slice | Isi | Hari [guess] |
|---|---|---|
| C1 | Envelope + validasi + sort + collapse + window + `total` | 2 |
| C2 | Filter inti: AND/OR/NOT, `inMailbox*`, `before/after`, `min/maxSize`, keyword, `hasAttachment`, `text`, `body`, `subject`, `from`, `to/cc/bcc` | 3 |
| C3 | Ekstensi: `fromAddress`, `fromDomain`, 3 `*Pattern`, `header`, `headerPattern`, `hasLabel/notLabel`, `filename`, `listId`, `threadCategory`, `threadInboxTab`, `$pinned` | 3 |
| C4 | Harness diferensial (replay provider + matriks sort/collapse) | 2 |

Total 10 hari [guess]. C1∥C2, lalu C3, lalu C4.
