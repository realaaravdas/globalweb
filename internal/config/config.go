// Package config loads Wikinova's runtime configuration from environment
// variables (prefixed WIKINOVA_) with flag overrides applied in main.
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// DefaultUserAgent is sent to the Wikimedia APIs. Wikimedia's User-Agent
// policy asks for a descriptive agent with contact information; override it
// with WIKINOVA_USER_AGENT when running a public instance.
const DefaultUserAgent = "Wikinova/0.1 (relationship explorer for Wikipedia; operator contact not configured) go-http"

// Config holds every tunable of the server.
type Config struct {
	// Addr is the listen address, e.g. ":8080" or "127.0.0.1:9000".
	Addr string
	// CacheSizeMB bounds the in-memory Wikipedia response cache.
	CacheSizeMB int
	// CacheTTL is how long link/metadata responses stay fresh.
	CacheTTL time.Duration
	// CacheFile is the on-disk snapshot of the cache ("" = disabled).
	CacheFile string
	// ArticleTTL is how long rendered articles stay fresh.
	ArticleTTL time.Duration
	// SearchTTL is how long search suggestions stay fresh.
	SearchTTL time.Duration
	// WikiRPS is the sustained request rate towards each Wikimedia API.
	WikiRPS float64
	// WikiBurst is the burst size of the Wikimedia rate limiter.
	WikiBurst int
	// UpstreamTimeout bounds a single Wikimedia HTTP request.
	UpstreamTimeout time.Duration
	// UserAgent is the HTTP User-Agent sent upstream.
	UserAgent string
	// DefaultLang is the Wikipedia language edition used when none is given.
	DefaultLang string
	// CORSOrigins lists origins allowed to call the API cross-origin (for a
	// separately hosted static front-end). Empty means same-origin only.
	CORSOrigins []string
	// AdminToken guards mutating endpoints (cache flush). Empty disables them.
	AdminToken string
	// MaxExpandLinks caps how many neighbours a single expand call returns.
	MaxExpandLinks int
	// MaxIncoming caps how many incoming links (backlinks) are fetched.
	MaxIncoming int
	// ReadTimeout, WriteTimeout and IdleTimeout configure the HTTP server.
	ReadTimeout  time.Duration
	WriteTimeout time.Duration
	IdleTimeout  time.Duration
	// ShutdownTimeout bounds graceful shutdown.
	ShutdownTimeout time.Duration
	// LogFormat is "text" or "json".
	LogFormat string
	// Dev disables browser caching of static assets when true.
	Dev bool
}

// FromEnv builds a Config from WIKINOVA_* environment variables, applying
// defaults for anything that is unset.
func FromEnv() Config {
	c := Config{
		Addr:            env("WIKINOVA_ADDR", ":"+env("PORT", "8080")), // PORT is set by most hosts
		CacheSizeMB:     envInt("WIKINOVA_CACHE_MB", 128),
		CacheTTL:        envDur("WIKINOVA_CACHE_TTL", 6*time.Hour),
		ArticleTTL:      envDur("WIKINOVA_ARTICLE_TTL", 12*time.Hour),
		SearchTTL:       envDur("WIKINOVA_SEARCH_TTL", 15*time.Minute),
		WikiRPS:         envFloat("WIKINOVA_WIKI_RPS", 5),
		WikiBurst:       envInt("WIKINOVA_WIKI_BURST", 3),
		UpstreamTimeout: envDur("WIKINOVA_UPSTREAM_TIMEOUT", 15*time.Second),
		UserAgent:       env("WIKINOVA_USER_AGENT", DefaultUserAgent),
		DefaultLang:     env("WIKINOVA_DEFAULT_LANG", "en"),
		MaxExpandLinks:  envInt("WIKINOVA_MAX_EXPAND_LINKS", 60),
		MaxIncoming:     envInt("WIKINOVA_MAX_INCOMING", 40),
		ReadTimeout:     envDur("WIKINOVA_READ_TIMEOUT", 20*time.Second),
		WriteTimeout:    envDur("WIKINOVA_WRITE_TIMEOUT", 60*time.Second),
		IdleTimeout:     envDur("WIKINOVA_IDLE_TIMEOUT", 120*time.Second),
		ShutdownTimeout: envDur("WIKINOVA_SHUTDOWN_TIMEOUT", 15*time.Second),
		LogFormat:       strings.ToLower(env("WIKINOVA_LOG_FORMAT", "text")),
		Dev:             envBool("WIKINOVA_DEV", false),
	}
	if origins := strings.TrimSpace(os.Getenv("WIKINOVA_CORS_ORIGINS")); origins != "" {
		for _, o := range strings.Split(origins, ",") {
			if o = strings.TrimSpace(o); o != "" {
				c.CORSOrigins = append(c.CORSOrigins, o)
			}
		}
	}
	c.CacheFile = cacheFilePath(os.Getenv("WIKINOVA_CACHE_FILE"))
	c.AdminToken = os.Getenv("WIKINOVA_ADMIN_TOKEN")
	c.sanitize()
	return c
}

func (c *Config) sanitize() {
	if c.CacheSizeMB <= 0 {
		c.CacheSizeMB = 1
	}
	if c.WikiRPS <= 0 {
		c.WikiRPS = 1
	}
	if c.WikiBurst <= 0 {
		c.WikiBurst = 1
	}
	if c.MaxExpandLinks <= 0 {
		c.MaxExpandLinks = 60
	}
	if c.MaxExpandLinks > 500 {
		c.MaxExpandLinks = 500
	}
	if c.MaxIncoming <= 0 {
		c.MaxIncoming = 40
	}
	if c.MaxIncoming > 500 {
		c.MaxIncoming = 500
	}
	if !ValidLang(c.DefaultLang) {
		c.DefaultLang = "en"
	}
	if c.LogFormat != "json" {
		c.LogFormat = "text"
	}
}

// CacheBytes returns the cache budget in bytes.
func (c *Config) CacheBytes() int64 {
	return int64(c.CacheSizeMB) << 20
}

var langRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,15}$`)

// ValidLang reports whether lang is a plausible Wikipedia language code
// (two or more lowercase letters, optionally with digits/hyphens). It is a
// safety check: the code becomes a subdomain of wikipedia.org.
func ValidLang(lang string) bool {
	return langRe.MatchString(lang) && !strings.Contains(lang, "--")
}

// Summary returns a human-readable one-line description for startup logs.
func (c *Config) Summary() string {
	return fmt.Sprintf("addr=%s cache=%dMB wiki_rps=%.0f lang=%s cors=%v",
		c.Addr, c.CacheSizeMB, c.WikiRPS, c.DefaultLang, c.CORSOrigins)
}

func env(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func envFloat(key string, def float64) float64 {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			return f
		}
	}
	return def
}

func envBool(key string, def bool) bool {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		b, err := strconv.ParseBool(v)
		if err == nil {
			return b
		}
	}
	return def
}

func envDur(key string, def time.Duration) time.Duration {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
		// Plain integers are treated as seconds for convenience.
		if n, err := strconv.Atoi(v); err == nil {
			return time.Duration(n) * time.Second
		}
	}
	return def
}

// cacheFilePath resolves WIKINOVA_CACHE_FILE: unset means the per-user cache
// directory, "off" disables persistence, anything else is used verbatim.
func cacheFilePath(v string) string {
	switch strings.TrimSpace(v) {
	case "":
		if dir, err := os.UserCacheDir(); err == nil {
			return filepath.Join(dir, "wikinova", "cache.gz")
		}
		return ""
	case "off", "none", "false":
		return ""
	}
	return strings.TrimSpace(v)
}
