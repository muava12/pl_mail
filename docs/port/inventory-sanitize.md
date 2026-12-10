# SLICE A — sanitasi HTML badan pesan + `body_html_safe`

Referensi: `/home/mimin/projects/pl_mail` @ `476bb7f3` (v0.5.0). Working tree `main` = `100d5304`, beda hanya `.gitignore` (`git diff --stat 476bb7f3 HEAD`), jadi nomor baris valid untuk v0.5.0.
Tidak ada `vendor/` dan PHPUnit tidak dijalankan. Semua klaim di bawah dari file sumber, bukan dari hasil test.

## 1. Di mana dan kapan `body_html_safe` diisi

| # | Penulis | Kapan | Bukti |
|---|---|---|---|
| 1 | Kolom entity `TEXT nullable`, default `null` | definisi skema | `src/Entity/Mail/Message.php:414-415` |
| 2 | `MailBodySanitizer::sanitize()` — satu-satunya penulis isi | ingest + draft + dekripsi | `src/Service/Mail/MailBodySanitizer.php:105-141` (tulis di `:140`) |
| 3 | Ingest semua jalur (IMAP/Gmail/Graph) lewat satu pipeline | setelah `persist`+`flush`, karena `cid:` butuh id `MessagePart` | `src/Service/Mail/PostIngestPipeline.php:113`; prasyarat di docblock `:75-83` |
| 4 | Autosave/simpan draft jSMAP | `sanitizeComposedBody` dulu, lalu `sanitize` | `src/Service/Mail/DraftPersister.php:171`, `:174` |
| 5 | Mail terenkripsi yang didekripsi | setelah dekripsi, tulis ulang salinan aman | `src/Service/Crypto/DecryptedMail.php:138` |
| 6 | Dikosongkan saat disegel / draft disegel | `null` = tidak ada HTML yang boleh dirender | `src/Service/Crypto/SealedDrafts.php:258`, `src/Service/Crypto/DecryptedMail.php:173` |
| 7 | 11 task backfill memanggil `sanitize()` ulang | offline, sekali jalan per task | `src/Command/Backfill/SafeHtmlBackfillTask.php:88`, `SafeHtmlCharsetBackfillTask.php:104`, `SafeHtmlTableLinkBackfillTask.php:100`, `SafeHtmlMediaQueryBackfillTask.php:97`, `SafeHtmlHiddenCardBackfillTask.php:100`, `SafeHtmlConditionalCommentBackfillTask.php:100`, `SafeHtmlUnknownElementBackfillTask.php:113`, `SafeHtmlXhtmlNamespaceBackfillTask.php:99`, `SafeHtmlAbsolutePositionBackfillTask.php:100`, `MisfiledBodyBackfillTask.php:223`, `RepeatedHeaderBackfillTask.php:193` |
| 8 | Fixture test menulis langsung | hanya test | `src/Command/Test/SeedRenderingCommand.php:434` |

Urutan enam langkah di `sanitize()`, semuanya sebelum satu baris ditulis:

| Langkah | Fungsi | Bukti |
|---|---|---|
| 0 | `null`/kosong → `bodyHtmlSafe = null`, selesai | `MailBodySanitizer.php:107-112` |
| 1 | `<meta charset=…>` dipaksa `utf-8` (hanya kalau input valid UTF-8) | `MailBodySanitizer.php:124`; regex `src/Domain/Helper/CharsetHelper.php:244`, `:253`, `:281-296` |
| 2 | `cid:` → `/mail/attachment/{id}` (path absolut) | `MailBodySanitizer.php:125`, `:281-316` |
| 3 | CSS `<style>` di-inline ke atribut `style` | `MailBodySanitizer.php:126`, `:318-338` |
| 4 | `<style>`/`<title>` dibuang dari dokumen | `MailBodySanitizer.php:138`, `:452-472` |
| 5 | Symfony `HtmlSanitizer` dengan allow-list (varian compose bila `DRAFT`) | `MailBodySanitizer.php:134-138` |
| 6 | simpan | `MailBodySanitizer.php:140` |

`bodyHtml` mentah tetap disimpan; `bodyHtmlSafe` adalah turunan (`docs/internals/mail-ingest.md:172`, `:570`).

## 2. Aturan sanitasi persis

Sumber tunggal: `MailBodySanitizer::allowList()` `MailBodySanitizer.php:507-574`. Semantik aksi dari enum library: `Drop` = buang elemen+isi, `Block` = buang elemen, anak dipertahankan (unwrap), `Allow` = pertahankan (`HtmlSanitizerAction.php:16-30`, rilis 8.1; versi terpasang `symfony/html-sanitizer v8.1.11` per `composer.lock`).

