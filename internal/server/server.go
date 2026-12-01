// Package server wires the Wikipedia service to an HTTP API and serves the
// embedded single-page front-end.
package server

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"constella/internal/config"
	"constella/internal/wiki"
)

// Server is the HTTP application.
type Server struct {
	cfg           config.Config
	svc           *wiki.Service
	log           *slog.Logger
	static        fs.FS
	started       time.Time
	maxCrawlNodes int

	requests atomic.Int64
	crawls   atomic.Int64
	active   atomic.Int64
}

// New builds a Server. static is the root of the front-end files.
func New(cfg config.Config, svc *wiki.Service, static fs.FS, log *slog.Logger) *Server {
	return &Server{cfg: cfg, svc: svc, log: log, static: static, started: time.Now(), maxCrawlNodes: 400}
}

// Handler returns the fully wrapped http.Handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("GET /api/stats", s.handleStats)
	mux.HandleFunc("GET /api/search", s.handleSearch)
	mux.HandleFunc("GET /api/random", s.handleRandom)
	mux.HandleFunc("GET /api/expand", s.handleExpand)
	mux.HandleFunc("GET /api/article", s.handleArticle)
	mux.HandleFunc("POST /api/crawl", s.handleCrawl)
	mux.HandleFunc("POST /api/admin/flush", s.handleFlush)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		s.writeError(w, &wiki.Error{Status: 404, Code: "not_found", Message: "unknown endpoint"})
	})
	mux.Handle("/", s.staticHandler())

	var h http.Handler = mux
	h = s.gzip(h)
	h = s.cors(h)
	h = s.security(h)
	h = s.logging(h)
	h = s.recoverer(h)
	return h
}

// ---------------------------------------------------------------- handlers

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "uptimeSec": int64(time.Since(s.started).Seconds())})
}

func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	writeJSON(w, http.StatusOK, map[string]any{
		"uptimeSec":     int64(time.Since(s.started).Seconds()),
		"requests":      s.requests.Load(),
		"crawls":        s.crawls.Load(),
		"activeCrawls":  s.active.Load(),
		"upstreamCalls": s.svc.UpstreamCalls(),
		"cache":         s.svc.Cache().Stats(),
		"goroutines":    runtime.NumGoroutine(),
		"heapMb":        m.HeapAlloc >> 20,
		"go":            runtime.Version(),
	})
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit == 0 {
		limit = 8
	}
	res, err := s.svc.Search(r.Context(), q.Get("lang"), q.Get("q"), limit)
	if err != nil {
		s.writeError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=300")
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleRandom(w http.ResponseWriter, r *http.Request) {
	t, err := s.svc.RandomTitle(r.Context(), r.URL.Query().Get("lang"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"title": t})
}

func (s *Server) handleExpand(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	res, err := s.svc.Expand(r.Context(), q.Get("lang"), q.Get("title"), wiki.ExpandOptions{
		Limit:           limit,
		IncludeIncoming: q.Get("incoming") == "1" || q.Get("incoming") == "true",
	})
	if err != nil {
		s.writeError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=600")
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleArticle(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	res, err := s.svc.Article(r.Context(), q.Get("lang"), q.Get("title"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=600")
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleFlush(w http.ResponseWriter, r *http.Request) {
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if s.cfg.AdminToken == "" || subtle.ConstantTimeCompare([]byte(tok), []byte(s.cfg.AdminToken)) != 1 {
		s.writeError(w, &wiki.Error{Status: 403, Code: "forbidden", Message: "admin token required"})
		return
	}
	s.svc.FlushCache()
	writeJSON(w, http.StatusOK, map[string]string{"status": "flushed"})
}

// ---------------------------------------------------------------- static

func (s *Server) staticHandler() http.Handler {
	fileServer := http.FileServer(http.FS(s.static))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/favicon.ico" {
			r2 := r.Clone(r.Context())
			r2.URL.Path = "/favicon.svg"
			r = r2
		}
		p := strings.TrimPrefix(r.URL.Path, "/")
		// Unknown, extension-less paths fall back to the SPA shell.
		if p != "" && !strings.Contains(p, ".") {
			r2 := r.Clone(r.Context())
			r2.URL.Path = "/"
			r = r2
		}
		switch {
		case s.cfg.Dev:
			w.Header().Set("Cache-Control", "no-store")
		case strings.HasPrefix(p, "lib/"):
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		default:
			w.Header().Set("Cache-Control", "public, max-age=300")
		}
		fileServer.ServeHTTP(w, r)
	})
}

// ---------------------------------------------------------------- middleware

type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = 200
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytes += int64(n)
	return n, err
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (s *Server) logging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		s.requests.Add(1)
		if r.URL.Path == "/api/crawl" {
			s.crawls.Add(1)
			s.active.Add(1)
			defer s.active.Add(-1)
		}
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		if strings.HasPrefix(r.URL.Path, "/api/") && r.URL.Path != "/api/health" {
			s.log.Info("request", "method", r.Method, "path", r.URL.Path, "query", r.URL.RawQuery,
				"status", sw.status, "bytes", sw.bytes, "ms", time.Since(start).Milliseconds())
		}
	})
}

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				if rec == http.ErrAbortHandler {
					panic(rec)
				}
				s.log.Error("panic", "err", fmt.Sprint(rec), "path", r.URL.Path)
				s.writeError(w, &wiki.Error{Status: 500, Code: "internal", Message: "internal error"})
			}
		}()
		next.ServeHTTP(w, r)
	})
}

