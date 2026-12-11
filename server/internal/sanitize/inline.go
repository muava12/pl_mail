// CSS inlining for mail bodies.
//
// The reference inlines before sanitising (MailBodySanitizer.php:124-138) and the
// order matters: comments are gone, every <form> is a <div>, and a stylesheet
// declaration marked !important beats a non-important inline style. Doing this
// after sanitising would mean styling whatever survived instead of what arrived.
package sanitize

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/andybalholm/cascadia"
	douceurcss "github.com/aymerick/douceur/css"
	"github.com/aymerick/douceur/parser"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// BodyWithInline is Body plus the inlining stage: <style> rules move onto the
// elements they match, then <style>/<title> are removed.
func BodyWithInline(input string, opts Options) (string, error) {
	if strings.TrimSpace(input) == "" {
		return "", nil
	}
	if len(input) > MaxInputBytes {
		input = input[:MaxInputBytes]
	}

	root, err := parseFragment(input)
	if err != nil {
		return "", err
	}

	dropComments(root)
	replaceFormsWithDivs(root)

	css := collectStyleText(root)
	if strings.TrimSpace(css) != "" {
		if err := inlineStyles(root, css); err != nil {
			// A stylesheet the parser cannot read must not lose the body: the
			// reference logs and sanitises the raw HTML instead.
			css = ""
		}
	}

	for child := root.FirstChild; child != nil; {
		next := child.NextSibling
		if err := clean(child, opts); err != nil {
			return "", err
		}
		child = next
	}

	var out strings.Builder
	for child := root.FirstChild; child != nil; child = child.NextSibling {
		if err := html.Render(&out, child); err != nil {
			return "", err
		}
	}
	return out.String(), nil
}

func parseFragment(input string) (*html.Node, error) {
	nodes, err := html.ParseFragment(strings.NewReader(input), &html.Node{
		Type:     html.ElementNode,
		Data:     "body",
		DataAtom: atom.Body,
	})
	if err != nil {
		return nil, err
	}
	root := &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body}
	for _, node := range nodes {
		root.AppendChild(node)
	}
	return root, nil
}

// dropComments mirrors Html5CssInliner.php:262-275: a comment makes the handover
// to the XML parser fail, and Outlook conditional comments then leak as text.
func dropComments(root *html.Node) {
	for node := root.FirstChild; node != nil; {
		next := node.NextSibling
		if node.Type == html.CommentNode {
			root.RemoveChild(node)
		} else if node.Type == html.ElementNode {
			dropComments(node)
		}
		node = next
	}
}

// replaceFormsWithDivs mirrors Html5CssInliner.php:200-232: the tag changes so
// no form selector matches, and the attributes travel with it.
func replaceFormsWithDivs(root *html.Node) {
	for node := root.FirstChild; node != nil; {
		next := node.NextSibling
		if node.Type == html.ElementNode {
			if strings.EqualFold(node.Data, "form") {
				node.Data = "div"
				node.DataAtom = atom.Div
			}
			replaceFormsWithDivs(node)
		}
		node = next
	}
}

func collectStyleText(root *html.Node) string {
	var parts []string
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			if child.Type == html.ElementNode && strings.EqualFold(child.Data, "style") {
				for text := child.FirstChild; text != nil; text = text.NextSibling {
					if text.Type == html.TextNode {
						parts = append(parts, text.Data)
					}
				}
				continue
			}
			walk(child)
		}
	}
	walk(root)
	return strings.Join(parts, "\n")
}

// mediaSpelling rewrites the minified @media(foo) a mail generator emits, which
// no CSS parser accepts, into @media foo (Html5CssInliner.php:52-90).
// Only the spelling where the parenthesis follows @media directly. A query such
// as `@media screen and (max-width: 600px)` keeps its (…) untouched: rewriting
// that one produces `@media screen and @media max-width: 600px`, which is not
// CSS and made the parser below spin forever (issue #42).
var mediaSpelling = regexp.MustCompile(`(?i)@media\s*\(`)

type rule struct {
	sel    cascadia.Sel
	spec   cascadia.Specificity
	order  int
	inline bool
	decls  []declaration
}

type declaration struct {
	property  string
	value     string
	important bool
}

func inlineStyles(root *html.Node, css string) error {
	// A <style> element is raw text to the HTML parser, so a generator that
	// escapes its own stylesheet hands us CSS full of &#x9; and &#xA;. douceur's
	// tokenizer spins on those (issue #42: 90% CPU, mailbox import stalled).
	css = html.UnescapeString(css)
	css = mediaSpelling.ReplaceAllString(css, "@media (")

	// A mail generator can emit a truncated style block. douceur's parser does
	// not return on unbalanced braces, it spins (issue #42: a real newsletter
	// stalled a whole mailbox import at 90% CPU). Nothing is lost by skipping the
	// inline pass: the reference drops the <style> block afterwards anyway.
	if !balanced(css) {
		return nil
	}

	sheet, err := parser.Parse(css)
	if err != nil {
		return fmt.Errorf("parse stylesheet: %w", err)
	}

	var rules []rule
	order := 0
	for _, r := range sheet.Rules {
		// Only qualified style rules are inlined. At-rules (media, keyframes,
		// font-face) have no element to land on, and the reference removes the
		// <style> block afterwards anyway.
		if r.Kind != douceurcss.QualifiedRule {
			continue
		}
		for _, rawSel := range r.Selectors {
			sel, serr := cascadia.Parse(strings.TrimSpace(rawSel))
			if serr != nil {
				continue
			}
			order++
			rules = append(rules, rule{
				sel:   sel,
				spec:  sel.Specificity(),
				order: order,
				decls: toDeclarations(r.Declarations),
			})
		}
	}
	if len(rules) == 0 {
		return nil
	}

	// For each property on each element, the winning stylesheet declaration.
	type winner struct {
		decl declaration
		spec cascadia.Specificity
		ord  int
	}

	var walk func(*html.Node)
	walk = func(node *html.Node) {
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			if child.Type != html.ElementNode {
				continue
			}
			applyRules(child, rules)
			walk(child)
		}
	}
	walk(root)
	return nil
}

