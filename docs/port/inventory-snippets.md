# Slice B — snippet, preview, pelipatan kutipan (plMail → Go/React)

Tujuan: potret snippet/preview/quote-collapse/highlight di plMail (full paritas)
supaya port Go menghasilkan baris daftar dan hasil cari yang sama.
Referensi: `/home/mimin/projects/pl_mail` @ `476bb7f3` (v0.5.0). Read-only.

Catatan: worktree di `100d5304`; `git diff 476bb7f3 HEAD` untuk 6 file slice ini
kosong, jadi nomor baris berlaku untuk kedua commit. Repo Go tidak ada di mesin
ini; tanda [inferred] adalah usul sisi Go.

## 1. Bagaimana `MessageSnippet` menghasilkan 200 karakter

Sumber kolom: `bodyHtmlSafe` lebih dulu, `bodyText` hanya bila hasil HTML kosong
(`MessageSnippet.php:139-153`). `of()` mengambil `bodyHtmlSafe`, `bodyText`,
`category` dari entity (`:116-124`).

| Tahap | Aturan | Bukti |
|---|---|---|
| Panjang | `LENGTH = 200`, potong `mb_substr` di akhir | `MessageSnippet.php:50,288` |
| Cabang HTML | `QuoteCollapser::withoutQuote(bodyHtmlSafe)` lalu `flatten()` | `:139`, `QuoteCollapser.php:124-160` |
| Cabang teks | `withoutTextQuote()` dulu, baru `\r\n`/`\r`/`\n` → `\x1F` | `:151` |
| Blok | tag `br,/p,/div,/tr,/td,/li,/h1-6` → `\x1F` sebelum tag lain dibuang | `:267-271` |
| Tag+entitas | `strip_tags` lalu `html_entity_decode(ENT_QUOTES\|ENT_HTML5,'UTF-8')` | `:273` |
| Whitespace | `/[^\S\x{1F}\x{00A0}]\|\x{00A0}/u` → spasi, lalu `' +'` → satu spasi | `:278-279` |
| Blok lagi | split `\x1F`, `trim`, buang kosong, potong di blok `--` | `:281-284`, `:302-310` |
| Signature | blok yang **persis** `--`; di indeks 0 tidak dipotong | `:90,304-309` |
| Bulk chrome | hanya Promotions/Updates/Social: mulai dari blok pertama ≥40 char **dan** mengandung spasi | `:165-171,338-339` |
| Tanpa prose | tidak ada yang lolos → seluruh blok digabung | `:346` |
| Gabung | blok → satu baris dipisah satu spasi | `:286` |

`withoutTextQuote` (`:186-226`): potong di baris pertama berawalan `>`
(`:194`), mundur melewati baris kosong ke baris atribusi berakhir `:` (`:200-205`),
atau di `^-{2,}\s*(original message|ursprüngliche nachricht|forwarded message)\b`
(`:211`) atau header Outlook `From:|Von:` + `Sent:|Date:|Gesendet:|Datum:` dalam
4 baris berikutnya (`:235-249`). Tidak memotong kalau tidak ada sisa teks (`:225`).

Konsumen panjang lain: template memotong ke 100 char (`templates/_partials/_thread_row.html.twig:137,255`),
JMAP `Email/get` memotong ke 256 (`src/Jmap/Mapper/EmailMapper.php:43,348`).

## 2. `message.preview` dan `preview_key`

