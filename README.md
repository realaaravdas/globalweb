# Constella

Type a Wikipedia page and watch it grow into a live 3D constellation of related topics and people.

- **Distance from the centre** – how strongly a page relates to the root (best path through the link graph).
- **Distance between stars** – strength of the direct link (lead-section links > infobox > body; repeated and mutual links count more).
- **Size** – importance (page views, language editions, article length). **Line thickness** – link strength. **Colour** – kind of topic.
- Rendering uses **WebGPU** (three.js) and falls back to WebGL2 automatically (`?webgl` forces the fallback).
- The Go server crawls recursively and **streams** nodes/edges (NDJSON, `POST /api/crawl`) so the graph builds live.
- Built-in article reader (sanitised Wikipedia HTML, contents, references, in-article navigation).
- Double-click a star to expand it; "Keep growing" in *Tune* expands the most promising stars automatically.

## Run

```
go run ./cmd/constella            # http://localhost:8080
go run ./cmd/constella -web web -dev   # serve front-end from disk, no caching
```

Single static binary (front-end embedded). Docker: `docker build -t constella . && docker run -p 8080:8080 constella`.

## Configuration (env)

`CONSTELLA_ADDR`, `CONSTELLA_USER_AGENT` (set a contact URL for public instances), `CONSTELLA_CACHE_MB`, `CONSTELLA_CACHE_TTL`,
`CONSTELLA_WIKI_RPS`, `CONSTELLA_DEFAULT_LANG`, `CONSTELLA_CORS_ORIGINS`, `CONSTELLA_ADMIN_TOKEN` (enables `POST /api/admin/flush`), `CONSTELLA_LOG_FORMAT=json`.

## API

`GET /api/search?q=` · `GET /api/expand?title=` · `GET /api/article?title=` · `GET /api/random` · `POST /api/crawl` · `GET /api/health` · `GET /api/stats`

Serverless hosting is not implemented yet; the API layer in `internal/wiki` is transport-independent, so it can be wrapped in a function handler later.
Text © Wikipedia contributors, CC BY-SA 4.0. three.js is MIT (`web/lib/three`).
