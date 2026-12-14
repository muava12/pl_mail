// Quote collapsing for the read side.
//
// The reference collapses a trailing reply history behind a "show quoted text"
// toggle at render time, not at ingest (QuoteCollapser.php:12-32), so a body
// already in the database collapses without a backfill and body_html_safe stays
// the full content. The toggle itself lives in the reader's script; this file
// only restructures markup and never adds a script or an event handler.
//
// Detection is conservative: a quote left visible is harmless, hiding the
// sender's own text is not. After sanitising, class, id and blockquote[type] are
// gone, so the signals are structure (<blockquote>) and leading text
// (attribution lines, "Original Message", forwarded dividers, Outlook header
// blocks).
package render

import (
	"regexp"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// QuoteButtonStyle is inlined because the frame is an opaque origin the app
// cannot style from outside. It reads as a quiet pill, like the reference's.
const QuoteButtonStyle = "display:inline-block;margin:0.4em 0;padding:0.05em 0.6em;" +
	"font:inherit;font-size:0.85em;line-height:1.5;letter-spacing:0.08em;" +
	"color:#6b7280;background:transparent;border:1px solid #d1d5db;" +
	"border-radius:9999px;cursor:pointer;user-select:none;"

var (
	attributionLine = regexp.MustCompile(`(?is)^(on\b.{1,240}?\bwrote\s*:|le\b.{1,240}?\ba\s+écrit\s*:|el\b.{1,240}?\bescribió\s*:|am\b.{1,240}?\bschrieb\b.{0,160}?:)`)
	originalDivider = regexp.MustCompile(`(?is)^-{2,}\s*(original message|ursprüngliche nachricht)\b`)
	forwardedOne    = regexp.MustCompile(`(?is)^-{2,}\s*forwarded message\b`)
	forwardedTwo    = regexp.MustCompile(`(?is)^begin forwarded message\s*:`)
	fromLine        = regexp.MustCompile(`(?is)^(from|von)\s*:`)
	sentLine        = regexp.MustCompile(`(?is)\b(sent|date|gesendet|datum)\s*:`)
	toLine          = regexp.MustCompile(`(?is)\b(to|an)\s*:`)
	subjectLine     = regexp.MustCompile(`(?is)\b(subject|betreff)\s*:`)
	anyTag          = regexp.MustCompile(`<[^>]+>`)
	whitespace      = regexp.MustCompile(`\s+`)
)

// Collapse wraps a trailing reply history behind a toggle button. It returns the
// input unchanged when nothing is confidently detected, when the body already
// carries a toggle, or when there is no new text before the quote.
func Collapse(body string) string {
	root, err := parseFragment(body)
	if err != nil {
		return body
	}
	if findAttr(root, "data-plmail-quote-toggle") != nil {
		return body
	}

	boundary := seam(root)
	if boundary == nil {
		return body
	}

	wrapQuote(root, boundary)
	return renderChildren(root)
}

// WithoutQuote removes the reply history. The preview line and the toggle must
// agree on where the quote starts, or a row would preview text that opening the
// mail shows folded away.
func WithoutQuote(body string) string {
	root, err := parseFragment(body)
	if err != nil {
		return body
	}

	boundary := seam(root)
	if boundary == nil {
		return body
	}

	parent := boundary.Parent
	for node := boundary; node != nil; {
		next := node.NextSibling
		parent.RemoveChild(node)
		node = next
	}
	return renderChildren(root)
}

// Split cuts the body at the seam Collapse wraps, and answers the new text and
// the folded reply history as two fragments.
//
// The reader draws the two separately: the new text on the page, the history
// behind a toggle the browser opens without a reload. Same detection as
// Collapse, so a body that shows no toggle shows no cut either — the whole body
// is the new text and the history is empty.
func Split(body string) (newText, history string) {
	root, err := parseFragment(body)
	if err != nil {
		return body, ""
	}

	boundary := seam(root)
	if boundary == nil {
		return body, ""
	}

	// The history is the boundary's subtree plus every sibling after it: the
	// quote is one run to the end of the body, which is what a trailing reply
	// history is.
	parent := boundary.Parent
	var quoted strings.Builder
	for node := boundary; node != nil; {
		next := node.NextSibling
		parent.RemoveChild(node)
		_ = html.Render(&quoted, node)
		node = next
	}

	return renderChildren(root), quoted.String()
}

// seam is the top of the reply history, but only when real new text precedes it.
func seam(root *html.Node) *html.Node {
	candidates := candidatesOf(root)
	if len(candidates) == 0 {
		return nil
	}

	// Document order, so the first candidate with no candidate ancestor is the
	// outermost-earliest one: the top of the reply history.
	var boundary *html.Node
	for _, candidate := range candidates {
		if !hasAncestorIn(candidate, candidates) {
			boundary = candidate
			break
		}
	}
	if boundary == nil {
		return nil
	}
	if strings.TrimSpace(textBefore(root, boundary)) == "" {
		return nil
	}
	return boundary
}

func candidatesOf(root *html.Node) []*html.Node {
	var out []*html.Node
	walk(root, func(node *html.Node) {
		if node.Type != html.ElementNode || node == root {
			return
		}
		if isQuoteStart(node) {
			out = append(out, node)
		}
	})
	return out
}

// isQuoteStart judges an element on its leading text, plus for the attribution
// family a structural check that a quote body is actually attached: "On … wrote:"
// that introduces nothing is just prose.
func isQuoteStart(node *html.Node) bool {
	lead := leadingText(node)
	if lead == "" {
		return false
	}

	if attributionLine.MatchString(lead) && hasQuoteBody(node) {
		return true
	}
	if originalDivider.MatchString(lead) || forwardedOne.MatchString(lead) || forwardedTwo.MatchString(lead) {
		return true
	}
	return isOutlookHeaderBlock(node, lead)
}

// leadingText is the element's text with every tag turned into a space. Plain
// textContent glues tokens a <br> separated on screen ("AMTo:"), which then hides
// from a header probe.
func leadingText(node *html.Node) string {
	return capRunes(flatten(node), 400)
}

func flatten(node *html.Node) string {
	var inner strings.Builder
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		_ = html.Render(&inner, child)
	}
	text := anyTag.ReplaceAllString(inner.String(), " ")
	text = html.UnescapeString(text)
	return strings.TrimSpace(whitespace.ReplaceAllString(text, " "))
}

