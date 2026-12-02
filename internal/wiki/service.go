package wiki

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"wikinova/internal/cache"
)

// Options configures a Service.
type Options struct {
	UserAgent       string
	RPS             float64
	Burst           int
	UpstreamTimeout time.Duration
	CacheTTL        time.Duration
	ArticleTTL      time.Duration
	SearchTTL       time.Duration
	DefaultLang     string
	MaxExpandLinks  int
	MaxIncoming     int
	CacheBytes      int64
}

// Service is the public facade over the Wikimedia API. Every method is safe
// for concurrent use and transparently cached; identical concurrent requests
// are coalesced into a single upstream fetch.
type Service struct {
	client *Client
	cache  *cache.Cache
	opts   Options

	mu       sync.Mutex
	notFound map[string]time.Time
}

// NewService builds a Service.
func NewService(o Options) *Service {
	if o.CacheBytes <= 0 {
		o.CacheBytes = 64 << 20
	}
	if o.CacheTTL <= 0 {
		o.CacheTTL = 6 * time.Hour
	}
	if o.ArticleTTL <= 0 {
		o.ArticleTTL = 12 * time.Hour
	}
	if o.SearchTTL <= 0 {
		o.SearchTTL = 15 * time.Minute
	}
	if o.MaxExpandLinks <= 0 {
		o.MaxExpandLinks = 60
	}
	if o.MaxIncoming <= 0 {
		o.MaxIncoming = 40
	}
	return &Service{
		client:   NewClient(o.UserAgent, o.RPS, o.Burst, o.UpstreamTimeout),
		cache:    cache.New(o.CacheBytes),
		opts:     o,
		notFound: make(map[string]time.Time),
	}
}

// NewServiceWithClient is used by tests to inject a client pointed at a fake
// API.
func NewServiceWithClient(o Options, c *Client) *Service {
	s := NewService(o)
	s.client = c
	return s
}

// Cache exposes the response cache for stats and invalidation.
func (s *Service) Cache() *cache.Cache { return s.cache }

// UpstreamCalls reports how many Wikimedia requests were issued.
func (s *Service) UpstreamCalls() int64 { return s.client.Calls() }

// FlushCache drops every cached response.
func (s *Service) FlushCache() {
	s.cache.Flush()
	s.mu.Lock()
	s.notFound = make(map[string]time.Time)
	s.mu.Unlock()
}

// Lang validates and defaults a language code. An invalid code yields "".
func (s *Service) Lang(lang string) string {
	lang = strings.ToLower(strings.TrimSpace(lang))
	if lang == "" {
		lang = s.opts.DefaultLang
	}
	if !ValidLang(lang) {
		return ""
	}
	return lang
}

// cachedJSON runs fetch (once, across goroutines) and caches its JSON.
func cachedJSON[T any](ctx context.Context, c *cache.Cache, key string, ttl time.Duration, fetch func() (T, error)) (T, bool, error) {
	var zero T
	data, err, hit := c.Do(ctx, key, ttl, func() ([]byte, error) {
		v, err := fetch()
		if err != nil {
			return nil, err
		}
		return json.Marshal(v)
	})
	if err != nil {
		return zero, false, err
	}
	var out T
	if err := json.Unmarshal(data, &out); err != nil {
		return zero, false, ErrUpstream("cached payload corrupt: " + err.Error())
	}
	return out, hit, nil
}

// markMissing memoises a 404 briefly so a missing page is not re-fetched on
// every keystroke-driven request.
func (s *Service) markMissing(lang, title string) {
	s.mu.Lock()
	if len(s.notFound) > 10000 {
		s.notFound = make(map[string]time.Time)
	}
	s.notFound[lang+":"+title] = time.Now()
	s.mu.Unlock()
}

func (s *Service) isMissing(lang, title string) bool {
	s.mu.Lock()
	t, ok := s.notFound[lang+":"+title]
	if ok && time.Since(t) > 10*time.Minute {
		delete(s.notFound, lang+":"+title)
		ok = false
	}
	s.mu.Unlock()
	return ok
}

