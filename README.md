# Wikinova

Type a Wikipedia page and watch it grow into a live 3D map of related topics and people.

- **Distance from the centre** – how strongly a page relates to the root (best path through the link graph).
- **Distance between stars** – strength of the direct link (lead-section links > infobox > body; repeated and mutual links count more).
- **Size** – importance (page views, language editions, article length). **Line thickness** – link strength. **Colour** – kind of topic.
- Rendering uses **WebGPU** (three.js) and falls back to WebGL2 automatically (`?webgl` forces the fallback).
- The Go server crawls recursively and **streams** nodes/edges (NDJSON, `POST /api/crawl`) so the graph builds live.
- Built-in article reader (sanitised Wikipedia HTML, contents, references, in-article navigation).
- Double-click a star to expand it; "Keep growing" in *Tune* expands the most promising stars automatically.

## Run

```
go run ./cmd/wikinova            # http://localhost:8080
go run ./cmd/wikinova -web web -dev   # serve front-end from disk, no caching
```

Single static binary (front-end embedded). Docker: `docker build -t wikinova . && docker run -p 8080:8080 wikinova`.

## Configuration (env)

`WIKINOVA_ADDR`, `WIKINOVA_USER_AGENT` (set a contact URL for public instances), `WIKINOVA_CACHE_MB`, `WIKINOVA_CACHE_TTL`,
`WIKINOVA_WIKI_RPS`, `WIKINOVA_DEFAULT_LANG`, `WIKINOVA_CORS_ORIGINS`, `WIKINOVA_CACHE_FILE` (disk cache; default per-user cache dir, `off` disables), `WIKINOVA_ADMIN_TOKEN` (enables `POST /api/admin/flush`), `WIKINOVA_LOG_FORMAT=json`.

## API

`GET /api/search?q=` · `GET /api/expand?title=` · `GET /api/article?title=` · `GET /api/random` · `POST /api/crawl` · `GET /api/health` · `GET /api/stats`

Serverless hosting is not implemented yet; the API layer in `internal/wiki` is transport-independent, so it can be wrapped in a function handler later.
Text © Wikipedia contributors, CC BY-SA 4.0. three.js is MIT (`web/lib/three`).

## Operating notes

- **Wikimedia rate limits.** Anonymous API access is throttled per IP (HTTP 429). Wikinova caps in-flight requests, honours `Retry-After` with a shared back-off, and reports skipped topics in the status bar. For anything beyond local use, set `WIKINOVA_USER_AGENT` to a descriptive string with a real contact address (Wikimedia's User-Agent policy) and keep `WIKINOVA_WIKI_RPS` modest (default 5).
- The cache is snapshotted to disk (gzip, atomically, every minute and on shutdown) and restored on start, so restarts stay warm and Wikipedia is hit far less. In containers, mount a volume and point `WIKINOVA_CACHE_FILE` at it.