| Aturan | Nilai | Bukti |
|---|---|---|
| Baseline | `allowSafeElements()`: 111 elemen body + `head`, `title`; atribut = 169 atribut W3C "safe" pada setiap elemen yang diizinkan | `MailBodySanitizer.php:509`; daftar `W3CReference::BODY_ELEMENTS`/`ATTRIBUTES` |
| Aksi default untuk elemen tak bernama | `Block` (unwrap, isi tetap) — bukan Drop | `MailBodySanitizer.php:515` (+alasan `:511-515`) |
| Drop penuh (isi ikut hilang) | `head`, `title`, `style`, `script`, `iframe`, `object`, `embed`, `xml`, `template`, `noscript`, `noembed`, `noframes`, `textarea`, `select` | `:518-532`, `:540-541` |
| Block/unwrap eksplisit | `form` — kartu produk di dalamnya harus tetap tampil | `:539` (+`:534-538`) |
| `img` | hanya `src, alt, title, width, height, style` (daftar ini MENGGANTIKAN atribut baseline, `allowElement()` menimpa, `HtmlSanitizerConfig.php:289-304`) | `:543` |
| `a` | hanya `href, title, style` | `:545` |
| `a` dipaksa | `target="_blank"`, `rel="noopener noreferrer"` (ditimpa, bukan ditambah) | `:546-547` |
| Atribut presentasional di semua elemen | `bgcolor, align, valign, width, height` | `:549-553` |
| `style` di semua elemen | diizinkan; isinya difilter `EscapingStyleAttributeSanitizer` | `:558`, `:572` |
| `class`/`id` | TIDAK diizinkan (sengaja, paritas Gmail + tabrakan CSS app) | `:554-557` |
| Skema link | `https, http, mailto, tel` + relatif diizinkan | `:561-562` |
| Skema media | `https, http, data` + relatif diizinkan | `:563-564` |
| URL relatif | hanya `^/mail/attachment/\d+$`, fragmen `#…`, dan kosong; selain itu atribut dibuang; di `style` tiap `url(...)` non-allow jadi `none` | `RelativeUrlAttributeSanitizer.php:35-71` |
| `style` dibersihkan | buang deklarasi `position: fixed|sticky|absolute` di mana pun; `z-index` hanya dibuang saat `composing: true`; komentar/whitespace/case dinormalkan sebelum cek | `EscapingStyleAttributeSanitizer.php:53-90` |
| Batas input | `withMaxInputLength(2_000_000)`; library memotong dengan `substr()` (byte) | `MailBodySanitizer.php:43`, `:573`; `HtmlSanitizer.php:57` |
| Varian draft | `buildComposeSanitizer()`: allow-list + 11 `data-*` marker + `EscapingStyleAttributeSanitizer(composing: true)` + media scheme `cid` | `MailBodySanitizer.php:478-503`; daftar marker `:62-103` |
| Varian signature | `sanitizeFragment()`: allow-list biasa, tanpa cid, tanpa inlining, hasil `trim()` | `:163-171` |
| Varian body composed | `sanitizeComposedBody()`: `unfoldQuotes()` → sanitizer compose → `restoreCidReferences()`; hasil `trim()` | `:204-213`, `unfoldQuotes` `:228-283`, `restoreCidReferences` `:285-320` |
| `restoreCidReferences` | `&#64;` di dalam `cid:` dikembalikan hanya bila hasil decode lolos `^cid:[^"'<>\s&]+$` | `:303-317` |
| Komentar HTML | dibuang oleh inliner sebelum sanitasi | `Html5CssInliner.php:262-275` |

## 3. Inlining CSS dan urutannya

| Fakta | Bukti |
|---|---|
| Inlining = langkah 3, SEBELUM sanitasi; sanitasi adalah satu-satunya yang menulis DB | `MailBodySanitizer.php:124-138` |
| Parse pakai parser HTML5 (`Dom\HTMLDocument`), lalu dokumen diserahkan ke `DOMDocument` sebagai XML agar libxml HTML4 tidak menyarangkan ulang `<a><table>` | `Html5CssInliner.php:97-139` |
| Komentar dibuang dari pohon sebelum handover (XML menolak `--`; conditional comment Outlook jadi teks `#175`) | `Html5CssInliner.php:262-275` |
| Setiap `<form>` diganti `<div>` (membawa `id/class/style`) sebelum selector dicocokkan | `Html5CssInliner.php:200-232` |
| `@media(foo)` minified ditulis ulang jadi `@media foo` (kalau tidak, seluruh blok di-inline `#` issue) | `Html5CssInliner.php:52-90` |
| Override `!important` stylesheet atas inline style non-important (cascade yang library aslinya tidak lakukan) | `Html5CssInliner.php:141-197` |
| Gagal total inlining → log warning + sanitasi HTML mentah (badan tidak hilang) | `MailBodySanitizer.php:318-338` |
| `<style>`/`<title>` dihapus SETELAH inlining; alasannya library mengabaikan `dropElement()` untuk elemen `<head>` dan `Block` akan menampilkan stylesheet sebagai teks | `MailBodySanitizer.php:452-472`; `:515` |

