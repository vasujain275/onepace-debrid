# Architecture — `onepace-debrid`

> **Status:** Slice 3.2 complete (Phase 3 complete). Sections below distinguish **Implemented** components from **Planned** architecture.

## 1. Locked-In Architectural Decisions

| Area | Decision | Status | Rationale |
|---|---|---|---|
| **Runtime & Binary** | All-Go (Go 1.25), single `onepace` binary with `serve`, `scrape`, and `version` subcommands (`CGO_ENABLED=0` static build) | `version` & `scrape` implemented; `serve` stub (**Planned** Slice 4.1) | Low memory footprint, single container artifact, shared types between scraper and server with zero schema drift. |
| **Database & Storage** | No database. Immutable JSON snapshot (`data/index.json`, `meta/series/onepace.json`, `catalog/series/seriesCatalog.json`, `static/*.srt`) | Seed catalog, Go structs & `atomic.Pointer` `Store` implemented (Slice 3.2); `SIGHUP` / `/admin/reload` triggers **Planned** (Slice 4.1) | Entire catalog fits in `<1 MB`; zero migrations, zero CGO, zero external DB outage surface. |
| **HTTP Router** | `github.com/go-chi/chi/v5` (`v5.5.0`, currently indirect in `go.mod`) | **Planned** (Slice 4.1) | Lightweight stdlib-compatible routing and middleware composition. |
| **Logging & Redaction** | stdlib `log/slog` (`json`/`text`) with `RedactURL` and `RedactAuth` | **Implemented** (`internal/logging`) | Structured logs without external deps; masks `/c/<token>`, query/fragment strings, `Bearer` headers, and `token=` params. |
| **Dependency Injection** | Manual wiring in `cmd/onepace/api.go` | **Planned** (Slice 4.1) | Explicit, small dependency graph with no reflection/container framework overhead. |
| **Debrid & Playback** | Thin `debrid.Provider` interface; **TorBox-only in v1**. Lazy `/play` resolution (no `createtorrent` during `/stream`); `requestdl` called with `redirect=false` returning `302` to signed CDN URL; uncached downloads redirect to embedded `caching.mp4` while pending | `debrid`, TorBox client & embedded `caching.mp4` implemented (Slices 3.1, 3.2); HTTP `/stream` & `/play` routes **Planned** (Slice 4.1) | Prevents account pollution while browsing, supports test fakes/future providers, and keeps raw user API keys out of `Location` headers and logs. |
| **User Config & Security** | Stateless `/c/{token}/...` URLs: `v1p.` base64url JSON in dev, `v1e.` AES-256-GCM when `CONFIG_SECRET` is set. Optional `ADDON_PASSWORD` gates `/configure` generation and HMAC-SHA256 signs tokens. No server-side `TORBOX_API_KEY` | **Implemented** (`internal/security`, Slice 1.2); HTTP enforcement **Planned** (Slices 4.1, 4.2) | Multi-user isolation with zero server-side secret storage and no shared public quota drain. |
| **Web UI** | Go `templ` + vendored `htmx` + embedded CSS (One Piece dark nautical theme; no Node/npm build) | **Planned** (Slice 4.2) | Type-safe templates compiled directly into the Go binary with interactive key verification and install card generation. |
| **Data Sources & Freshness** | Google Sheets canonical metadata + `onepace.net/en/releases/rss.xml` enrichment (graceful degradation, extended cuts as 2nd variant) + `one-pace-public-subtitles` + `config/kai.json` gap-filler; hourly GitHub Actions scrape committing artifacts | Scraper & `onepace scrape` implemented (Slices 2.1–2.3); CI workflow **Planned** (Slice 5.1) | Keeps serving container static and free of `GOOGLE_API_KEY` / `ffmpeg` runtime dependencies. |
| **Clients & Identity** | Stremio (`stremio://`) + Nuvio (`https://`), manifest ID `dev.vasujain.onepace-debrid` | **Planned** (Slices 4.1, 4.2) | Standard Stremio addon protocol; distinct ID avoids colliding with upstream addon. |

## 2. Implemented (Through Slice 3.2)

- **Foundation (Slice 1.1):** `go.mod` / `go.sum`, `cmd/onepace/main.go` (`version`; `serve` stub), `internal/env`, `internal/logging` (`slog` + `RedactURL`/`RedactAuth`), `internal/catalog/types.go`, seed files (`config/arcs.json`, `config/kai.json`, `catalog/series/seriesCatalog.json`), and local tooling (`Taskfile.yaml`, `.env.example`, `.air.toml`, `.gitignore`).
- **Security (Slice 1.2):** `internal/security` (`UserConfig`, `ConfigCodec` for `v1p.`/`v1e.`, AES-256-GCM, domain-separated HMAC-SHA256 signing, constant-time `ADDON_PASSWORD` comparison, masked edit decoding).
- **Scraper Pipeline (Slices 2.1–2.3):** `internal/scraper` + `onepace scrape` (Google Sheets REST v4, rate-limited Nyaa + atomic `cache/nyaa.json`, pure-Go bencode `.torrent` parsing, One Pace RSS enrichment + extended cuts, `ffmpeg` ASS→SRT converter, Kai gap-filler, atomic JSON output writes).
- **Debrid Layer (Slice 3.1):** `internal/debrid` (`Provider` interface, `infoHash`-keyed TTL `Cache`, 5-step `MatchFile`) and `internal/debrid/torbox` (REST v1 client with `requestdl?redirect=false`, redirect suppression, and key-scrubbed errors).
- **In-Memory Snapshot Store & Status Asset (Slice 3.2):**
  - `internal/catalog/store.go` (+ `store_test.go`): `Store` backed by `atomic.Pointer[snapshot]`, constructed with `NewStore()`. `Load(dataDir)` reads `catalog/series/seriesCatalog.json`, `meta/series/onepace.json`, and `data/index.json`, validates non-empty `Episodes` (returning `ErrEmptyIndex` otherwise), and atomically swaps the snapshot. On any read/decode/validation failure, the previous snapshot remains untouched. Sentinels: `ErrNotLoaded`, `ErrEmptyIndex`.
  - Lock-free, nil-safe read methods (safe before `Load` succeeds): `Catalog(search)` (case-insensitive substring match against ID, Name, and Genres), `Meta()`, `Episode(id)`, `Variant(episodeID, variant)`, `Stats()`, and `Loaded()`.
  - `internal/assets/assets.go` (+ `assets_test.go`): embeds `internal/assets/caching.mp4` via `//go:embed caching.mp4` as `CachingMP4 []byte` (19,910 bytes, 6s 1280×720 H.264 + silent AAC, faststart `moov` before `mdat`, Grand Line `#0B1320`/`#C81E1E`/`#EAB308`/`#F2E6C9` status card).

## 3. Planned Components (Not Yet Implemented)

| Slice | Package / Artifact | Responsibility |
|---|---|---|
| 4.1 | `internal/middleware`, `internal/addon`, `cmd/onepace/api.go` | `chi` server, CORS, redacted request logger, per-IP rate limiting, Stremio/Nuvio endpoints, lazy `/play`, `SIGHUP` + `POST /admin/reload` triggers, graceful shutdown. |
| 4.2 | `internal/configure` | One Piece `templ` + vendored `htmx` configure UI, key verification, install URL card. |
| 5.1 | `Dockerfile`, `docker-compose.yaml`, `.github/workflows/*` | Multi-stage static container image, compose setup, CI checks, and hourly scrape workflow. |
| 5.2 | E2E tests, `docs/QA-CHECKLIST.md`, final `README.md` | End-to-end acceptance suite and manual Stremio/Nuvio QA documentation. |
