//go:build js && wasm

// Command wasm runs the Wikinova API inside a browser Web Worker, so a static
// host is all that is needed and every visitor talks to Wikipedia directly.
package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"syscall/js"
	"testing/fstest"
	"time"

	"wikinova/internal/config"
	"wikinova/internal/server"
	"wikinova/internal/wiki"
)

// writer streams a response back to JavaScript.
type writer struct {
	header         http.Header
	onHead, onData js.Value
	sent           bool
}

func (w *writer) Header() http.Header { return w.header }

func (w *writer) WriteHeader(code int) {
	if w.sent {
		return
	}
	w.sent = true
	w.onHead.Invoke(code, w.header.Get("Content-Type"))
}

func (w *writer) Write(b []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	a := js.Global().Get("Uint8Array").New(len(b))
	js.CopyBytesToJS(a, b)
	w.onData.Invoke(a)
	return len(b), nil
}

func (w *writer) Flush() {}

func main() {
	cfg := config.FromEnv()
	cfg.CacheSizeMB = 48
	svc := wiki.NewService(wiki.Options{
		UserAgent: cfg.UserAgent, RPS: cfg.WikiRPS, Burst: cfg.WikiBurst, UpstreamTimeout: cfg.UpstreamTimeout,
		CacheTTL: 7 * 24 * time.Hour, ArticleTTL: 7 * 24 * time.Hour, SearchTTL: cfg.SearchTTL, DefaultLang: cfg.DefaultLang,
		MaxExpandLinks: cfg.MaxExpandLinks, MaxIncoming: cfg.MaxIncoming, CacheBytes: cfg.CacheBytes(),
	})
	h := server.New(cfg, svc, fstest.MapFS{}, slog.New(slog.NewTextHandler(io.Discard, nil))).Handler()

	// wikinovaHandle(method, url, body, onHead, onData, onEnd) returns abort().
	js.Global().Set("wikinovaHandle", js.FuncOf(func(_ js.Value, a []js.Value) any {
		method, url, body := a[0].String(), a[1].String(), a[2].String()
		onHead, onData, onEnd := a[3], a[4], a[5]
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			defer cancel()
			defer onEnd.Invoke()
			req, err := http.NewRequestWithContext(ctx, method, "http://wikinova.local"+url, strings.NewReader(body))
			if err != nil {
				onHead.Invoke(400, "text/plain")
				return
			}
			w := &writer{header: http.Header{}, onHead: onHead, onData: onData}
			h.ServeHTTP(w, req)
			w.WriteHeader(http.StatusOK)
		}()
		return js.FuncOf(func(js.Value, []js.Value) any { cancel(); return nil })
	}))
	js.Global().Set("wikinovaSnapshot", js.FuncOf(func(js.Value, []js.Value) any {
		var buf bytes.Buffer
		if err := svc.Cache().Save(&buf); err != nil {
			return js.Null()
		}
		a := js.Global().Get("Uint8Array").New(buf.Len())
		js.CopyBytesToJS(a, buf.Bytes())
		return a
	}))
	js.Global().Set("wikinovaRestore", js.FuncOf(func(_ js.Value, a []js.Value) any {
		b := make([]byte, a[0].Get("length").Int())
		js.CopyBytesToGo(b, a[0])
		n, _ := svc.Cache().Load(bytes.NewReader(b))
		return n
	}))
	js.Global().Call("wikinovaReady")
	select {}
}