// balanced reports whether the braces in a stylesheet pair up, ignoring strings
// and comments.
func balanced(css string) bool {
	depth, i := 0, 0
	for i < len(css) {
		switch c := css[i]; c {
		case '/':
			if i+1 < len(css) && css[i+1] == '*' {
				end := strings.Index(css[i+2:], "*/")
				if end < 0 {
					return false
				}
				i += end + 4
				continue
			}
		case '\\':
			i += 2
			continue
		case '"', '\'':
			quote := c
			i++
			for i < len(css) && css[i] != quote {
				if css[i] == '\\' {
					i++
				}
				i++
			}
		case '{':
			depth++
		case '}':
			depth--
			if depth < 0 {
				return false
			}
		}
		i++
	}
	return depth == 0
}

func toDeclarations(in []*douceurcss.Declaration) []declaration {
	out := make([]declaration, 0, len(in))
	for _, d := range in {
		out = append(out, declaration{property: strings.ToLower(d.Property), value: d.Value, important: d.Important})
	}
	return out
}

func applyRules(node *html.Node, rules []rule) {
	inline := parseInlineStyle(node)

	best := map[string]struct {
		decl declaration
		spec cascadia.Specificity
		ord  int
	}{}

	for _, r := range rules {
		if !r.sel.Match(node) {
			continue
		}
		for _, d := range r.decls {
			current, seen := best[d.property]
			if !seen ||
				(d.important && !current.decl.important) ||
				(d.important == current.decl.important && (r.spec[0] > current.spec[0] ||
					(r.spec[0] == current.spec[0] && r.spec[1] > current.spec[1]) ||
					(r.spec[0] == current.spec[0] && r.spec[1] == current.spec[1] && r.spec[2] > current.spec[2]) ||
					(r.spec == current.spec && r.order > current.ord))) {
				best[d.property] = struct {
					decl declaration
					spec cascadia.Specificity
					ord  int
				}{d, r.spec, r.order}
			}
		}
	}
	if len(best) == 0 {
		return
	}

	// Inline styles win unless the stylesheet declaration is !important and the
	// inline one is not.
	for property, w := range best {
		existing, has := inline[property]
		if has {
			if existing.important || !w.decl.important {
				continue
			}
		}
		inline[property] = w.decl
	}

	ordered := make([]string, 0, len(inline))
	for _, d := range inline {
		ordered = append(ordered, d.property)
	}
	// Keep a deterministic order: map iteration alone would rewrite the same
	// input differently on every run.
	sortStrings(ordered)

	parts := make([]string, 0, len(ordered))
	for _, property := range ordered {
		d := inline[property]
		if d.important {
			parts = append(parts, d.property+": "+d.value+" !important")
		} else {
			parts = append(parts, d.property+": "+d.value)
		}
	}
	setAttributeOn(node, "style", strings.Join(parts, "; "))
}

// parseInlineStyle reads the element's own style attribute into declarations,
// keeping the attribute untouched until the merge decides the winner.
func parseInlineStyle(node *html.Node) map[string]declaration {
	out := map[string]declaration{}
	for _, attr := range node.Attr {
		if !strings.EqualFold(attr.Key, "style") {
			continue
		}
		// douceur needs each declaration terminated; a style attribute usually is
		// not, and parsing without the terminator yields empty values.
		text := strings.TrimSpace(attr.Val)
		if text != "" && !strings.HasSuffix(text, ";") {
			text += ";"
		}
		decls, err := parser.ParseDeclarations(text)
		if err != nil {
			continue
		}
		for _, d := range decls {
			out[strings.ToLower(d.Property)] = declaration{
				property: strings.ToLower(d.Property), value: d.Value, important: d.Important,
			}
		}
	}
	return out
}

func setAttributeOn(node *html.Node, key, value string) {
	for i := range node.Attr {
		if strings.EqualFold(node.Attr[i].Key, key) {
			node.Attr[i].Val = value
			return
		}
	}
	node.Attr = append(node.Attr, html.Attribute{Key: key, Val: value})
}

func sortStrings(in []string) {
	for i := 1; i < len(in); i++ {
		for j := i; j > 0 && in[j] < in[j-1]; j-- {
			in[j], in[j-1] = in[j-1], in[j]
		}
	}
}
