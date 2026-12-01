package wiki

import (
	"net/url"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// specialNamespaces are wiki namespaces that never become constellation
// nodes. Namespaces containing a colon but not listed here are kept, since
// titles such as "Star Trek: First Contact" are ordinary articles.
var specialNamespaces = map[string]bool{
	"media": true, "special": true, "file": true, "image": true, "wp": true, "w": true,
	"category": true, "cat": true, "template": true, "t": true, "help": true, "h": true,
	"portal": true, "wikipedia": true, "user": true, "talk": true, "book": true, "draft": true,
	"timedtext": true, "module": true, "mediawiki": true, "mw": true, "wikijunior": true,
	"translation": true, "topic": true, " gadget": true, "gadget": true, "gadget definition": true,
}

// wikiTitle extracts the article title from an href. It returns "" for
// anything that is not a regular, existing article link (external URLs,
// redlinks, files, categories, special pages...).
func wikiTitle(href string) string {
	if !strings.HasPrefix(href, "/wiki/") || strings.Contains(href, "redlink=") {
		return ""
	}
	raw := strings.TrimPrefix(href, "/wiki/")
	if i := strings.IndexAny(raw, "#?"); i >= 0 {
		raw = raw[:i]
	}
	t, err := url.PathUnescape(raw)
	if err != nil {
		return ""
	}
	t = normalizeTitle(t)
	if t == "" {
		return ""
	}
	if i := strings.Index(t, ":"); i > 0 {
		if specialNamespaces[strings.ToLower(t[:i])] {
			return ""
		}
	}
	return t
}

func attr(n *html.Node, key string) string {
	if n.Type != html.ElementNode {
		return ""
	}
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

// hasClass reports whether n carries the exact whitespace-separated class.
func hasClass(n *html.Node, class string) bool {
	if n.Type != html.ElementNode {
		return false
	}
	for _, a := range n.Attr {
		if a.Key == "class" {
			for _, c := range strings.Fields(a.Val) {
				if c == class {
					return true
				}
			}
		}
	}
	return false
}

// hasClassPrefix reports whether any class of n starts with prefix.
func hasClassPrefix(n *html.Node, prefix string) bool {
	if n.Type != html.ElementNode {
		return false
	}
	for _, a := range n.Attr {
		if a.Key == "class" {
			for _, c := range strings.Fields(a.Val) {
				if strings.HasPrefix(c, prefix) {
					return true
				}
			}
		}
	}
	return false
}

var blockTags = map[string]bool{
	"p": true, "div": true, "br": true, "li": true, "tr": true, "table": true, "ul": true, "ol": true,
	"dd": true, "dt": true, "h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"section": true, "figure": true, "figcaption": true, "blockquote": true, "hr": true,
}

// nodeText returns the normalised text content of n, inserting spaces at
// block boundaries and skipping script/style content.
func nodeText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		switch n.Type {
		case html.TextNode:
			b.WriteString(n.Data)
		case html.ElementNode:
			if n.Data == "script" || n.Data == "style" || n.Data == "noscript" {
				return
			}
			if blockTags[n.Data] {
				b.WriteByte(' ')
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
		if n.Type == html.ElementNode && blockTags[n.Data] {
			b.WriteByte(' ')
		}
	}
	walk(n)
	return collapseSpace(b.String())
}

// collapseSpace trims and collapses runs of whitespace.
func collapseSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// truncate cuts s at a word boundary near n runes, appending an ellipsis.
func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	cut := n
	for cut > n-40 && !isSpaceRune(r[cut]) {
		cut--
	}
	if cut <= 0 {
		cut = n
	}
	out := strings.TrimRight(string(r[:cut]), " ,;:-–—(")
	if strings.HasSuffix(out, ".") || strings.HasSuffix(out, "!") || strings.HasSuffix(out, "?") {
		return out
	}
	return out + "…"
}

func isSpaceRune(r rune) bool {
	return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\u00a0'
}

// parseFragment parses MediaWiki HTML into top-level nodes inside a div
// context.
func parseFragment(doc string) ([]*html.Node, error) {
	nodes, err := html.ParseFragment(strings.NewReader(doc), &html.Node{
		Type: html.ElementNode, Data: "div", DataAtom: atom.Div,
	})
	return nodes, err
}

// stripTags removes all HTML tags, keeping the text. The result is not
// re-escaped; callers that need HTML must escape it themselves.
func stripTags(s string) string {
	if !strings.Contains(s, "<") {
		return s
	}
	nodes, err := parseFragment(s)
	if err != nil {
		return s
	}
	var b strings.Builder
	for _, n := range nodes {
		b.WriteString(nodeText(n))
	}
	return b.String()
}

// hostOf returns the registrable-ish host of a URL (lower-cased, without a
// leading "www."). It is used for reference-domain histograms only.
func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	h := strings.ToLower(u.Hostname())
	h = strings.TrimPrefix(h, "www.")
	return h
}

// normalizeURL makes protocol-relative URLs absolute and rejects anything
// that is not http(s).
func normalizeURL(raw string) string {
	if strings.HasPrefix(raw, "//") {
		return "https:" + raw
	}
	l := strings.ToLower(raw)
	if strings.HasPrefix(l, "http://") || strings.HasPrefix(l, "https://") {
		return raw
	}
	return ""
}

// safeID keeps only characters that are valid in an HTML id and safe in CSS
// selectors, so reference anchors can be targeted from JavaScript.
func safeID(id string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			return r
		}
		return -1
	}, id)
}
