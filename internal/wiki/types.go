// Package wiki talks to the Wikimedia Action API and turns pages into
// weighted "constellation" data: nodes, relation strengths and rendered
// articles.
package wiki

import (
	"net/url"
	"strings"
	"time"
)

// Node types used for colouring the constellation. The order matters for
// the legend; see classify.go for how a node is assigned a type.
const (
	TypePerson  = "person"
	TypePlace   = "place"
	TypeOrg     = "org"
	TypeWork    = "work"
	TypeEvent   = "event"
	TypeBeing   = "being"
	TypeConcept = "concept"
	TypeThing   = "thing"
	TypeTime    = "time"
	TypeOther   = "other"
)

// TypeLabel returns the human-readable label for a node type.
func TypeLabel(t string) string {
	switch t {
	case TypePerson:
		return "Person"
	case TypePlace:
		return "Place"
	case TypeOrg:
		return "Organisation"
	case TypeWork:
		return "Creative work"
	case TypeEvent:
		return "Event"
	case TypeBeing:
		return "Living thing"
	case TypeConcept:
		return "Concept"
	case TypeThing:
		return "Object"
	case TypeTime:
		return "Time"
	}
	return "Topic"
}

// Link zones describe where on the source page a link appears.
const (
	ZoneLead     = "lead"
	ZoneInfobox  = "infobox"
	ZoneHatnote  = "hatnote"
	ZoneBody     = "body"
	ZoneIncoming = "incoming"
)

// Node is the public view of a Wikipedia page.
type Node struct {
	Title          string  `json:"title"`
	PageID         int64   `json:"pageid"`
	URL            string  `json:"url"`
	Description    string  `json:"description,omitempty"`
	Extract        string  `json:"extract,omitempty"`
	Thumbnail      string  `json:"thumbnail,omitempty"`
	Length         int64   `json:"length"`
	ViewsPerDay    float64 `json:"viewsPerDay"`
	LangLinks      int64   `json:"langLinks"`
	Type           string  `json:"type"`
	TypeLabel      string  `json:"typeLabel"`
	Importance     float64 `json:"importance"`
	Disambiguation bool    `json:"disambiguation"`
	// Requested is the title the caller asked for when it differs from the
	// canonical one (redirects, underscore vs. space, capitalisation).
	Requested string `json:"requested,omitempty"`
}

// Link is a neighbour of a node together with the strength of the relation.
type Link struct {
	Node
	// Weight is the relation strength in [0, 1].
	Weight float64 `json:"weight"`
	// Zone is where the link appears on the source page.
	Zone string `json:"zone"`
	// Mentions counts how often the link occurs in that zone.
	Mentions int    `json:"mentions"`
	Reason   string `json:"reason"`
}

// DomainCount is a reference domain with the number of citations from it.
type DomainCount struct {
	Domain string `json:"domain"`
	Count  int    `json:"count"`
}

// Category is a page category.
type Category struct {
	Title  string `json:"title"`
	Hidden bool   `json:"hidden"`
}

// ExpandResult is the payload of GET /api/expand.
type ExpandResult struct {
	Node
	Lang       string        `json:"lang"`
	Links      []Link        `json:"links"`
	Incoming   []Link        `json:"incoming,omitempty"`
	TotalLinks int           `json:"totalLinks"`
	Categories []string      `json:"categories"`
	RefDomains []DomainCount `json:"refDomains"`
	RefCount   int           `json:"refCount"`
	FetchedAt  time.Time     `json:"fetchedAt"`
	CacheHit   bool          `json:"cacheHit"`
	ElapsedMS  int64         `json:"elapsedMs"`
}

// TOCSection is one entry of the table of contents.
type TOCSection struct {
	Level  int    `json:"level"`
	Number string `json:"number"`
	Title  string `json:"title"`
	Anchor string `json:"anchor"`
	Index  int    `json:"index"`
}

// Reference is a single citation from the article's reference list.
type Reference struct {
	ID     string `json:"id"`
	Group  string `json:"group,omitempty"`
	Text   string `json:"text"`
	URL    string `json:"url,omitempty"`
	Domain string `json:"domain,omitempty"`
}

