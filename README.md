# Wikinova

**See how every topic is connected.** Type any Wikipedia page and Wikinova builds a live, interactive 3D map of the topics and people related to it.

**Live demo: <https://wikinova-34g.pages.dev>**

[![Deploy to Render](https://render.com/images/deploy-to-render-button.svg)](https://render.com/deploy?repo=https://github.com/realaaravdas/globalweb)

## Features

- **Live crawl** – the Go server follows links recursively and streams results, so the map grows as you watch.
- **Meaningful 3D layout** – WebGPU rendering (three.js) with an automatic WebGL2 fallback.
- **Expand any topic** – from the topic panel or by double-clicking; new links to topics already on the map are drawn too.
- **Built-in article reader** – contents, references and in-article navigation.
- **12 language editions**, image and data export, shareable links.
- **Single binary** – the front-end is embedded. Responses are cached in memory and on disk.

## Reading the map

| Visual | Meaning |
|---|---|
| Distance from the centre | Relevance to the starting topic |
| Distance between two stars | Strength of their direct link |
| Star size | Importance (page views, language editions, article length) |
| Line thickness | Link strength |
| Colour | Kind of topic |

## Quick start

Download a binary from [Releases](https://github.com/realaaravdas/globalweb/releases), run it, and open <http://localhost:8080>.

From source (Go 1.27+):

```sh
go run ./cmd/wikinova
go run ./cmd/wikinova -web web -dev   # front-end from disk, no caching
go test ./...
```

With Docker:

```sh
docker build -t wikinova .
docker run -p 8080:8080 wikinova
```

## Hosting

The repository includes a `Dockerfile` and a Render blueprint (`render.yaml`). The button above creates a free web service; set `WIKINOVA_USER_AGENT` to a string with your contact details when asked. Free instances sleep when idle, so the first visit afterwards is slow and the cache starts empty.

Any other container host works too: the server listens on `$PORT` (default 8080).

## Serverless (static) version

The same Go code compiles to WebAssembly and runs in the visitor's browser, so any static host works and there is no server. Each visitor calls Wikipedia from their own connection, and responses are cached in their browser (IndexedDB).

```sh
bash build-static.sh   # output in dist/
```

On Vercel, import the repository; `vercel.json` already sets the build.

## Configuration

| Variable | Purpose |
|---|---|
| `WIKINOVA_USER_AGENT` | Identifies your instance to Wikimedia. Set this for public use. |
| `WIKINOVA_ADDR` | Listen address (overrides `PORT`) |
| `WIKINOVA_WIKI_RPS` | Request rate towards Wikipedia (default 5) |
| `WIKINOVA_CACHE_MB`, `WIKINOVA_CACHE_TTL` | Memory cache size and lifetime |
| `WIKINOVA_CACHE_FILE` | Disk cache path; `off` disables |
| `WIKINOVA_DEFAULT_LANG` | Default language edition |
| `WIKINOVA_CORS_ORIGINS` | Allowed cross-origin callers |
| `WIKINOVA_ADMIN_TOKEN` | Enables `POST /api/admin/flush` |
| `WIKINOVA_LOG_FORMAT` | `text` or `json` |

## API

`GET /api/search` · `GET /api/expand` · `GET /api/article` · `GET /api/random` · `POST /api/crawl` (NDJSON stream) · `GET /api/health` · `GET /api/stats`

## Limitations

- Wikipedia rate-limits anonymous API traffic, so large maps can take minutes and some topics may be skipped.
- For speed, large articles are mapped from their introduction and infobox links rather than every link on the page.

## Credits

Article text and data © Wikipedia contributors, [CC BY-SA 4.0](https://creativecommons.org/licenses/by-sa/4.0/). [three.js](https://threejs.org) is MIT licensed (see `web/lib/three`). Not affiliated with the Wikimedia Foundation.

## License

[MIT](LICENSE) for the Wikinova code. Wikipedia content and bundled libraries keep their own licenses.
