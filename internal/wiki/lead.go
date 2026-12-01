package wiki

import (
	"sort"
	"strings"

	"golang.org/x/net/html"
)

// LeadLink is a wiki link found in the lead section of a page.
type LeadLink struct {
	Title    string `json:"title"`
	Zone     string `json:"zone"`
	Mentions int    `json:"mentions"`
	Order    int    `json:"order"`
}

// leadData is the cached result of parsing a lead section.
type leadData struct {
	Links      []LeadLink `json:"links"`
	Text       string     `json:"text"`
	Categories []Category `json:"categories"`
	Title      string     `json:"title"`
}

var zoneRank = map[string]int{ZoneLead: 0, ZoneInfobox: 1, ZoneBody: 2, ZoneHatnote: 3}

type leadParser struct {
	links     map[string]*LeadLink
	order     int
	paragraph []string
}

// ParseLead extracts every article link from a lead-section HTML fragment,
// tagging each with the zone it appears in (lead prose, infobox, hatnote)
// and how often it is mentioned there. It also returns the plain text of the
// lead paragraphs, which serves as a fallback extract.
func ParseLead(doc string) ([]LeadLink, string) {
	nodes, err := parseFragment(doc)
	if err != nil {
		return nil, ""
	}
	p := &leadParser{links: make(map[string]*LeadLink)}
	for _, n := range nodes {
		p.walk(n, "")
	}
	out := make([]LeadLink, 0, len(p.links))
	for _, l := range p.links {
		out = append(out, *l)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Order < out[j].Order })
	return out, truncate(strings.Join(p.paragraph, " "), 600)
}

func (p *leadParser) add(title, zone string) {
	if zone == "" {
		zone = ZoneLead
	}
	if l, ok := p.links[title]; ok {
		if zoneRank[zone] < zoneRank[l.Zone] {
			// Promote to the better zone and restart counting there.
			l.Zone, l.Mentions = zone, 1
			return
		}
		if zone == l.Zone {
			l.Mentions++
		}
		return
	}
	p.order++
	p.links[title] = &LeadLink{Title: title, Zone: zone, Mentions: 1, Order: p.order}
}

func (p *leadParser) walk(n *html.Node, zone string) {
	if n.Type == html.TextNode {
		return
	}
	if n.Type != html.ElementNode {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			p.walk(c, zone)
		}
		return
	}

	switch n.Data {
	case "script", "style", "noscript", "sup":
		if n.Data != "sup" || hasClass(n, "reference") {
			return
		}
	case "a":
		if !hasClass(n, "new") && !hasClass(n, "mw-disambig") {
			if t := wikiTitle(attr(n, "href")); t != "" {
				p.add(t, zone)
			}
		}
	case "table":
		if zone == "" {
			zone = ZoneInfobox
		}
	case "p", "li", "dd", "dt":
		if zone == "" {
			zone = ZoneLead
		}
	}

	if zone == "" || zone == ZoneLead {
		switch {
		case hasClassPrefix(n, "infobox"):
			zone = ZoneInfobox
		case hasClass(n, "hatnote"), hasClass(n, "dablink"), hasClass(n, "shortdescription"), hasClass(n, "nomobile"):
			zone = ZoneHatnote
		}
	}
	if hasClass(n, "shortdescription") || hasClass(n, "mw-editsection") || hasClass(n, "noprint") ||
		hasClass(n, "metadata") || hasClassPrefix(n, "navbox") {
		return
	}

	if n.Data == "p" && zone == ZoneLead {
		if txt := strings.TrimSpace(nodeText(n)); txt != "" {
			p.paragraph = append(p.paragraph, txt)
		}
	}

	for c := n.FirstChild; c != nil; c = c.NextSibling {
		p.walk(c, zone)
	}
}
