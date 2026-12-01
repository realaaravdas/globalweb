// Command wikinova serves the Wikinova Wikipedia relationship explorer.
package main

import (
	"context"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"wikinova/internal/config"
	"wikinova/internal/server"
	"wikinova/internal/wiki"
	"wikinova/web"
)

func main() {
	cfg := config.FromEnv()
	addr := flag.String("addr", cfg.Addr, "listen address")
	webDir := flag.String("web", "", "serve the front-end from this directory instead of the embedded copy")
	dev := flag.Bool("dev", cfg.Dev, "disable browser caching")
	flag.Parse()
	cfg.Addr, cfg.Dev = *addr, *dev

	var h slog.Handler
	if cfg.LogFormat == "json" {
		h = slog.NewJSONHandler(os.Stderr, nil)
	} else {
		h = slog.NewTextHandler(os.Stderr, nil)
	}
	log := slog.New(h)

	var static fs.FS = web.FS()
	if *webDir != "" {
		static = os.DirFS(*webDir)
	}

	svc := wiki.NewService(wiki.Options{
		UserAgent: cfg.UserAgent, RPS: cfg.WikiRPS, Burst: cfg.WikiBurst, UpstreamTimeout: cfg.UpstreamTimeout,
		CacheTTL: cfg.CacheTTL, ArticleTTL: cfg.ArticleTTL, SearchTTL: cfg.SearchTTL, DefaultLang: cfg.DefaultLang,
		MaxExpandLinks: cfg.MaxExpandLinks, MaxIncoming: cfg.MaxIncoming, CacheBytes: cfg.CacheBytes(),
	})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	log.Info("starting wikinova", "config", cfg.Summary())
	if err := server.New(cfg, svc, static, log).Run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
