// Package sanitize turns a message's HTML body into the string stored in
// message.body_html_safe.
//
// It follows symfony/html-sanitizer 8.1 with the reference's allowList(): the
// same allowlist (generated from Symfony's W3C reference), the same "unknown
// elements are unwrapped, never dropped" rule, the same img/a overrides and the
// same two custom attribute filters.
//
// It is written over x/net/html rather than bluemonday because bluemonday has no
// unwrap mode and no per-response attribute-filter hook, and both are part of the
// contract: dropping an unknown wrapper is how a Nayax letter went blank.
package sanitize

import (
	"errors"
	"regexp"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// MaxInputBytes mirrors withMaxInputLength(2_000_000). The reference truncates by
// byte with substr(), which can cut a rune in half; this truncates by byte too,
// because a longer input is a different input.
const MaxInputBytes = 2_000_000

// droppedWithContent are the elements whose content goes too. The reference drops
// these by name; everything else unknown is unwrapped.
var droppedWithContent = map[string]bool{
	"head": true, "title": true, "style": true, "script": true, "iframe": true,
	"object": true, "embed": true, "xml": true, "template": true, "noscript": true,
	"noembed": true, "noframes": true, "textarea": true, "select": true,
}

// unwrappedExplicitly are elements that stay unwrapped even though the standard
// allows them: a product card inside a <form> must still render.
var unwrappedExplicitly = map[string]bool{"form": true}

var imgAttributes = map[string]bool{
	"src": true, "alt": true, "title": true, "width": true, "height": true, "style": true,
}

var anchorAttributes = map[string]bool{"href": true, "title": true, "style": true}

// presentational attributes are allowed on every element on top of the safe set.
var presentationalAttributes = map[string]bool{
	"bgcolor": true, "align": true, "valign": true, "width": true, "height": true,
}

// neverAllowedAttributes stay out even though the W3C list marks them safe: the
// reference removes them so mail cannot restyle the app or collide with it.
var neverAllowedAttributes = map[string]bool{"class": true, "id": true}

var linkSchemes = map[string]bool{"https": true, "http": true, "mailto": true, "tel": true}
var mediaSchemes = map[string]bool{"https": true, "http": true, "data": true}

// attachmentPath is the only root-relative URL the reference keeps.
var attachmentPath = regexp.MustCompile(`^/mail/attachment/\d+$`)

// Options selects one of the sanitiser's variants.
type Options struct {
	// Composing is the draft variant: it keeps the editor's data-* markers and
	// drops z-index. Mail bodies use the zero value.
	Composing bool
}

// Body sanitises a mail body. It returns "" when the input is empty, which the
// caller stores as NULL.
func Body(input string, opts Options) (string, error) {
	if strings.TrimSpace(input) == "" {
		return "", nil
	}
	if len(input) > MaxInputBytes {
		input = input[:MaxInputBytes]
		return sanitizeTruncated(input, opts)
	}
	return sanitizeTruncated(input, opts)
}

func sanitizeTruncated(input string, opts Options) (string, error) {
	nodes, err := html.ParseFragment(strings.NewReader(input), &html.Node{
		Type:     html.ElementNode,
		Data:     "body",
		DataAtom: atom.Body,
	})
	if err != nil {
		return "", err
	}

	// ParseFragment returns parentless nodes, and clean() removes nodes from their
	// parent. A synthetic holder gives every top-level node a parent, so removal
	// and unwrapping work the same there as deeper in the tree.
	root := &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body}
	for _, node := range nodes {
		root.AppendChild(node)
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

// clean rewrites one subtree in place: dropped elements are removed, unknown ones
// are replaced by their children, allowed ones get filtered attributes.
func clean(node *html.Node, opts Options) error {
	switch node.Type {
	case html.TextNode:
		return nil
	case html.ElementNode:
	default:
		// Comments are dropped: the inliner drops them before sanitising.
		node.Parent.RemoveChild(node)
		return nil
	}

	name := strings.ToLower(node.Data)

	if droppedWithContent[name] {
		node.Parent.RemoveChild(node)
		return nil
	}

	allowed := w3cSafeElements[name] && !unwrappedExplicitly[name]
	if !allowed {
		// Unknown or explicitly unwrapped: keep the children, lose the tag.
		return unwrap(node, opts)
	}

	filterAttributes(node, name, opts)

	// Recurse over a copy of the children list: clean may remove them.
	for child := node.FirstChild; child != nil; {
		next := child.NextSibling
		if err := clean(child, opts); err != nil {
			return err
		}
		child = next
	}
	return nil
}

func unwrap(node *html.Node, opts Options) error {
	parent := node.Parent
	if parent == nil {
		return nil
	}
	for child := node.FirstChild; child != nil; {
		next := child.NextSibling
		// x/net/html panics on InsertBefore with an attached child: detach first.
		node.RemoveChild(child)
		parent.InsertBefore(child, node)
		if err := clean(child, opts); err != nil {
			return err
		}
		child = next
	}
	parent.RemoveChild(node)
	return nil
}

func filterAttributes(node *html.Node, name string, opts Options) {
	kept := make([]html.Attribute, 0, len(node.Attr))

	for _, attr := range node.Attr {
		key := strings.ToLower(attr.Key)
		value := attr.Val

		if neverAllowedAttributes[key] {
			continue
		}

		switch name {
		case "img":
			if !imgAttributes[key] {
				continue
			}
		case "a":
			if !anchorAttributes[key] {
				continue
			}
		default:
			if !w3cSafeAttributes[key] && !presentationalAttributes[key] && key != "style" {
				continue
			}
		}

		switch key {
		case "style":
			value = filterStyle(value, opts)
		case "href":
			if !allowedURL(value, linkSchemes) {
				continue
			}
		case "src", "srcset", "imagesrcset":
			if !allowedURL(value, mediaSchemes) {
				continue
			}
		}

		if opts.Composing && strings.HasPrefix(key, "data-") && isComposeMarker(key) {
			kept = append(kept, html.Attribute{Key: key, Val: value})
			continue
		}
		kept = append(kept, html.Attribute{Key: key, Val: value})
	}

	if name == "a" {
		// Forced, not added: the reference overwrites both.
		kept = setAttribute(kept, "target", "_blank")
		kept = setAttribute(kept, "rel", "noopener noreferrer")
	}

	node.Attr = kept
}

// allowedURL applies the scheme allowlist and the relative-URL rule: empty, a
// fragment, or the attachment route. Anything else is dropped.
func allowedURL(value string, schemes map[string]bool) bool {
	v := strings.TrimSpace(value)
	if v == "" || strings.HasPrefix(v, "#") || attachmentPath.MatchString(v) {
		return true
	}
	if i := strings.IndexByte(v, ':'); i > 0 {
		return schemes[strings.ToLower(v[:i])]
	}
	// Root-relative or scheme-less paths are relative URLs the reference refuses.
	return false
}

// filterStyle removes escaping declarations. An empty result keeps an empty style
// attribute, as the reference does.
func filterStyle(value string, opts Options) string {
	declarations := splitDeclarations(value)
	kept := make([]string, 0, len(declarations))

	for _, declaration := range declarations {
		d := strings.TrimSpace(declaration)
		if d == "" {
			continue
		}
		lower := strings.ToLower(d)
		property, rest, found := strings.Cut(lower, ":")
		if !found {
			kept = append(kept, d)
			continue
		}
		property = strings.TrimSpace(property)
		rest = strings.TrimSpace(rest)

		switch property {
		case "position":
			switch strings.TrimSpace(strings.TrimSuffix(rest, "!important")) {
			case "fixed", "sticky", "absolute":
				continue
			}
		case "z-index":
			if opts.Composing {
				continue
			}
		}

		d = rewriteStyleURLs(d)
		kept = append(kept, d)
	}

	return strings.Join(kept, "; ")
}

// splitDeclarations splits on top-level semicolons only: a data: URI carries its
// own semicolons inside url(...), and splitting there mangles the value.
func splitDeclarations(value string) []string {
	var (
		out   []string
		start int
		depth int
		quote rune
	)
	for i, r := range value {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '\'' || r == '"':
			quote = r
		case r == '(':
			depth++
		case r == ')':
			if depth > 0 {
				depth--
			}
		case r == ';' && depth == 0:
			out = append(out, value[start:i])
			start = i + 1
		}
	}
	out = append(out, value[start:])
	return out
}

var styleURL = regexp.MustCompile(`(?i)url\(\s*['"]?((?:[^()'"]|\([^()]*\))*)['"]?\s*\)`)

// rewriteStyleURLs turns every non-allowlisted url() into none.
func rewriteStyleURLs(declaration string) string {
	return styleURL.ReplaceAllStringFunc(declaration, func(match string) string {
		inner := styleURL.FindStringSubmatch(match)
		if len(inner) < 2 {
			return "none"
		}
		if allowedURL(inner[1], mediaSchemes) {
			return match
		}
		return "none"
	})
}

// composeMarkers are the editor attributes the draft variant keeps.
var composeMarkers = map[string]bool{
	"data-cid": true, "data-quote": true, "data-signature": true, "data-draft": true,
	"data-plmail-src": true, "data-plmail-blocked": true, "data-plmail-quote": true,
	"data-plmail-signature": true, "data-plmail-cid": true, "data-plmail-draft": true,
	"data-plmail-marker": true,
}

func isComposeMarker(key string) bool { return composeMarkers[key] }

func setAttribute(attrs []html.Attribute, key, value string) []html.Attribute {
	for i := range attrs {
		if attrs[i].Key == key {
			attrs[i].Val = value
			return attrs
		}
	}
	return append(attrs, html.Attribute{Key: key, Val: value})
}

// ErrEmpty marks an input that sanitised to nothing. Callers store NULL.
var ErrEmpty = errors.New("sanitized body is empty")