| Pertanyaan | Jawaban | Bukti |
|---|---|---|
| Siapa menulis | `ThreadRows` saat baris punya preview kosong/basi, lewat `MessageRepository::storePreviews()` (SQL mentah `UPDATE ... FROM (VALUES …)`) | `src/Service/Mail/ThreadRows.php:369-389`; `MessageRepository.php:587-607` |
| Kapan | setiap render daftar, hanya untuk pesan terbaru tiap thread; satu statement per halaman | `ThreadRows.php:365-389` |
| Tes basi | `preview IS NULL` atau `MessageSnippet::keyFor(category) !== previewKey` | `ThreadRows.php:373` |
| Kunci | `VERSION * 2 + (skipsChrome ? 1 : 0)`, `VERSION = 1` | `MessageSnippet.php:100,111-114` |
| Kapan dihapus | `Message::deriveBodyHtmlText()` (PreFlush) bila salah satu body berubah | `Message.php:1366-1385` (`:1383-1384`) |
| DDL | `preview TEXT NULL`, `preview_key SMALLINT NULL`, tanpa backfill | `migrations/Version20261107120000.php:28-29` |
| Baca | `findPreviews()` ambil `id, preview, previewKey, category, crypto`; body hanya untuk yang basi via `findSnippetBodies()` | `MessageRepository.php:535-563,625-637` |
| Beda dengan snippet | snippet = fungsi murni dari kolom (tidak menyentuh DB); preview = hasil tersimpan, hanya untuk pesan terbaru | `MessageSnippet.php:129`; `Message.php:449-462` |
| Efek samping | `preview` kosong untuk pesan terenkripsi; status kunci dipindah ke `ThreadRow::$encrypted` | `MessageSnippet.php:131-137`; `ThreadRows.php:398-402` |

[inferred] Di Go: kolom `preview`,`preview_key` di tabel `message`, tulis lewat
`UPDATE ... FROM (VALUES ...)` yang sama, dan invalidasi di hook flush body, bukan
di handler daftar.

## 3. `QuoteCollapser` — penanda kutipan dan hasilnya

Masukan: HTML `bodyHtmlSafe` yang sudah disanitasi + image-blocked
(`MessageRenderer.php:120-130`). Parser `\Dom\HTMLDocument::createFromString(...,LIBXML_NOERROR,'UTF-8')`
(`QuoteCollapser.php:162-176`). Atribut `class`,`id`,`blockquote[type]` sudah
hilang, jadi deteksi hanya dari struktur dan teks (`:26-40`).

| Penanda | Syarat tambahan | Bukti |
|---|---|---|
| Atribusi `On … wrote:` / `Le … a écrit :` / `El … escribió:` / `Am … schrieb …:` | harus ada `<blockquote>` di elemen itu, di dalamnya, atau di sibling berikutnya | `:307-315`, `:319-346` |
| `-----Original Message-----` / `Ursprüngliche Nachricht` | — | `:348-354` |
| `---------- Forwarded message` / `Begin forwarded message:` | — | `:357-365` |
| Header Outlook `From:`/`Von:` + `Sent:`/`Date:`/`Gesendet:`/`Datum:` + `To:`/`An:` + `Subject:`/`Betreff:` | keempat label di elemen yang sama | `:368-379` |

Teks pembuka dinormalkan: tag → spasi, decode entitas, `\s+` → satu spasi,
potong 400 char (`:281-305`). Seam = elemen **terluar paling awal** yang cocok
dan tidak punya leluhur yang juga cocok (`:194-219`). Penjaga false-positive:
hanya dilipat kalau ada teks baru sebelum seam (`:178-187,386-420`).

Hasil `collapse()`: `<button type=button data-plmail-quote-toggle aria-expanded=false
aria-label aria-label-show/hide style=…>···</button>` lalu
`<div data-plmail-quote hidden>` berisi seam dan semua sibling sesudahnya
(`:439-465,512-531`); idempoten bila toggle sudah ada (`:96-99`); kembalian
`$body->innerHTML` (`:109`), input utuh bila tak yakin (`:104`, parse gagal `:170`).
Label dari `message.quote.show|hide` (`:514-515`; `translations/messages.en.yaml:2276-2278`,
`messages.de.yaml:2292-2295`). Sebelum wrap, `revealFolded()` membuang
`display:none`/`!important` pada elemen yang punya blockquote atau cocok penanda
kutipan (`:484-509`).

`withoutQuote()` memakai seam yang sama dan membuang seam + sibling, atau
mengembalikan HTML utuh bila tak ada teks baru (`:124-160`). Konsumen UI:
`templates/mail/_frame_script.js:137-190` (klik toggle, tukar label, lapor tinggi
saat menyusut, normalisasi tinggi `documentElement.offsetHeight`).