## 4. `cid:` vs remote: tiga peran berbeda

| Peran | Kapan | Yang menghasilkan | Bukti |
|---|---|---|---|
| Resolusi `cid:` milik sendiri | ingest | `cid:x@y` → `/mail/attachment/{partId}`; regex `/cid:([^"\'\)\s>]+)/i`, key lowercase, hanya `MessagePart` yang punya `contentId`; tanpa part → tetap `cid:` | `MailBodySanitizer.php:281-316` |
| Kebalikannya (compose) | simpan draft | `data-cid` menentukan `src="cid:…"` di badan tersimpan (`toCid`), dan kembali ke route attachment saat dirender ke editor (`toDisplay`) | `InlineImageRewriter.php:40-77` |
| Tanda tangan lampiran inline | render | `/mail/attachment/{id}` hanya untuk part milik pesan itu dan bertipe inline; URL `app_mail_inline_attachment?id&e&s`, HMAC `sha256("inline-attachment:{id}:{expires}")` 32 hex, expiry = akhir hari UTC+2 hari, jadi link hidup 1-2 hari | `InlineAttachmentLinker.php:53-84`; `InlineAttachmentSigner.php:63-97` |
| Deteksi part inline | ingest | part dianggap inline HANYA bila `bodyHtml` mereferensikan `cid:`-nya (`/cid:\s*<cid>\b/i`) | `InlineAttachmentDetector.php:30-49` |
| Blokir/proxy remote | render | `img[src]`, `srcset` di `img`+`source`, dan `url()` di `style`; http dinaikkan ke https di sini, satu-satunya tempat | `RemoteContentBlocker.php:83-135`, `:283-341`, `:407-455`, `:477-505` |
| Proxy gambar bertanda tangan | render | `proxyUrl()` = path proxy + `?u=…&s=…`, HMAC `sha256(url)` 32 hex; tanda tangan = integritas, BUKAN anti-SSRF (itu `ImageProxyFetcher`) | `ImageProxySigner.php:38-68`; alasan `:12-25` |
| Posisi di rantai render | render | `inlineImages->link()` → `blocker->rewrite()` → `QuoteCollapser` → `PageBackground` | `MessageRenderer.php:125-141` |
| Default saat blokir | render | `src` diganti placeholder (`data:image/gif` 1×1, atau SVG viewBox dari `width`/`height`), URL proxy asli diparkir di `data-plmail-src`, `data-plmail-blocked="1"`, `alt` fallback ke host | `RemoteContentBlocker.php:310-341`, `:344-370` |
| Gagal parse | render | fail CLOSED: `strip_tags()` | `RemoteContentBlocker.php:97-110` |

Konsekuensi paritas: `bodyHtmlSafe` TIDAK berisi URL gambar remote yang sudah diproxy, dan TIDAK berisi tanda tangan lampiran. Dua hal itu hanya ada di render (`MessageRenderer.php:125`).

## 5. Yang Go harus hasilkan

Bentuk yang harus identik adalah **HTML hasil serialisasi**, bukan byte sumber. Byte-identik tidak realistis lintas serializer; target yang bisa diuji: pohon DOM ekuivalen + golden file dari test PHP yang sudah ada.

