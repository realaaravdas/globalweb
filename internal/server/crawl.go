package server

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"wikinova/internal/wiki"
)

// crawlRequest is the body of POST /api/crawl.
type crawlRequest struct {
	Title    string   `json:"title"`
	Lang     string   `json:"lang"`
	Depth    int      `json:"depth"`    // hops to follow from the root (1-4)
	Breadth  int      `json:"breadth"`  // new neighbours adopted per expanded node
	MaxNodes int      `json:"maxNodes"` // hard cap on new nodes
	Incoming bool     `json:"incoming"` // also use pages that link *to* a node
	Known    []string `json:"known"`    // titles the client already has
	Expanded []string `json:"expanded"` // known titles the client has already expanded (for cross-links)
}

// event is one NDJSON line of the crawl stream.
type event struct {
	Type       string     `json:"type"`
	Node       *wiki.Node `json:"node,omitempty"`
	Depth      int        `json:"depth,omitempty"`
	Parent     string     `json:"parent,omitempty"`
	Source     string     `json:"source,omitempty"`
	Target     string     `json:"target,omitempty"`
	Weight     float64    `json:"weight,omitempty"`
	Zone       string     `json:"zone,omitempty"`
	Reason     string     `json:"reason,omitempty"`
	Mutual     bool       `json:"mutual,omitempty"`
	Expanded   int        `json:"expanded,omitempty"`
	Nodes      int        `json:"nodes,omitempty"`
	Edges      int        `json:"edges,omitempty"`
	Queued     int        `json:"queued,omitempty"`
	Message    string     `json:"message,omitempty"`
	Title      string     `json:"title,omitempty"`
	Code       string     `json:"code,omitempty"`
	Categories []string   `json:"categories,omitempty"`
	TotalLinks int        `json:"totalLinks,omitempty"`
	RefCount   int        `json:"refCount,omitempty"`
	ElapsedMS  int64      `json:"elapsedMs,omitempty"`
}

// crawler holds the state of one streaming crawl.
type crawler struct {
	svc  *wiki.Service
	req  crawlRequest
	emit func(event) bool

	mu       sync.Mutex
	depth    map[string]int                // every title in the graph -> depth
	isNew    map[string]bool               // titles the client does not have yet
	links    map[string]map[string]float64 // expanded title -> neighbour -> weight
	edges    map[string]bool
	nodes    int
	edgeN    int
	expanded int
	newNodes int
	stopped  bool
}

func edgeKey(a, b string) string {
	if a > b {
		a, b = b, a
	}
	return a + "\x00" + b
}

func (c *crawler) send(e event) {
	if !c.emit(e) {
		c.mu.Lock()
		c.stopped = true
		c.mu.Unlock()
	}
}

// addEdgeLocked records an edge once and returns the event to send.
func (c *crawler) addEdgeLocked(a, b string, l wiki.Link, mutual bool) (event, bool) {
	k := edgeKey(a, b)
	if a == b || c.edges[k] {
		return event{}, false
	}
	c.edges[k] = true
	c.edgeN++
	return event{Type: "edge", Source: a, Target: b, Weight: l.Weight, Zone: l.Zone, Reason: l.Reason, Mutual: mutual}, true
}

// run performs the breadth-first crawl, emitting nodes and edges as soon as
// they are discovered.
func (c *crawler) run(ctx context.Context) error {
	start := time.Now()
	root, err := c.svc.Expand(ctx, c.req.Lang, c.req.Title, c.expandOpts())
	if err != nil {
		return err
	}
	c.depth = map[string]int{}
	c.isNew = map[string]bool{}
	c.links = map[string]map[string]float64{}
	c.edges = map[string]bool{}
	for _, k := range c.req.Known {
		c.depth[k] = 0
	}
	c.loadKnownLinks(ctx)
	rootNode := root.Node
	rootNode.Requested = ""
	if _, known := c.depth[root.Title]; !known {
		c.depth[root.Title] = 0
		c.isNew[root.Title] = true
		c.newNodes++
		c.nodes++
		n := rootNode
		c.send(event{Type: "node", Node: &n, Depth: 0, Categories: root.Categories, TotalLinks: root.TotalLinks, RefCount: root.RefCount})
	}

	// Absorb the root, then expand each level concurrently, absorbing every
	// result the moment it arrives so stars appear while the crawl is running.
	pending := c.absorb(root, 0)
	for d := 1; d < c.req.Depth && len(pending) > 0; d++ {
		var next []string
		var nextMu sync.Mutex
		var wg sync.WaitGroup
		sem := make(chan struct{}, 3)
		for _, t := range pending {
			wg.Add(1)
			go func(t string) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				if ctx.Err() != nil {
					return
				}
				r, err := c.svc.Expand(ctx, c.req.Lang, t, c.expandOpts())
				if err != nil {
					c.send(event{Type: "warn", Title: t, Message: err.Error()})
					return
				}
				adopted := c.absorb(r, d)
				nextMu.Lock()
				next = append(next, adopted...)
				nextMu.Unlock()
			}(t)
		}
		wg.Wait()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		c.mu.Lock()
		stopped := c.stopped
		c.mu.Unlock()
		if stopped {
			return nil
		}
		pending = next
	}

	c.mu.Lock()
	done := event{Type: "done", Nodes: c.nodes, Edges: c.edgeN, Expanded: c.expanded, ElapsedMS: time.Since(start).Milliseconds()}
	c.mu.Unlock()
	c.send(done)
	return nil
}