## 4. `message.body_html_text`

| Aspek | Jawaban | Bukti |
|---|---|---|
| Penulis | `Message::deriveBodyHtmlText()` (`#[PreFlush]`) → `ReadableBody::htmlWordsOf()` | `Message.php:1348-1385` |
| Sumber | `bodyHtmlSafe ?? bodyHtml`; hanya bila tidak ada `bodyText` atau pesan datang dari Graph | `src/Domain/Helper/ReadableBody.php:64-79` |
| Isi | HTML → teks: buang komentar, `<style|script|head|title>` beserta isinya, `br,/p,/div,/tr,/td,/th,/li,/h1-6` → `\n`, `strip_tags`, decode, NBSP/ZWSP/BOM → spasi/`''`, per baris rapatkan spasi, buang baris kosong, gabung `\n` | `ReadableBody.php:116-148` |
| Kenapa kolom sendiri | `bodyText` harus tetap berarti "bagian text/plain yang dikirim pengirim" | `Message.php:417-441` |
| Backfill | `SearchIndexRebuilder` (baris yang `search_vector IS NULL`) dan `HtmlBodyTextBackfillTask` | `src/Service/Search/SearchIndexRebuilder.php:122-132`; `src/Command/Backfill/HtmlBodyTextBackfillTask.php:26` |
| Pemakaian | trigger `search_vector` weight C/D menggantikan `body_text` | `migrations/Version20261105120000.php:78,83`; `Version20261110200000.php:45` (cap 200.000 char) |
| Indeks | GIN trigram untuk pass substring | `migrations/Version20261105120000.php:99`; `Message.php:99` |

## 5. Ranking dan highlight pencarian — yang wajib diport

| Wajib | Detail | Bukti |
|---|---|---|
| Opsi `ts_headline` persis | `StartSel=\x02, StopSel=\x03, MaxWords=24, MinWords=8, ShortWord=0, MaxFragments=1, FragmentDelimiter=" … "` | `SearchHighlighter.php:60-82` |
| Escape sebelum swap | `htmlspecialchars(oneLine(x), ENT_QUOTES\|ENT_SUBSTITUTE\|ENT_HTML5,'UTF-8')`, lalu `\x02…\x03` → `<mark>…</mark>` hanya pasangan seimbang, sisa sentinel dibuang | `:155-180` |
| Nol hit → null | `str_contains($headline, "\x02")` gagal ⇒ tidak ada snippet, baris pakai preview biasa | `:145-153,293-297` |
| Re-cut sekitar mark | sentinel pertama jadi anchor, jendela 8 kata sebelum + 16 sesudah, batas 200 char/sisi, elipsis `…` di sisi yang terpotong | `:253-268,509-556` |
| Fallback substring | `ts_headline` tidak menandai (token gabungan/URL): tokenisasi mirip `websearch_to_tsquery` (frasa `"…"` satu term, term `-` dibuang, min 3 char, dedup case-insensitive), anchor kemunculan paling awal, tandai semua kemunculan dalam jendela, overlap → span lebih awal | `:378-416,424-467,469-500,572-620` |
| Normalisasi satu baris | `\s` + NBSP → spasi, trim | `:625-632` |
| Subject hanya bila identik | `withoutMarkers(marked) === $thread->subject`, kalau tidak null | `SearchResultHighlights.php:293-311` |
| Cakupan | maks 5 pesan/thread, terbaru dulu; satu query headline per akun per halaman; `body_text` hanya untuk yang tak tertandai | `SearchResultHighlights.php:85,106-166,179-219`; `MessageJmapRepository.php:145,222` |
| Jalur web | `SearchController` panggil `forPage()` lalu kirim `highlights` ke template | `src/Controller/Mail/SearchController.php:169,229` |
| Template | `highlight.snippet` menggantikan snippet **tanpa** `|slice` (dipotong CSS), `highlight.subject` hanya untuk teks, bukan `aria-label` | `_thread_row.html.twig:298-304,836` |
| Jalur JMAP | `SearchSnippet/get`: `MAX_OBJECTS=500`, filter tanpa free text → `subject/preview` null, `rawTextsFor()` ambil `body_text` untuk yang tak tertandai, `toHtml()` mengembalikan string (bukan `Markup`) | `src/Jmap/Method/Mail/SearchSnippetGetMethod.php:92,128-141,155-200,228` |
| Ranking (bukan highlight) | `ts_rank` weight A subject, B from_name/from_address, C body, D token-parts `simple`; `Relevance` pakai `MAX(ts_rank)`, `GREATEST(...)` untuk multi-arm | `migrations/Version20261105120000.php:72-84`; `src/Repository/Mail/MessageThread/MessageThreadSearchRepository.php:854,871,1116-1118` |