// ---------------------------------------------------------------------------------------------
// Metadata

// metaProps is the shared property set for neighbour metadata.
func metaProps(withExtract bool) string {
	p := "pageimages|description|pageprops|info|pageviews|langlinkscount|categories"
	if withExtract {
		p += "|extracts"
	}
	return p
}

// meta returns metadata for many titles in as few API calls as possible
// (50 titles per request), serving whatever is already cached per title.
func (s *Service) meta(ctx context.Context, lang string, titles []string, withExtract bool) (map[string]*apiPage, error) {
	prefix := "meta:"
	if withExtract {
		prefix = "metax:"
	}
	out := make(map[string]*apiPage, len(titles))
	seen := make(map[string]bool, len(titles))
	var missing []string
	for _, t := range titles {
		t = normalizeTitle(t)
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		if b, ok := s.cache.Get(prefix + lang + ":" + t); ok {
			var p apiPage
			if json.Unmarshal(b, &p) == nil {
				out[t] = &p
				continue
			}
		}
		missing = append(missing, t)
	}

	for _, batch := range chunk(missing, maxQueryTitles) {
		params := url.Values{
			"prop":        {metaProps(withExtract)},
			"titles":      {strings.Join(batch, "|")},
			"piprop":      {"thumbnail"},
			"pithumbsize": {"320"},
			"pilimit":     {"max"},
			"pvipdays":    {"30"},
			"ppprop":      {"wikibase_item|disambiguation"},
			"cllimit":     {"max"},
			"clshow":      {"!hidden"},
			"redirects":   {"1"},
		}
		if withExtract {
			params.Set("exintro", "1")
			params.Set("explaintext", "1")
			params.Set("exlimit", "max")
			params.Set("exchars", "500")
		}
		pages := map[string]*apiPage{}
		normalized, redirects := map[string]string{}, map[string]string{}
		err := s.client.query(ctx, lang, params, 3, func(q *apiQuery) error {
			for _, m := range q.Normalized {
				normalized[m.From] = m.To
			}
			for _, m := range q.Redirects {
				redirects[m.From] = m.To
			}
			for i := range q.Pages {
				p := q.Pages[i]
				p.Links, p.ExtLinks = nil, nil
				if prev, ok := pages[p.Title]; ok {
					// Continuation of the same page: overlay newly arrived props.
					if prev.Extract == "" {
						prev.Extract = p.Extract
					}
					if prev.Thumbnail == nil {
						prev.Thumbnail = p.Thumbnail
					}
					prev.Categories = append(prev.Categories, p.Categories...)
					continue
				}
				pages[p.Title] = &p
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		for _, t := range batch {
			resolved := resolveTitle(t, normalized, redirects)
			p := pages[resolved]
			if p == nil {
				p = &apiPage{Title: t, Missing: true}
			}
			out[t] = p
			if p.Missing {
				out[p.Title] = p
			}
			if b, err := json.Marshal(p); err == nil {
				s.cache.Set(prefix+lang+":"+t, b, s.opts.CacheTTL)
				if p.Title != t {
					s.cache.Set(prefix+lang+":"+p.Title, b, s.opts.CacheTTL)
				}
			}
		}
	}
	return out, nil
}

// resolveTitle follows the normalized/redirect chains of an API response.
func resolveTitle(t string, normalized, redirects map[string]string) string {
	for i := 0; i < 5; i++ {
		if next, ok := normalized[t]; ok {
			t = next
			continue
		}
		if next, ok := redirects[t]; ok {
			t = next
			continue
		}
		break
	}
	return t
}

// importance blends attention (page views), notability (language editions)
// and article size into a 0..1 score.
func importance(viewsPerDay float64, langLinks, length int64) float64 {
	vn := clamp(math.Log10(viewsPerDay+1)/6, 0, 1)
	ln := clamp(math.Log10(float64(langLinks+1))/3, 0, 1)
	bn := clamp(math.Log10(float64(length+1))/6, 0, 1)
	return clamp(0.45*vn+0.4*ln+0.15*bn, 0, 1)
}

func clamp(v, lo, hi float64) float64 { return math.Max(lo, math.Min(hi, v)) }

// viewsPerDay averages the daily page-view samples.
func viewsPerDay(views map[string]int64) float64 {
	if len(views) == 0 {
		return 0
	}
	var sum float64
	for _, v := range views {
		sum += float64(v)
	}
	return sum / float64(len(views))
}

func categoryNames(cats []apiCategory) []string {
	out := make([]string, 0, len(cats))
	for _, c := range cats {
		if c.Hidden {
			continue
		}
		name := strings.TrimPrefix(c.Category, "Category:")
		if name != "" {
			out = append(out, name)
		}
	}
	return out
}

// nodeFromPage converts an API page into the public Node view.
func (s *Service) nodeFromPage(lang string, p *apiPage, requested string) Node {
	cats := categoryNames(p.Categories)
	n := Node{
		Title:          p.Title,
		PageID:         p.PageID,
		URL:            PageURL(lang, p.Title),
		Description:    p.Description,
		Extract:        truncate(p.Extract, 600),
		Thumbnail:      "",
		Length:         p.Length,
		ViewsPerDay:    math.Round(viewsPerDay(p.PageViews)*10) / 10,
		LangLinks:      p.LangLinks,
		Disambiguation: p.PageProps["disambiguation"] != "",
	}
	if requested != "" && requested != p.Title {
		n.Requested = requested
	}
	if p.Thumbnail != nil {
		n.Thumbnail = p.Thumbnail.Source
	}
	n.Importance = math.Round(importance(n.ViewsPerDay, n.LangLinks, n.Length)*1000) / 1000
	n.Type = Classify(p.Description, cats)
	n.TypeLabel = TypeLabel(n.Type)
	return n
}

// ---------------------------------------------------------------------------------------------
// Expand

// ExpandOptions controls an expansion.
type ExpandOptions struct {
	// Limit caps the number of returned outgoing links.
	Limit int
	// IncludeIncoming also returns pages that link to the page.
	IncludeIncoming bool
	// MaxMeta caps how many neighbours get metadata (0 = default).
	MaxMeta int
	// Light skips external links (reference statistics) to cut upstream calls.
	Light bool
}

// maxMetaTitles bounds how many neighbours get metadata per expansion.
const maxMetaTitles = 300

// minLeadLinks is how many lead-section links make the full link list
// unnecessary for a light expansion.
const minLeadLinks = 24

// Expand returns a page, its ranked outgoing links and (optionally) its
// incoming links. Relation weights are server-side so every client agrees.
func (s *Service) Expand(ctx context.Context, lang, title string, o ExpandOptions) (*ExpandResult, error) {
	lang = s.Lang(lang)
	if lang == "" {
		return nil, ErrBadRequest("invalid language code")
	}
	req := normalizeTitle(title)
	if req == "" || len([]rune(req)) > 255 {
		return nil, ErrBadRequest("missing or invalid title")
	}
	if o.Limit <= 0 {
		o.Limit = 40
	}
	o.Limit = min(max(o.Limit, 10), s.opts.MaxExpandLinks)
	if s.isMissing(lang, req) {
		return nil, ErrNotFound
	}

	key := fmt.Sprintf("expand:%s:%s:%d:%t:%d:%t", lang, req, o.Limit, o.IncludeIncoming, o.MaxMeta, o.Light)
	res, hit, err := cachedJSON(ctx, s.cache, key, s.opts.CacheTTL, func() (*ExpandResult, error) {
		return s.expandUncached(ctx, lang, req, o)
	})
	if err == ErrNotFound {
		s.markMissing(lang, req)
		return nil, err
	}
	if err != nil {
		return nil, err
	}
	res.CacheHit = hit
	return res, nil
}

// expandUncached performs the actual work: page+links, lead section and
// backlinks are fetched in parallel, then merged and weighted.
func (s *Service) expandUncached(ctx context.Context, lang, req string, o ExpandOptions) (*ExpandResult, error) {
	start := time.Now()

	var (
		page     *apiPage
		ld       leadData
		back     []string
		errPage  error
		errLead  error
		errBack  error
		metas    map[string]*apiPage
		errMeta  error
		backMeta map[string]*apiPage
		wg       sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		ld, errLead = s.lead(ctx, lang, req)
		// A rich lead section already supplies the strongest links, so a light
		// expansion can skip paging through the page's full link list, which
		// costs many requests on large articles.
		if o.Light && errLead == nil && len(ld.Links) >= minLeadLinks {
			var m map[string]*apiPage
			if m, errPage = s.meta(ctx, lang, []string{ld.Title}, false); errPage == nil {
				page = m[normalizeTitle(ld.Title)]
			}
			if page != nil || errPage != nil {
				return
			}
		}
		page, errPage = s.pageLinks(ctx, lang, req, o.Light)
	}()
	go func() {
		defer wg.Done()
		if o.IncludeIncoming {
			back, errBack = s.backlinks(ctx, lang, req, s.opts.MaxIncoming)
		}
	}()
	wg.Wait()

	if errPage != nil {
		return nil, errPage
	}
	if page.Missing || page.Invalid {
		return nil, ErrNotFound
	}
	// The lead section is an enrichment; a failure there only costs zones.
	if errLead != nil && errLead != ErrNotFound {
		ld = leadData{}
	}
	// Incoming links are optional too; a failure just drops them.
	if errBack != nil {
		back = nil
	}

	cats := categoryNames(page.Categories)
	if len(cats) == 0 && len(ld.Categories) > 0 {
		for _, c := range ld.Categories {
			if !c.Hidden && c.Title != "" {
				cats = append(cats, strings.TrimPrefix(c.Title, "Category:"))
			}
		}
	}
	node := s.nodeFromPage(lang, page, req)
	if node.Extract == "" {
		node.Extract = ld.Text
	}

	leadIdx := make(map[string]*LeadLink, len(ld.Links))
	for i := range ld.Links {
		leadIdx[ld.Links[i].Title] = &ld.Links[i]
	}

	// Unique article-namespace targets; lead links first so the metadata
	// cap keeps the most relevant ones.
	seen := map[string]bool{}
	var titles []string
	for _, l := range ld.Links {
		if l.Title != page.Title && !seen[l.Title] {
			seen[l.Title] = true
			titles = append(titles, l.Title)
		}
	}
	total := len(titles)
	for _, l := range page.Links {
		if l.NS != 0 || l.Title == page.Title || seen[l.Title] {
			continue
		}
		seen[l.Title] = true
		titles = append(titles, l.Title)
		total++
	}
	limitMeta := maxMetaTitles
	if o.MaxMeta > 0 && o.MaxMeta < limitMeta {
		limitMeta = o.MaxMeta
	}
	if len(titles) > limitMeta {
		titles = titles[:limitMeta]
	}

	wg.Add(2)
	go func() {
		defer wg.Done()
		metas, errMeta = s.meta(ctx, lang, titles, false)
	}()
	go func() {
		defer wg.Done()
		if len(back) > 0 {
			if m, err := s.meta(ctx, lang, back, false); err == nil {
				backMeta = m
			}
		}
	}()
	wg.Wait()
	if errMeta != nil {
		return nil, errMeta
	}

	res := &ExpandResult{
		Node:       node,
		Lang:       lang,
		TotalLinks: total,
		Categories: cats,
		RefDomains: domainCounts([]string(page.ExtLinks), 12),
		RefCount:   len(page.ExtLinks),
		FetchedAt:  time.Now().UTC(),
		Links:      []Link{},
		Incoming:   []Link{},
	}

	for _, t := range titles {
		p := metas[t]
		if p == nil || p.Missing || p.Invalid || p.PageProps["disambiguation"] != "" || p.Title == page.Title {
			continue
		}
		zone, mentions := ZoneBody, 0
		if ll := leadIdx[t]; ll != nil {
			zone, mentions = ll.Zone, ll.Mentions
		}
		l := Link{Node: s.nodeFromPage(lang, p, t), Zone: zone, Mentions: mentions}
		l.Weight = linkWeight(zone, mentions, l.Importance, isListTitle(l.Title), isGenericTitle(l.Title))
		l.Reason = linkReason(zone, mentions, l.Importance)
		res.Links = append(res.Links, l)
	}
	sortLinks(res.Links)
	if len(res.Links) > o.Limit {
		res.Links = res.Links[:o.Limit]
	}

	for _, t := range back {
		p := backMeta[t]
		if p == nil || p.Missing || p.Invalid || p.PageProps["disambiguation"] != "" || p.Title == page.Title {
			continue
		}
		l := Link{Node: s.nodeFromPage(lang, p, t), Zone: ZoneIncoming}
		l.Weight = linkWeight(ZoneIncoming, 0, l.Importance, isListTitle(l.Title), isGenericTitle(l.Title))
		l.Reason = linkReason(ZoneIncoming, 0, l.Importance)
		res.Incoming = append(res.Incoming, l)
	}
	sortLinks(res.Incoming)

	res.ElapsedMS = time.Since(start).Milliseconds()
	return res, nil
}

func sortLinks(links []Link) {
	sort.SliceStable(links, func(i, j int) bool {
		if links[i].Weight != links[j].Weight {
			return links[i].Weight > links[j].Weight
		}
		return links[i].Title < links[j].Title
	})
}

var zoneBase = map[string]float64{
	ZoneLead: 1.0, ZoneInfobox: 0.62, ZoneBody: 0.42, ZoneIncoming: 0.5, ZoneHatnote: 0.12,
}

// linkWeight maps (where the link appears, how often, how notable the
// target is) to a relation strength in [0, 1]. Lead links are strongest,
// repeated mentions and notable targets strengthen a link, "List of" pages
// weaken it.
func linkWeight(zone string, mentions int, importance float64, listArticle, generic bool) float64 {
	base, ok := zoneBase[zone]
	if !ok {
		base = zoneBase[ZoneBody]
	}
	if mentions < 1 {
		mentions = 1
	}
	repetition := 1 + 0.4*float64(min(mentions-1, 4))
	w := base * repetition * (0.55 + 0.45*importance)
	if listArticle {
		w *= 0.55
	}
	if generic {
		w *= 0.4
	}
	return math.Round(math.Min(w/2.6, 1)*1000) / 1000
}

func linkReason(zone string, mentions int, importance float64) string {
	var where string
	switch zone {
	case ZoneLead:
		where = "in the lead section"
	case ZoneInfobox:
		where = "in the infobox"
	case ZoneHatnote:
		where = "in a hatnote"
	case ZoneIncoming:
		where = "back to this page"
	default:
		where = "in the article body"
	}
	verb := "linked "
	if zone == ZoneIncoming {
		verb = "links "
	}
	s := verb + where
	if mentions > 1 {
		s += fmt.Sprintf(" ×%d", mentions)
	}
	switch {
	case importance >= 0.65:
		s += " · major topic"
	case importance >= 0.45:
		s += " · notable"
	}
	return s
}

func isListTitle(t string) bool {
	return strings.HasPrefix(t, "List of ") || strings.HasPrefix(t, "Lists of ") || strings.HasPrefix(t, "Index of ") ||
		strings.HasPrefix(t, "Timeline of ") || strings.HasPrefix(t, "Glossary of ") || strings.HasPrefix(t, "Outline of ")
}

// domainCounts aggregates the hosts of external links.
func domainCounts(links []string, top int) []DomainCount {
	counts := map[string]int{}
	for _, l := range links {
		if h := hostOf(l); h != "" {
			counts[h]++
		}
	}
	out := make([]DomainCount, 0, len(counts))
	for d, c := range counts {
		out = append(out, DomainCount{Domain: d, Count: c})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Domain < out[j].Domain
	})
	if len(out) > top {
		out = out[:top]
	}
	return out
}

// pageLinks fetches a page with every outgoing link and external link,
// following continuation, and caches the merged result.
func (s *Service) pageLinks(ctx context.Context, lang, title string, light bool) (*apiPage, error) {
	ld, _, err := cachedJSON(ctx, s.cache, fmt.Sprintf("links:%s:%s:%t", lang, title, light), s.opts.CacheTTL, func() (*apiPage, error) {
		params := url.Values{
			"prop":        {linkProps(light)},
			"titles":      {title},
			"plnamespace": {"0"},
			"pllimit":     {"max"},
			"ellimit":     {"max"},
			"piprop":      {"thumbnail"},
			"pithumbsize": {"320"},
			"pilimit":     {"1"},
			"pvipdays":    {"30"},
			"ppprop":      {"wikibase_item|disambiguation"},
			"cllimit":     {"max"},
			"clshow":      {"!hidden"},
			"redirects":   {"1"},
		}
		var merged *apiPage
		normalized, redirects := map[string]string{}, map[string]string{}
		err := s.client.query(ctx, lang, params, 8, func(q *apiQuery) error {
			for _, m := range q.Normalized {
				normalized[m.From] = m.To
			}
			for _, m := range q.Redirects {
				redirects[m.From] = m.To
			}
			for i := range q.Pages {
				p := q.Pages[i]
				if merged == nil {
					merged = &apiPage{}
					*merged = p
					continue
				}
				if p.PageID == merged.PageID {
					merged.Links = append(merged.Links, p.Links...)
					merged.ExtLinks = append(merged.ExtLinks, p.ExtLinks...)
					merged.Categories = append(merged.Categories, p.Categories...)
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		if merged == nil {
			return nil, ErrNotFound
		}
		// Deduplicate (continuation can re-send categories).
		seenCat := map[string]bool{}
		cats := merged.Categories[:0]
		for _, c := range merged.Categories {
			if !seenCat[c.Category] {
				seenCat[c.Category] = true
				cats = append(cats, c)
			}
		}
		merged.Categories = cats
		return merged, nil
	})
	if err != nil {
		return nil, err
	}
	return ld, nil
}

// lead fetches and parses the lead section of a page.
func (s *Service) lead(ctx context.Context, lang, title string) (leadData, error) {
	ld, _, err := cachedJSON(ctx, s.cache, "lead:"+lang+":"+title, s.opts.CacheTTL, func() (leadData, error) {
		p, err := s.client.parse(ctx, lang, url.Values{
			"page":               {title},
			"prop":               {"text|categories"},
			"section":            {"0"},
			"redirects":          {"1"},
			"disableeditsection": {"1"},
			"disabletoc":         {"1"},
		})
		if err != nil {
			return leadData{}, err
		}
		links, text := ParseLead(p.Text)
		return leadData{Links: links, Text: text, Title: p.Title}, nil
	})
	return ld, err
}

// backlinks returns titles of pages linking to the page (oldest first by
// page id; the client ranks them by importance).
func (s *Service) backlinks(ctx context.Context, lang, title string, limit int) ([]string, error) {
	ld, _, err := cachedJSON(ctx, s.cache, fmt.Sprintf("backlinks:%s:%s:%d", lang, title, limit), s.opts.CacheTTL, func() ([]string, error) {
		params := url.Values{
			"list":          {"backlinks"},
			"bltitle":       {title},
			"blnamespace":   {"0"},
			"bllimit":       {fmt.Sprint(limit)},
			"blfilterredir": {"nonredirects"},
		}
		var out []string
		err := s.client.query(ctx, lang, params, 1, func(q *apiQuery) error {
			for _, b := range q.Backlinks {
				if b.NS == 0 && b.Title != title {
					out = append(out, b.Title)
				}
			}
			return nil
		})
		return out, err
	})
	if err != nil {
		return nil, err
	}
	return ld, nil
}

// ---------------------------------------------------------------------------------------------
// Search & random

// Search returns autocomplete suggestions.
func (s *Service) Search(ctx context.Context, lang, query string, limit int) (*SearchResult, error) {
	lang = s.Lang(lang)
	if lang == "" {
		return nil, ErrBadRequest("invalid language code")
	}
	query = strings.TrimSpace(query)
	res := &SearchResult{Query: query, Lang: lang, Hits: []SearchHit{}}
	if query == "" {
		return res, nil
	}
	if len([]rune(query)) > 300 {
		return nil, ErrBadRequest("query too long")
	}
	limit = min(max(limit, 1), 20)

	key := fmt.Sprintf("search:%s:%s:%d", lang, strings.ToLower(query), limit)
	out, _, err := cachedJSON(ctx, s.cache, key, s.opts.SearchTTL, func() (*SearchResult, error) {
		params := url.Values{
			"list":        {"search"},
			"srsearch":    {query},
			"srlimit":     {fmt.Sprint(limit)},
			"srnamespace": {"0"},
			"srprop":      {"snippet|wordcount"},
		}
		r := &SearchResult{Query: query, Lang: lang, Hits: []SearchHit{}}
		err := s.client.query(ctx, lang, params, 1, func(q *apiQuery) error {
			r.TotalHits = q.SearchInfo.TotalHits
			r.Suggestion = q.SearchInfo.Suggestion
			for _, h := range q.Search {
				r.Hits = append(r.Hits, SearchHit{
					Title: h.Title, PageID: h.PageID, Snippet: sanitizeSnippet(h.Snippet), WordCount: h.WordCount, URL: PageURL(lang, h.Title),
				})
			}
			return nil
		})
		return r, err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

var searchMatchRe = regexp.MustCompile(`<span class="searchmatch">(.*?)</span>`)

// sanitizeSnippet turns Wikipedia's search highlight spans into <mark> and
// removes every other tag. The text itself arrives HTML-escaped from the API.
func sanitizeSnippet(s string) string {
	s = searchMatchRe.ReplaceAllString(s, "\x01$1\x02")
	var b strings.Builder
	inTag := false
	for _, c := range s {
		switch {
		case c == '<':
			inTag = true
		case c == '>':
			inTag = false
		case inTag:
		case c == '\x01':
			b.WriteString("<mark>")
		case c == '\x02':
			b.WriteString("</mark>")
		default:
			b.WriteRune(c)
		}
	}
	return b.String()
}

// RandomTitle returns a random article title.
func (s *Service) RandomTitle(ctx context.Context, lang string) (string, error) {
	lang = s.Lang(lang)
	if lang == "" {
		return "", ErrBadRequest("invalid language code")
	}
	params := url.Values{
		"list":          {"random"},
		"rnnamespace":   {"0"},
		"rnfilterredir": {"nonredirects"},
		"rnlimit":       {"1"},
	}
	var title string
	err := s.client.query(ctx, lang, params, 1, func(q *apiQuery) error {
		if len(q.Random) > 0 {
			title = q.Random[0].Title
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if title == "" {
		return "", ErrUpstream("no random page")
	}
	return title, nil
}

var genericTitles = map[string]bool{
	"Digital object identifier": true, "ISBN": true, "ISSN": true, "OCLC": true, "PMID": true, "Doi (identifier)": true,
	"URL": true, "Wayback Machine": true, "JSTOR": true, "Wikidata": true, "Wikimedia Commons": true, "Integrated Authority File": true,
	"Library of Congress Control Number": true, "VIAF": true, "Bibcode": true, "S2CID": true, "Hdl (identifier)": true,
}

// isGenericTitle flags identifier/bibliographic hubs and bare years: pages
// that nearly everything links to and which say little about a topic.
func isGenericTitle(t string) bool {
	if genericTitles[t] {
		return true
	}
	if len(t) >= 3 && len(t) <= 4 {
		for _, r := range t {
			if r < '0' || r > '9' {
				return false
			}
		}
		return true
	}
	return false
}

// linkProps is the property list of a page-links request.
func linkProps(light bool) string {
	p := "links|pageimages|description|pageprops|info|pageviews|langlinkscount|categories"
	if !light {
		p = "links|extlinks|" + p[len("links|"):]
	}
	return p
}