var importMapRe = regexp.MustCompile(`(?s)<script type="importmap">(.*?)</script>`)

// importMapHash returns a CSP source for the inline import map in index.html.
func (s *Server) importMapHash() string {
	b, err := fs.ReadFile(s.static, "index.html")
	if err != nil {
		return ""
	}
	m := importMapRe.FindSubmatch(b)
	if m == nil {
		return ""
	}
	sum := sha256.Sum256(m[1])
	return " 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}

func (s *Server) security(next http.Handler) http.Handler {
	csp := "default-src 'self'; script-src 'self'" + s.importMapHash() + "; style-src 'self' 'unsafe-inline'; " +
		"img-src 'self' data: blob: https://upload.wikimedia.org https://thumb.wikimedia.org https://maps.wikimedia.org; " +
		"connect-src 'self'; font-src 'self' data:; object-src 'none'; base-uri 'self'; frame-ancestors 'self'; form-action 'self'"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) cors(next http.Handler) http.Handler {
	if len(s.cfg.CORSOrigins) == 0 {
		return next
	}
	allowed := map[string]bool{}
	for _, o := range s.cfg.CORSOrigins {
		allowed[o] = true
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if o := r.Header.Get("Origin"); o != "" && (allowed["*"] || allowed[o]) {
			w.Header().Set("Access-Control-Allow-Origin", o)
			w.Header().Add("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// gzip compresses compressible responses. Streaming (NDJSON) responses are
// left alone so every event is flushed immediately.
func (s *Server) gzip(next http.Handler) http.Handler {
	pool := sync.Pool{New: func() any { return gzip.NewWriter(io.Discard) }}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") || r.URL.Path == "/api/crawl" ||
			r.Header.Get("Range") != "" || r.Method == http.MethodHead {
			next.ServeHTTP(w, r)
			return
		}
		gw := &gzipWriter{ResponseWriter: w, pool: &pool}
		defer gw.close()
		next.ServeHTTP(gw, r)
	})
}

type gzipWriter struct {
	http.ResponseWriter
	pool   *sync.Pool
	zw     *gzip.Writer
	wrote  bool
	passth bool
}

func compressible(ct string) bool {
	for _, p := range []string{"text/", "application/json", "application/javascript", "text/javascript", "image/svg+xml", "application/xml"} {
		if strings.HasPrefix(ct, p) {
			return true
		}
	}
	return false
}

func (g *gzipWriter) start() {
	if g.wrote {
		return
	}
	g.wrote = true
	h := g.Header()
	if h.Get("Content-Encoding") == "" && compressible(h.Get("Content-Type")) {
		h.Del("Content-Length")
		h.Set("Content-Encoding", "gzip")
		h.Add("Vary", "Accept-Encoding")
		g.zw = g.pool.Get().(*gzip.Writer)
		g.zw.Reset(g.ResponseWriter)
	} else {
		g.passth = true
	}
}

func (g *gzipWriter) WriteHeader(code int) {
	if !g.wrote {
		if g.Header().Get("Content-Type") == "" && code != http.StatusNoContent && code != http.StatusNotModified {
			// Let Write sniff the type first.
			g.ResponseWriter.WriteHeader(code)
			g.wrote, g.passth = true, true
			return
		}
		if code == http.StatusNoContent || code == http.StatusNotModified {
			g.wrote, g.passth = true, true
		} else {
			g.start()
		}
	}
	g.ResponseWriter.WriteHeader(code)
}

func (g *gzipWriter) Write(b []byte) (int, error) {
	if !g.wrote {
		if g.Header().Get("Content-Type") == "" {
			g.Header().Set("Content-Type", http.DetectContentType(b))
		}
		g.start()
	}
	if g.zw != nil {
		return g.zw.Write(b)
	}
	return g.ResponseWriter.Write(b)
}

func (g *gzipWriter) Flush() {
	if g.zw != nil {
		_ = g.zw.Flush()
	}
	if f, ok := g.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (g *gzipWriter) Unwrap() http.ResponseWriter { return g.ResponseWriter }

func (g *gzipWriter) close() {
	if g.zw != nil {
		_ = g.zw.Close()
		g.pool.Put(g.zw)
	}
}

// ---------------------------------------------------------------- helpers

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) writeError(w http.ResponseWriter, err error) {
	var we *wiki.Error
	switch {
	case errors.As(err, &we):
	case errors.Is(err, context.Canceled):
		we = &wiki.Error{Status: 499, Code: "canceled", Message: "request canceled"}
	case errors.Is(err, context.DeadlineExceeded):
		we = &wiki.Error{Status: 504, Code: "timeout", Message: "upstream timed out"}
	default:
		s.log.Error("request failed", "err", err)
		we = wiki.ErrUpstream("upstream request failed")
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, we.Status, map[string]any{"error": we})
}

// Run serves until ctx is cancelled, then shuts down gracefully.
func (s *Server) Run(ctx context.Context) error {
	srv := &http.Server{
		Addr:              s.cfg.Addr,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       s.cfg.ReadTimeout,
		WriteTimeout:      s.cfg.WriteTimeout,
		IdleTimeout:       s.cfg.IdleTimeout,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	s.log.Info("listening", "addr", s.cfg.Addr)
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), s.cfg.ShutdownTimeout)
	defer cancel()
	s.log.Info("shutting down")
	return srv.Shutdown(sctx)
}