[inferred] Di Go: butuh porter DOM HTML5 (mis. `golang.org/x/net/html`) untuk
`QuoteCollapser`, kolom `body_html_text` + trigger tetap di Postgres (jangan
dipindah ke Go), dan `ts_headline` tetap di SQL. Sentinel STX/ETX harus sama
persis, kalau tidak highlight hilang tanpa error.

## Temuan (6 teratas)

| # | Temuan | Bukti |
|---|---|---|
| 1 | Preview tersimpan tanpa backfill: backfill tabel kosong, semua pemakaian pertama memicu hitung ulang. Porter harus meniru jalur "hitung saat miss" (`preview_key` = versi×2 + flag chrome). | `migrations/Version20261107120000.php:28-29`; `ThreadRows.php:373`; `MessageSnippet.php:111-114` |
| 2 | Panjang preview berbeda di tiga tempat: 200 (sumber), 100 (template), 256 (JMAP `Email/get`). Salah satu saja berbeda → baris daftar tidak sama. | `MessageSnippet.php:50`; `_thread_row.html.twig:137,255`; `EmailMapper.php:43,348` |
| 3 | `QuoteCollapser` punya dua pemakai dengan seam yang wajib identik (lipat tampilan dan preview daftar); duplikasi logika di Go akan membuat baris menampilkan teks yang di tampilan sudah terlipat. | `QuoteCollapser.php:116-121,124-160`; `MessageSnippet.php:139` |
| 4 | Highlight bergantung pada sentinel `\x02/\x03` + opsi `ts_headline` sebagai satu keputusan; salah satu berubah → `<mark>` hilang tanpa error. `ShortWord=0` wajib untuk subject. | `SearchHighlighter.php:60-82,151,174-180` |
| 5 | Fallback substring bukan fitur tambahan: pass index weight-D + substring menemukan baris yang `ts_headline` tidak bisa tandai. Tanpa fallback, hasil cari tampak "tidak ter-highlight". | `SearchHighlighter.php:378-416`; `migrations/Version20261105120000.php:83` |
| 6 | Deteksi kutipan bergantung pada hilangnya `class`/`id`/`blockquote[type]` oleh sanitizer, jadi porter Go tidak boleh melonggarkan sanitizer sebelum deteksi berjalan; urutannya sanitasi → blokir gambar → collapse. | `QuoteCollapser.php:26-40`; `MessageRenderer.php:125-127` |

## Usul slice PR dan perkiraan

| Slice | Isi | Hari [guess] |
|---|---|---|
| B1 | `MessageSnippet` + `QuoteCollapser` DOM (paritas baris daftar) + tes fixture PHP vs Go | 3 |
| B2 | `preview`/`preview_key`: DDL, tulis/kunci/basi, invalidasi | 1 |
| B3 | `body_html_text`: hook derive + backfill + trigger tetap di SQL | 1 |
| B4 | `SearchHighlighter` (sentinel, tightened, fallback) + `SearchResultHighlights` + JMAP `SearchSnippet/get` | 3 |
| B5 | Toggle kutipan di UI React + `_frame_script.js` (label, tinggi, `offsetHeight`) | 1,5 |

Total ≈ 9,5 hari [guess] untuk slice B, 5 PR.

Belum diverifikasi: tidak ada eksekusi PHPUnit atau aplikasi; semua klaim dari
membaca file. Parse tree `\Dom\HTMLDocument` di Go perlu prototipe DOM terpisah.
