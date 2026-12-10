package mailparse

import (
	"strings"

	"golang.org/x/net/html"
)

// PreviewLength is how many characters message.preview holds.
//
// It is MessageSnippet::LENGTH in the reference (src/Service/Mail/
// MessageSnippet.php:49-50): "enough for the widest row; the template truncates
// for narrower ones". The width is a storage width, not a display width.
const PreviewLength = 200

// PreviewRulesKey is the value this port writes to message.preview_key.
//
// The reference derives it from its rules alone (MessageSnippet::keyFor,
// src/Service/Mail/MessageSnippet.php:111-114): VERSION * 2 plus one when bulk
// mail may skip its chrome. VERSION is 1 there, so a person's mail keys to 2 and
// promotions, updates and social mail key to 3.
//
// The chrome skip is not ported yet, and the category is not known at ingest, so
// every row is keyed 2: the value a reader of the list has to compute to decide
// a stored preview is still good. Raise this together with any change to
// Preview, and raise it to 3 for a category once the chrome skip lands.
const PreviewRulesKey int16 = 2

// Preview makes the one line of text the list shows under a subject.
//
// Three rules, all from the reference's MessageSnippet:
//
//   - The reply history goes first. A reply is mostly the mail it answers, so a
//     preview of the whole body previews the quote (MessageSnippet.php:31-36).
//     The cut is the first line that starts with ">", which is the plain-text
//     seam withoutTextQuote looks for (MessageSnippet.php:186-226). Nothing is
//     cut when nothing would be left: a body that is all quote still previews as
//     itself rather than coming back empty.
//   - Whitespace collapses to single spaces, non-breaking ones included,
//     because mail is full of them and a run of them reads as a gap
//     (MessageSnippet.php:275-279).
//   - It takes at most limit characters (as characters, not bytes) and does not
//     cut the last word. The reference cuts mid-word with mb_substr
//     (MessageSnippet.php:288); this port prefers a whole last word because the
//     fragment "an die Buchha" in a list row reads as broken text.
//
// Not ported here: the attribution line above the quote that ends in ":"
// (MessageSnippet.php:197-206), the Outlook header block (:211-216), the
// signature delimiter (:302) and the bulk-mail chrome skip (:165-171). Each
// changes which line the row shows, so each is its own slice.
func Preview(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	line := collapseSpace(withoutQuote(text))

	runes := []rune(line)
	if len(runes) <= limit {
		return line
	}

	cut := strings.TrimSpace(string(runes[:limit]))
	// Back up to the last word boundary, unless the whole piece is one word.
	if i := strings.LastIndex(cut, " "); i > 0 {
		cut = strings.TrimSpace(cut[:i])
	}
	return cut
}

// withoutQuote drops the reply history: everything from the first line that
// starts with ">" on. Leading whitespace is ignored when looking for that line,
// as the reference does with trim (MessageSnippet.php:191-195).
func withoutQuote(text string) string {
	lines := strings.Split(strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n"), "\n")

	for i, line := range lines {
		if !strings.HasPrefix(strings.TrimSpace(line), ">") {
			continue
		}
		// All quote and nothing before it: keep the text rather than lose it.
		if kept := strings.Join(lines[:i], "\n"); strings.TrimSpace(kept) != "" {
			return kept
		}
		return text
	}
	return text
}

// collapseSpace folds every run of whitespace into one space and trims the ends.
//
// strings.Fields splits on unicode space, which includes the non-breaking space
// that HTML senders write between every other word.
func collapseSpace(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// TextFromHTML is the readable text of an HTML body, one line per block.
//
// Only for messages that carry no text part at all: the reference previews the
// rendered body when there is one (MessageSnippet.php:15-26), and stripping tags
// here is the flat equivalent. Block boundaries become newlines so the last word
// of one paragraph does not run into the first of the next — "Hallo
// PaulWie geht es dir" is the shape of that mistake, and the reference makes the
// same substitution before stripping tags (MessageSnippet.php:267-271).
//
// The content of script and style is dropped: it is not text a reader sees, and
// the reference never sees it either because it previews the sanitised copy,
// which has none.
func TextFromHTML(input string) string {
	if strings.TrimSpace(input) == "" {
		return ""
	}

	var b strings.Builder
	z := html.NewTokenizer(strings.NewReader(input))
	skipping := 0

	for {
		tt := z.Next()
		switch tt {
		case html.ErrorToken:
			return b.String()
		case html.TextToken:
			if skipping == 0 {
				b.WriteString(html.UnescapeString(string(z.Text())))
			}
		case html.StartTagToken, html.SelfClosingTagToken, html.EndTagToken:
			name, _ := z.TagName()
			tag := string(name)
			if tag == "script" || tag == "style" {
				// <script/> self-closes and never opens a run to close.
				if tt == html.StartTagToken {
					skipping++
				} else if skipping > 0 {
					skipping--
				}
				continue
			}
			if blockTags[tag] {
				b.WriteString("\n")
			}
		}
	}
}

// blockTags end a visual line. Same list the reference turns into a separator
// (MessageSnippet.php:268).
var blockTags = map[string]bool{
	"br": true, "p": true, "div": true, "tr": true, "td": true, "li": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
}