// License describes the license of Wikipedia text.
type License struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// Article is the payload of GET /api/article.
type Article struct {
	Node
	Lang         string        `json:"lang"`
	DisplayTitle string        `json:"displayTitle"`
	HTML         string        `json:"html"`
	TOC          []TOCSection  `json:"toc"`
	References   []Reference   `json:"references"`
	Domains      []DomainCount `json:"domains"`
	Categories   []Category    `json:"categories"`
	RevisionID   int64         `json:"revisionId"`
	License      License       `json:"license"`
	HistoryURL   string        `json:"historyUrl"`
	WordCount    int64         `json:"wordCount"`
	SectionCount int           `json:"sectionCount"`
	CacheHit     bool          `json:"cacheHit"`
	ElapsedMS    int64         `json:"elapsedMs"`
}

// SearchHit is one autocomplete suggestion.
type SearchHit struct {
	Title     string `json:"title"`
	PageID    int64  `json:"pageid"`
	Snippet   string `json:"snippet"`
	WordCount int64  `json:"wordCount"`
	URL       string `json:"url"`
}

// SearchResult is the payload of GET /api/search.
type SearchResult struct {
	Query      string      `json:"query"`
	Lang       string      `json:"lang"`
	Hits       []SearchHit `json:"hits"`
	Suggestion string      `json:"suggestion,omitempty"`
	TotalHits  int64       `json:"totalHits"`
}

// Error is an API-level failure that maps directly to an HTTP response.
type Error struct {
	Status  int    `json:"-"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// ErrNotFound is returned for pages that do not exist.
var ErrNotFound = &Error{Status: 404, Code: "not_found", Message: "page not found"}

// ErrBadRequest is returned for malformed input.
func ErrBadRequest(msg string) *Error {
	return &Error{Status: 400, Code: "bad_request", Message: msg}
}

// ErrUpstream wraps a Wikimedia failure.
func ErrUpstream(msg string) *Error {
	return &Error{Status: 502, Code: "upstream_error", Message: msg}
}

// APIError is the error object of the Action API.
type APIError struct {
	Code   string `json:"code"`
	Info   string `json:"info"`
	Action string `json:"action,omitempty"`
	Module string `json:"module,omitempty"`
}

func (e *APIError) apiError() *APIError { return e }

// toError converts an Action API error into an *Error with a suitable HTTP status.
func (e *APIError) toError() *Error {
	switch e.Code {
	case "missingtitle", "nosuchpageid", "invalidtitle":
		return &Error{Status: 404, Code: "not_found", Message: e.Info}
	case "ratelimited":
		return &Error{Status: 429, Code: "rate_limited", Message: "Wikimedia rate limit reached, please retry shortly"}
	case "readonly", "internal_api_error", "maxlag":
		return &Error{Status: 503, Code: "upstream_unavailable", Message: e.Info}
	}
	return ErrUpstream(e.Code + ": " + e.Info)
}

// SiteURL returns the base URL of a Wikipedia edition.
func SiteURL(lang string) string {
	return "https://" + lang + ".wikipedia.org"
}

// PageURL returns the canonical URL of a page.
func PageURL(lang, title string) string {
	return SiteURL(lang) + "/wiki/" + url.PathEscape(strings.ReplaceAll(title, " ", "_"))
}

// HistoryURL links to the revision history (required for CC BY-SA attribution).
func HistoryURL(lang, title string) string {
	return SiteURL(lang) + "/w/index.php?title=" + url.QueryEscape(strings.ReplaceAll(title, " ", "_")) + "&action=history"
}

// normalizeTitle applies MediaWiki's canonical title form: underscores become
// spaces, whitespace is collapsed and the first letter is upper-cased.
func normalizeTitle(t string) string {
	t = strings.ReplaceAll(t, "_", " ")
	t = strings.Join(strings.Fields(t), " ")
	if t == "" {
		return t
	}
	return strings.ToUpper(t[:1]) + t[1:]
}
