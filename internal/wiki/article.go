package wiki

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"
)

// allowedImageHosts lists the Wikimedia hosts article images may come from.
var allowedImageHosts = map[string]bool{
	"upload.wikimedia.org": true,
	"thumb.wikimedia.org":  true,
	"maps.wikimedia.org":   true,
}

// dropElements never reach the browser: scripts, styles, forms, media
// players and interactive controls.
var dropElements = map[string]bool{
	"script": true, "style": true, "link": true, "meta": true, "noscript": true,
	"iframe": true, "frame": true, "frameset": true, "object": true, "embed": true,
	"applet": true, "form": true, "input": true, "button": true, "select": true,
	"option": true, "textarea": true, "label": true, "fieldset": true, "legend": true,
	"audio": true, "video": true, "source": true, "track": true, "canvas": true,
	"dialog": true, "template": true, "base": true, "area": true, "map": true,
	"slot": true, "math": true, "svg": true,
}

// dropClasses remove boilerplate: navigation boxes, maintenance banners,
// edit links and print-only furniture. This is also what shrinks
// multi-megabyte parses (Einstein carries 110 navboxes) to a readable size.
var dropClasses = map[string]bool{
	"navbox": true, "vertical-navbox": true, "metadata": true, "noprint": true,
	"mw-editsection": true, "mw-jump-link": true, "mw-indicators": true,
	"shortdescription": true, "ambox": true, "tmbox": true, "ombox": true,
	"cmbox": true, "fmbox": true, "dmbox": true, "mbox-small": true,
	"sidebar": true, "toc": true, "toccolours": true,
	"sistersitebox": true, "spoken-wikipedia": true,
	"mw-empty-elt": true, "geo": true,
}

// keepAttributes is the attribute allow-list; everything else (styles,
// event handlers, template data) is stripped.
var keepAttributes = map[string]bool{
	"href": true, "id": true, "class": true, "title": true, "lang": true, "dir": true,
	"src": true, "srcset": true, "alt": true, "width": true, "height": true,
	"colspan": true, "rowspan": true, "scope": true, "headers": true,
	"datetime": true, "cite": true, "start": true, "reversed": true, "type": true,
	"data-cx-title": true, "aria-hidden": true, "role": true,
}

// Article fetches, sanitises and enriches a full Wikipedia article.
func (s *Service) Article(ctx context.Context, lang, title string) (*Article, error) {
	lang = s.Lang(lang)
	if lang == "" {
		return nil, ErrBadRequest("invalid language code")
	}
	req := normalizeTitle(title)
	if req == "" || len([]rune(req)) > 255 {
		return nil, ErrBadRequest("missing or invalid title")
	}
	if s.isMissing(lang, req) {
		return nil, ErrNotFound
	}

	start := time.Now()
	key := "article:" + lang + ":" + req
	res, hit, err := cachedJSON(ctx, s.cache, key, s.opts.ArticleTTL, func() (*Article, error) {
		return s.articleUncached(ctx, lang, req)
	})
	if err == ErrNotFound {
		s.markMissing(lang, req)
		return nil, err
	}
	if err != nil {
		return nil, err
	}
	res.CacheHit = hit
	res.ElapsedMS = time.Since(start).Milliseconds()
	return res, nil
}

func (s *Service) articleUncached(ctx context.Context, lang, req string) (*Article, error) {
	var (
		parsed *apiParse
		pages  map[string]*apiPage
		errP   error
		errM   error
		wg     sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		parsed, errP = s.client.parse(ctx, lang, url.Values{
			"page":               {req},
			"prop":               {"text|externallinks|categories|tocdata|displaytitle|revid|subtitle"},
			"redirects":          {"1"},
			"disableeditsection": {"1"},
			"disabletoc":         {"1"},
		})
	}()
	go func() {
		defer wg.Done()
		pages, errM = s.meta(ctx, lang, []string{req}, true)
	}()
	wg.Wait()
	if errP != nil {
		return nil, errP
	}
	if errM == nil {
		if p := pages[req]; p != nil && (p.Missing || p.Invalid) {
			return nil, ErrNotFound
		}
	}

	// Metadata is an enrichment; the parsed text alone is still useful.
	node := Node{Title: parsed.Title, PageID: parsed.PageID, URL: PageURL(lang, parsed.Title), Requested: req}
	if p := pages[req]; p != nil && !p.Missing {
		node = s.nodeFromPage(lang, p, req)
	}
	if node.Title != parsed.Title {
		node.Title = parsed.Title
	}

	rendered := renderArticle(parsed, lang)

	return &Article{
		Node:         node,
		Lang:         lang,
		DisplayTitle: stripTags(parsed.DisplayTitle),
		HTML:         rendered.html,
		TOC:          rendered.toc,
		References:   rendered.references,
		Domains:      domainCounts(parsed.ExternalLinks, 15),
		Categories:   rendered.categories,
		RevisionID:   parsed.RevID,
		License:      License{Name: "CC BY-SA 4.0", URL: "https://creativecommons.org/licenses/by-sa/4.0/"},
		HistoryURL:   HistoryURL(lang, parsed.Title),
		WordCount:    rendered.wordCount,
		SectionCount: len(rendered.toc),
	}, nil
}

