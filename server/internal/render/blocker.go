// Package render prepares a stored body for display.
//
// Blocking happens here and never at ingest: the reference stores the sender's
// own URLs in body_html_safe, because whether an image loads depends on who is
// reading (RemoteContentBlocker.php:9-27). A blocked image keeps its real URL in
// a data attribute so the reader can load it on purpose.
package render

import (
	"regexp"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// PlaceholderGIF is a 1x1 transparent GIF, what a blocked image renders as.
const PlaceholderGIF = "data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7"

// Blocker decides which remote content a reader sees. A nil Trusted map blocks
// every host, which is the safe default for a first render.
type Blocker struct {
	Trusted map[string]bool
}

var srcsetSplit = regexp.MustCompile(`\s*,\s*`)
var styleURL = regexp.MustCompile(`(?i)url\(\s*['"]?((?:[^()'"]|\([^()]*\))*)['"]?\s*\)`)

// Rewrite walks one body and blocks what the reader has not trusted.
//
// An unparseable body fails closed: its text survives and its remote references
// do not.
func (b Blocker) Rewrite(body string) string {
	root, err := parseFragment(body)
	if err != nil {
		return failClosed(body)
	}

	walk(root, func(node *html.Node) {
		if node.Type != html.ElementNode {
			return
		}
		name := strings.ToLower(node.Data)

		switch name {
		case "img", "source":
			b.blockSrcset(node)
			if name == "img" {
				b.blockSrc(node)
			}
		}

		if style := attrValue(node, "style"); style != "" {
			if rewritten := b.filterStyleURLs(style); rewritten != style {
				setAttr(node, "style", rewritten)
			}
		}
	})

	var out strings.Builder
	for child := root.FirstChild; child != nil; child = child.NextSibling {
		_ = html.Render(&out, child)
	}
	return out.String()
}

// blockSrc upgrades http to https, then blocks the image when its host is not
// trusted. The reader sees a placeholder, the real URL parked in a data
// attribute, and a marker so a tap can unblock it deliberately.
func (b Blocker) blockSrc(node *html.Node) {
	raw := attrValue(node, "src")
	if raw == "" || strings.HasPrefix(raw, "data:") || strings.HasPrefix(raw, "cid:") {
		return
	}

	url := strings.TrimSpace(raw)
	if strings.HasPrefix(url, "/") {
		// Our own attachment route, already signed and local.
		return
	}
	url = upgradeToHTTPS(url)
	if b.trusted(url) {
		setAttr(node, "src", url)
		return
	}

	setAttr(node, "data-plmail-src", url)
	setAttr(node, "data-plmail-blocked", "1")
	setAttr(node, "src", PlaceholderGIF)
	if attrValue(node, "alt") == "" {
		if host := hostOf(url); host != "" {
			setAttr(node, "alt", host)
		}
	}
}

// blockSrcset parks the whole list once any candidate is untrusted. A partially
// blocked srcset still leaks the untrusted URLs and the reader's bandwidth.
func (b Blocker) blockSrcset(node *html.Node) {
	raw := attrValue(node, "srcset")
	if raw == "" {
		return
	}

	rewritten := make([]string, 0, 4)
	blocked := false
	for _, candidate := range srcsetSplit.Split(strings.TrimSpace(raw), -1) {
		parts := strings.Fields(candidate)
		if len(parts) == 0 {
			continue
		}
		url := upgradeToHTTPS(parts[0])
		if !b.trusted(url) {
			blocked = true
		}
		if len(parts) > 1 {
			rewritten = append(rewritten, url+" "+strings.Join(parts[1:], " "))
		} else {
			rewritten = append(rewritten, url)
		}
	}

	if blocked {
		setAttr(node, "data-plmail-srcset", strings.Join(rewritten, ", "))
		removeAttr(node, "srcset")
		setAttr(node, "data-plmail-blocked", "1")
		return
	}
	setAttr(node, "srcset", strings.Join(rewritten, ", "))
}

func (b Blocker) filterStyleURLs(style string) string {
	return styleURL.ReplaceAllStringFunc(style, func(match string) string {
		inner := styleURL.FindStringSubmatch(match)
		if len(inner) < 2 {
			return "none"
		}
		url := strings.TrimSpace(inner[1])
		if strings.HasPrefix(url, "data:") || strings.HasPrefix(url, "/") || b.trusted(upgradeToHTTPS(url)) {
			return match
		}
		return "none"
	})
}

func (b Blocker) trusted(url string) bool {
	host := hostOf(url)
	if host == "" {
		return false
	}
	if b.Trusted == nil {
		return false
	}
	return b.Trusted[host] || b.Trusted["."+lastLabel(host)]
}

func upgradeToHTTPS(url string) string {
	if strings.HasPrefix(strings.ToLower(url), "http://") {
		return "https://" + url[len("http://"):]
	}
	return url
}

// hostOf returns the host of an absolute URL without importing net/url for one
// field. Anything that is not scheme://host returns "".
func hostOf(raw string) string {
	i := strings.Index(raw, "://")
	if i < 0 {
		return ""
	}
	rest := raw[i+3:]
	if slash := strings.IndexByte(rest, '/'); slash >= 0 {
		rest = rest[:slash]
	}
	if at := strings.LastIndexByte(rest, '@'); at >= 0 {
		rest = rest[at+1:]
	}
	if colon := strings.IndexByte(rest, ':'); colon >= 0 {
		rest = rest[:colon]
	}
	return strings.ToLower(rest)
}

func lastLabel(host string) string {
	i := strings.LastIndexByte(host, '.')
	if i < 0 || i == len(host)-1 {
		return host
	}
	return host[i+1:]
}

// failClosed drops every tag and keeps the text, which is the reference's answer
// when its own parser refuses the body.
func failClosed(body string) string {
	var out strings.Builder
	inTag := false
	for _, r := range body {
		switch r {
		case '<':
			inTag = true
		case '>':
			inTag = false
		default:
			if !inTag {
				out.WriteRune(r)
			}
		}
	}
	return strings.TrimSpace(out.String())
}

func parseFragment(body string) (*html.Node, error) {
	nodes, err := html.ParseFragment(strings.NewReader(body), &html.Node{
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

func walk(root *html.Node, fn func(*html.Node)) {
	fn(root)
	for child := root.FirstChild; child != nil; child = child.NextSibling {
		walk(child, fn)
	}
}

func attrValue(node *html.Node, key string) string {
	for _, attr := range node.Attr {
		if strings.EqualFold(attr.Key, key) {
			return attr.Val
		}
	}
	return ""
}

func setAttr(node *html.Node, key, value string) {
	for i := range node.Attr {
		if strings.EqualFold(node.Attr[i].Key, key) {
			node.Attr[i].Key = key
			node.Attr[i].Val = value
			return
		}
	}
	node.Attr = append(node.Attr, html.Attribute{Key: key, Val: value})
}

func removeAttr(node *html.Node, key string) {
	kept := node.Attr[:0]
	for _, attr := range node.Attr {
		if !strings.EqualFold(attr.Key, key) {
			kept = append(kept, attr)
		}
	}
	node.Attr = kept
}