| Kewajiban Go | Detail | Pustaka / cara [inferred] |
|---|---|---|
| Truncate input | potong 2.000.000 byte sebelum parse (substr byte, bisa memotong rune) | `MailBodySanitizer.php:43`; `[]byte(html)[:n]` |
| Retag charset | regex `<meta …>` + `charset=` → `utf-8`, hanya bila input valid UTF-8 | `CharsetHelper.php:244`, `:253`, `:281`; `regexp` + `utf8.ValidString` |
| Resolve cid | regex sama, key lowercase, sisa `cid:` dipertahankan | `MailBodySanitizer.php:298-313`; `regexp.ReplaceAllStringFunc` |
| Inline CSS | parse HTML5, buang komentar, `<form>`→`<div>`, selector match, cascade dengan `!important`, respell `@media` | belum ada padanan 1:1; kandidat `github.com/vanng822/go-premailer` (port premailer, pakai `cascadia`) atau tulis sendiri di atas `cascadia` + `x/net/html` [inferred] |
| Buang `<style>`/`<title>` | setelah inlining | `x/net/html` walk [inferred] |
| Allow-list | 111 elemen body + atribut 169 → tabel konfigurasi yang ditulis manual, bukan "kebijakan pintar" | `github.com/microcosm-cc/bluemonday` bisa untuk allow-list kasar, tapi semantik `Block`(unwrap) vs `Drop` harus dipetakan sendiri, dan tidak ada hook setara `AttributeSanitizerInterface` [inferred] |
| Aksi default | unwrap elemen tak bernama, isi tetap | `bluemonday` tidak punya mode ini; implementasi di walk sendiri [inferred] |
| `a` dipaksa | `target=_blank`, `rel=noopener noreferrer` (overwrite) | `bluemonday.RequireNoFollowOnLinks` tidak sama; tulis manual [inferred] |
| Filter `style` | buang `position:fixed/sticky/absolute`, `z-index` saat composing | fungsi Go sendiri, port regex `EscapingStyleAttributeSanitizer.php:57-90` |
| Filter URL relatif | hanya `/mail/attachment/\d+`, `#…`, kosong; di `style` → `none` | fungsi Go sendiri dari `RelativeUrlAttributeSanitizer.php:51-71` |
| Varian | 4 pintu: mail, draft(+11 `data-*`, +skema `cid`, +`z-index`), fragment, composed(+unfold+restoreCid) | `MailBodySanitizer.php:105`, `:163`, `:204`, `:478` |
| Simpan | `body_html_safe TEXT NULL`, `null` bila input null/kosong | `Message.php:414-415`, `MailBodySanitizer.php:107-112` |

Peringatan paritas yang mudah hilang saat port:
1. Symfony memotong input dengan `substr` byte, bukan rune (`HtmlSanitizer.php:57`).
2. `allowSafeElements()` mengizinkan 169 atribut pada SEMUA elemen yang diizinkan; `img` dan `a` lalu menimpanya dengan daftar pendek (`MailBodySanitizer.php:543`, `:545`). Port yang memakai "atribut aman per elemen" akan beda hasil.
3. `defaultAction(Block)` = unwrap, bukan drop. Salah di sini membuat badan Nayax/mail ber-`<message>` kosong (komentar `:511-515`).
4. `template` masuk allow-list safe, tapi `dropElement('template')` menang karena urutan (`:509` vs `:529`).
5. Entitas: sanitizer meng-encode `@` jadi `&#64;`, karena itu `restoreCidReferences()` ada (`:285-320`).
6. `style` yang kosong setelah filter: atribut dibiarkan kosong, bukan dihapus (`EscapingStyleAttributeSanitizer.php:53-66`).

Korpus uji paritas yang sudah ada di repo (jadikan golden file Go):
`tests/Service/Mail/RelativeUrlsInMailTest.php:33-37`, `EscapingStylesInMailTest.php:37-91`, `FormsInMailTest.php:81-86`, `TableInsideLinkTest.php`, `UnknownElementsInMailTest.php`, `ConditionalCommentsInMailTest.php`, `ComposedQuoteUnfoldTest.php`, `RemoteContentBlockerTest.php`, `InlineAttachmentLinkerTest.php`, `Html5CssInlinerTest.php`, `ImageProxySignerTest.php`.

## Usul pemecahan PR + perkiraan

Slice A sendiri = 3 PR, 6-8 hari [guess]:

| PR | Isi | Hari [guess] |
|---|---|---|
| A1 | tabel aturan + 4 varian sanitizer + filter `style`/URL relatif + unit test dari golden PHP | 3 |
| A2 | CSS inliner (parse HTML5, komentar, form→div, cascade `!important`, `@media`) | 2-3 |
| A3 | render pipeline: cid→attachment+HMAC, RemoteContentBlocker, proxy signer, `srcset`, placeholder | 2 |

Port penuh plMail: 12-16 slice, 60-90 hari [guess].

## Yang tidak diverifikasi

- Tidak ada `vendor/`, jadi PHPUnit tidak dijalankan; semua perilaku library dibaca dari sumber rilis 8.1 di GitHub, bukan dari paket terpasang.
- Daftar 111 elemen / 169 atribut dihitung dari `W3CReference.php` rilis 8.1; cocokkan ulang dengan `composer.lock` saat vendor tersedia.
- Tidak ada kode Go di mesin ini, jadi semua pustaka Go berlabel [inferred] dan belum diuji kompilasi.