type renderedArticle struct {
	html       string
	toc        []TOCSection
	references []Reference
	categories []Category
	wordCount  int64
}

// renderArticle sanitises parse HTML and collects TOC, references and
// categories from it.
func renderArticle(p *apiParse, lang string) renderedArticle {
	out := renderedArticle{
		toc:        []TOCSection{},
		references: []Reference{},
		categories: []Category{},
	}
	if p.TOCData != nil {
		for _, sec := range p.TOCData.Sections {
			if sec.Hidden {
				continue
			}
			out.toc = append(out.toc, TOCSection{
				Level: sec.TOCLevel, Number: sec.Number, Title: sec.Line, Anchor: sec.Anchor, Index: atoiSafe(sec.Index),
			})
		}
	}
	for _, c := range p.Categories {
		out.categories = append(out.categories, Category{Title: strings.TrimPrefix(c.Category, "Category:"), Hidden: c.Hidden})
	}

	nodes, err := parseFragment(p.Text)
	if err != nil {
		return out
	}

	var body strings.Builder
	for _, root := range nodes {
		walkSanitized(root, lang)
		var buf strings.Builder
		for c := root.FirstChild; c != nil; c = c.NextSibling {
			_ = html.Render(&buf, c)
		}
		body.WriteString(buf.String())
		out.wordCount += countWords(root)
		collectReferences(root, &out)
	}
	out.html = body.String()
	return out
}

// walkSanitized rewrites the tree in place: dropping disallowed subtrees,
// stripping attributes and normalising links and images.
func walkSanitized(n *html.Node, lang string) {
	for c := n.FirstChild; c != nil; {
		next := c.NextSibling
		switch {
		case c.Type == html.ElementNode && (dropElements[c.Data] || hasDropClass(c)):
			n.RemoveChild(c)
		case c.Type == html.ElementNode:
			transformElement(c, n, lang)
			walkSanitized(c, lang)
		default:
			walkSanitized(c, lang)
		}
		c = next
	}
}

func hasDropClass(n *html.Node) bool {
	for _, a := range n.Attr {
		if a.Key != "class" {
			continue
		}
		for _, c := range strings.Fields(a.Val) {
			if dropClasses[c] || strings.HasPrefix(c, "navbox") ||
				strings.HasPrefix(c, "vertical-navbox") || strings.HasSuffix(c, "-mbox") ||
				strings.HasPrefix(c, "mw-navigation") {
				return true
			}
		}
	}
	return false
}

func transformElement(n *html.Node, parent *html.Node, lang string) {
	kept := n.Attr[:0]
	for _, a := range n.Attr {
		if keepAttributes[a.Key] && !strings.HasPrefix(strings.ToLower(a.Key), "on") {
			kept = append(kept, a)
		}
	}
	n.Attr = kept

	switch n.Data {
	case "a":
		transformLink(n, parent, lang)
	case "img":
		transformImage(n, parent)
	case "table":
		addClass(n, "cx-table")
	}
}

func addClass(n *html.Node, class string) {
	for i := range n.Attr {
		if n.Attr[i].Key == "class" {
			if !hasClass(n, class) {
				n.Attr[i].Val = strings.TrimSpace(n.Attr[i].Val + " " + class)
			}
			return
		}
	}
	n.Attr = append(n.Attr, html.Attribute{Key: "class", Val: class})
}

func setAttr(n *html.Node, key, val string) {
	for i := range n.Attr {
		if n.Attr[i].Key == key {
			n.Attr[i].Val = val
			return
		}
	}
	n.Attr = append(n.Attr, html.Attribute{Key: key, Val: val})
}