// absorb takes the neighbours of an expanded node: it adopts the strongest
// unseen ones as new nodes (up to breadth), and adds an edge to every
// neighbour that is already part of the graph. It returns the titles that
// were adopted so the caller can expand them next.
func (c *crawler) absorb(res *wiki.ExpandResult, depth int) []string {
	// Merge outgoing and incoming links; links that exist in both
	// directions are mutual and get a boost.
	type cand struct {
		link   wiki.Link
		mutual bool
	}
	merged := map[string]*cand{}
	for _, l := range res.Links {
		merged[l.Title] = &cand{link: l}
	}
	for _, l := range res.Incoming {
		if m, ok := merged[l.Title]; ok {
			m.mutual = true
			m.link.Weight = min(1, m.link.Weight*1.3+0.05)
			m.link.Reason += " · links back"
			continue
		}
		merged[l.Title] = &cand{link: l}
	}
	cands := make([]*cand, 0, len(merged))
	for _, m := range merged {
		cands = append(cands, m)
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].link.Weight != cands[j].link.Weight {
			return cands[i].link.Weight > cands[j].link.Weight
		}
		return cands[i].link.Title < cands[j].link.Title
	})

	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return nil
	}
	c.expanded++
	weights := make(map[string]float64, len(cands))
	for _, m := range cands {
		weights[m.link.Title] = m.link.Weight
	}
	c.links[res.Title] = weights

	var out []event
	var adopted []string
	taken := 0
	for _, m := range cands {
		l := m.link
		if _, in := c.depth[l.Title]; in {
			if ev, ok := c.addEdgeLocked(res.Title, l.Title, l, m.mutual); ok {
				out = append(out, ev)
			}
			continue
		}
		if taken >= c.req.Breadth || c.newNodes >= c.req.MaxNodes || depth >= c.req.Depth {
			continue
		}
		taken++
		c.newNodes++
		c.nodes++
		c.depth[l.Title] = depth + 1
		c.isNew[l.Title] = true
		adopted = append(adopted, l.Title)
		n := l.Node
		out = append(out, event{Type: "node", Node: &n, Depth: depth + 1, Parent: res.Title})
		if ev, ok := c.addEdgeLocked(res.Title, l.Title, l, m.mutual); ok {
			out = append(out, ev)
		}
		// Earlier-expanded nodes may already link to the newcomer.
		for src, ws := range c.links {
			if src == res.Title {
				continue
			}
			if w, ok := ws[l.Title]; ok {
				cl := wiki.Link{Weight: w, Zone: wiki.ZoneBody, Reason: "linked from " + src}
				if ev, ok := c.addEdgeLocked(src, l.Title, cl, false); ok {
					out = append(out, ev)
				}
			}
		}
	}
	prog := event{Type: "progress", Expanded: c.expanded, Nodes: c.nodes, Edges: c.edgeN}
	c.mu.Unlock()

	for _, ev := range out {
		c.send(ev)
	}
	c.send(prog)
	return adopted
}

// handleCrawl streams a live, recursive crawl as newline-delimited JSON.
func (s *Server) handleCrawl(w http.ResponseWriter, r *http.Request) {
	var req crawlRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		s.writeError(w, wiki.ErrBadRequest("invalid JSON body"))
		return
	}
	req.Title = strings.TrimSpace(req.Title)
	if req.Title == "" {
		s.writeError(w, wiki.ErrBadRequest("title is required"))
		return
	}
	req.Depth = min(max(req.Depth, 1), 4)
	req.Breadth = min(max(req.Breadth, 1), 25)
	req.MaxNodes = min(max(req.MaxNodes, 5), s.maxCrawlNodes)
	if len(req.Known) > 5000 {
		req.Known = req.Known[:5000]
	}
	lang := s.svc.Lang(req.Lang)
	if lang == "" {
		s.writeError(w, wiki.ErrBadRequest("invalid language code"))
		return
	}
	req.Lang = lang

	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	var wmu sync.Mutex
	enc := json.NewEncoder(w)
	emit := func(e event) bool {
		wmu.Lock()
		defer wmu.Unlock()
		_ = rc.SetWriteDeadline(time.Now().Add(30 * time.Second))
		if err := enc.Encode(e); err != nil {
			return false
		}
		return rc.Flush() == nil
	}

	c := &crawler{svc: s.svc, req: req, emit: emit}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	if err := c.run(ctx); err != nil && ctx.Err() == nil {
		code, msg := "upstream_error", err.Error()
		if we, ok := err.(*wiki.Error); ok {
			code, msg = we.Code, we.Message
		}
		emit(event{Type: "error", Code: code, Message: msg})
	}
}

// expandOpts are the per-node expansion settings used by the crawl: a wide
// candidate list, but metadata for only the best ~48 links (one API batch) (the crawl adopts
// at most a few of them) keeps every step fast.
func (c *crawler) expandOpts() wiki.ExpandOptions {
	return wiki.ExpandOptions{Limit: 200, MaxMeta: 48, Light: true, IncludeIncoming: c.req.Incoming}
}

// loadKnownLinks restores the link maps of stars the client expanded earlier,
// so a new expansion also draws edges to (and from) those existing stars. The
// responses are normally served from the cache, so this costs no upstream
// traffic.
func (c *crawler) loadKnownLinks(ctx context.Context) {
	titles := c.req.Expanded
	if len(titles) > 80 {
		titles = titles[:80]
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for _, t := range titles {
		if t == c.req.Title {
			continue
		}
		wg.Add(1)
		go func(t string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			r, err := c.svc.Expand(ctx, c.req.Lang, t, c.expandOpts())
			if err != nil {
				return
			}
			ws := make(map[string]float64, len(r.Links))
			for _, l := range r.Links {
				ws[l.Title] = l.Weight
			}
			c.mu.Lock()
			c.links[r.Title] = ws
			c.mu.Unlock()
		}(t)
	}
	wg.Wait()
}