// hasQuoteBody reports a blockquote inside this element, or in the run of empty
// siblings that follows it.
func hasQuoteBody(node *html.Node) bool {
	if strings.EqualFold(node.Data, "blockquote") {
		return true
	}
	if firstDescendant(node, "blockquote") != nil {
		return true
	}

	for next := node.NextSibling; next != nil; next = next.NextSibling {
		if next.Type != html.ElementNode {
			continue
		}
		if strings.EqualFold(next.Data, "blockquote") || firstDescendant(next, "blockquote") != nil {
			return true
		}
		// Only look past genuinely empty spacers.
		if strings.TrimSpace(textOf(next)) != "" {
			return false
		}
	}
	return false
}

func isOutlookHeaderBlock(node *html.Node, lead string) bool {
	if !fromLine.MatchString(lead) {
		return false
	}
	full := flatten(node)
	return sentLine.MatchString(full) && toLine.MatchString(full) && subjectLine.MatchString(full)
}

// textBefore walks document order until the seam, so the boundary's own subtree
// (the quoted text) is never counted.
func textBefore(root, boundary *html.Node) string {
	var text strings.Builder
	stop := false

	var visit func(*html.Node)
	visit = func(node *html.Node) {
		if stop || node == nil {
			return
		}
		if node == boundary {
			stop = true
			return
		}
		if node.Type == html.TextNode {
			text.WriteString(node.Data)
			text.WriteString(" ")
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			visit(child)
			if stop {
				return
			}
		}
	}
	visit(root)
	return whitespace.ReplaceAllString(text.String(), " ")
}

// wrapQuote moves the boundary and everything after it in its parent into a
// hidden div, and puts the toggle button before it.
func wrapQuote(root, boundary *html.Node) {
	parent := boundary.Parent
	if parent == nil {
		return
	}

	quote := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div}
	quote.Attr = append(quote.Attr,
		html.Attribute{Key: "data-plmail-quote"},
		html.Attribute{Key: "hidden"})

	for node := boundary; node != nil; {
		next := node.NextSibling
		parent.RemoveChild(node)
		quote.AppendChild(node)
		node = next
	}

	button := &html.Node{Type: html.ElementNode, Data: "button", DataAtom: atom.Button}
	button.Attr = append(button.Attr,
		html.Attribute{Key: "type", Val: "button"},
		html.Attribute{Key: "data-plmail-quote-toggle"},
		html.Attribute{Key: "aria-label", Val: "Show quoted text"},
		html.Attribute{Key: "style", Val: QuoteButtonStyle})
	button.AppendChild(&html.Node{Type: html.TextNode, Data: "···"})

	// The parent now holds only the sender's new text, so appending puts the
	// toggle and the hidden quote after it, in that order.
	parent.AppendChild(button)
	parent.AppendChild(quote)
}

func firstDescendant(node *html.Node, name string) *html.Node {
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.ElementNode && strings.EqualFold(child.Data, name) {
			return child
		}
		if found := firstDescendant(child, name); found != nil {
			return found
		}
	}
	return nil
}

func textOf(node *html.Node) string {
	var out strings.Builder
	var visit func(*html.Node)
	visit = func(n *html.Node) {
		if n.Type == html.TextNode {
			out.WriteString(n.Data)
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			visit(child)
		}
	}
	visit(node)
	return out.String()
}

func renderChildren(root *html.Node) string {
	var out strings.Builder
	for child := root.FirstChild; child != nil; child = child.NextSibling {
		_ = html.Render(&out, child)
	}
	return out.String()
}

// findAttr reports an element carrying the attribute at all. A boolean attribute
// serialises as key="", so testing the value would miss the toggle we inserted
// and collapse the same body twice.
func findAttr(root *html.Node, key string) *html.Node {
	var found *html.Node
	walk(root, func(node *html.Node) {
		if found != nil || node.Type != html.ElementNode {
			return
		}
		for _, attr := range node.Attr {
			if strings.EqualFold(attr.Key, key) {
				found = node
				return
			}
		}
	})
	return found
}

// capRunes truncates by rune, never mid-character.
func capRunes(s string, limit int) string {
	if len([]rune(s)) <= limit {
		return s
	}
	return string([]rune(s)[:limit])
}

// hasAncestorIn reports whether any ancestor of node (up to the fragment root)
// is one of others.
func hasAncestorIn(node *html.Node, others []*html.Node) bool {
	for parent := node.Parent; parent != nil; parent = parent.Parent {
		for _, other := range others {
			if parent == other {
				return true
			}
		}
	}
	return false
}