// transformLink classifies an anchor: internal wiki link, in-page anchor,
// redlink or external link.
func transformLink(n *html.Node, parent *html.Node, lang string) {
	raw := strings.TrimSpace(attr(n, "href"))
	if raw == "" {
		return // anchor without href: keep the text
	}
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "javascript:") || strings.HasPrefix(lower, "data:") || strings.HasPrefix(lower, "vbscript:") {
		n.Attr = filterAttr(n.Attr, "href") // unlink, keep the text
		return
	}

	switch {
	case strings.HasPrefix(raw, "#"):
		// In-page anchor (reference backlinks). Keep as-is.
	case strings.HasPrefix(raw, "/wiki/"):
		t := wikiTitle(raw)
		if t == "" || hasClass(n, "new") || strings.Contains(raw, "redlink=") {
			addClass(n, "cx-redlink")
			setAttr(n, "title", "Page does not exist (red link)")
			return
		}
		setAttr(n, "data-cx-title", t)
		addClass(n, "cx-wikilink")
	default:
		var abs string
		if strings.HasPrefix(raw, "/") {
			abs = "https://" + lang + ".wikipedia.org" + raw
		} else {
			abs = normalizeURL(raw)
		}
		if abs == "" {
			n.Attr = filterAttr(n.Attr, "href")
			return
		}
		setAttr(n, "href", abs)
		setAttr(n, "target", "_blank")
		setAttr(n, "rel", "noopener noreferrer nofollow")
		addClass(n, "cx-extlink")
	}
}

// transformImage keeps only Wikimedia-hosted images and forces lazy loading.
func transformImage(n *html.Node, parent *html.Node) {
	src := normalizeURL(strings.TrimSpace(attr(n, "src")))
	if src == "" || !imageHostAllowed(src) {
		parent.RemoveChild(n)
		return
	}
	setAttr(n, "src", src)
	if ss := attr(n, "srcset"); ss != "" {
		if rewritten := rewriteSrcset(ss); rewritten != "" {
			setAttr(n, "srcset", rewritten)
		} else {
			n.Attr = filterAttr(n.Attr, "srcset")
		}
	}
	setAttr(n, "loading", "lazy")
	setAttr(n, "decoding", "async")
	setAttr(n, "referrerpolicy", "no-referrer")
}

func imageHostAllowed(src string) bool {
	return allowedImageHosts[hostOf(src)]
}

// rewriteSrcset filters the candidate list down to allowed hosts.
func rewriteSrcset(ss string) string {
	var keep []string
	for _, part := range strings.Split(ss, ",") {
		fields := strings.Fields(strings.TrimSpace(part))
		if len(fields) == 0 {
			continue
		}
		u := normalizeURL(fields[0])
		if u == "" || !imageHostAllowed(u) {
			continue
		}
		if len(fields) > 1 {
			u += " " + fields[1]
		}
		keep = append(keep, u)
	}
	return strings.Join(keep, ", ")
}

func filterAttr(attrs []html.Attribute, key string) []html.Attribute {
	out := attrs[:0]
	for _, a := range attrs {
		if a.Key != key {
			out = append(out, a)
		}
	}
	return out
}

// collectReferences harvests <li id="cite_note-..."> entries from
// <ol class="references"> lists.
func collectReferences(root *html.Node, out *renderedArticle) {
	var find func(*html.Node)
	find = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "ol" && hasClass(n, "references") {
			for li := n.FirstChild; li != nil; li = li.NextSibling {
				if li.Type != html.ElementNode || li.Data != "li" {
					continue
				}
				id := attr(li, "id")
				if !strings.HasPrefix(id, "cite_note") {
					continue
				}
				refText := nodeText(li)
				if rt := findDescendant(li, "reference-text"); rt != nil {
					refText = nodeText(rt)
				}
				var refURL, domain string
				forEachDescendant(li, func(d *html.Node) {
					if refURL != "" || d.Type != html.ElementNode || d.Data != "a" {
						return
					}
					href := strings.TrimSpace(attr(d, "href"))
					if strings.HasPrefix(href, "http") || strings.HasPrefix(href, "//") {
						if u := normalizeURL(href); u != "" {
							refURL, domain = u, hostOf(u)
						}
					}
				})
				out.references = append(out.references, Reference{
					ID: id, Text: truncate(refText, 500), URL: refURL, Domain: domain,
				})
			}
			return // do not recurse into the list
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			find(c)
		}
	}
	find(root)
}

// findDescendant returns the first element descendant carrying class.
func findDescendant(n *html.Node, class string) *html.Node {
	var found *html.Node
	forEachDescendant(n, func(d *html.Node) {
		if found == nil && hasClass(d, class) {
			found = d
		}
	})
	return found
}

// forEachDescendant visits every element descendant.
func forEachDescendant(n *html.Node, fn func(*html.Node)) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode {
			fn(c)
		}
		forEachDescendant(c, fn)
	}
}

// countWords counts whitespace-separated words under root.
func countWords(root *html.Node) int64 {
	var count int64
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			count += int64(len(strings.Fields(n.Data)))
			return
		}
		if n.Type == html.ElementNode && (n.Data == "style" || n.Data == "script") {
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return count
}

func atoiSafe(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}
