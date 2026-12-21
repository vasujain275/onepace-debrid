# Architecture — `onepace-debrid`

> **Status:** Slice 1.1 complete. Sections below distinguish **Implemented (Slice 1.1)** from **Planned** architecture.

## 1. Locked-In Architectural Decisions

| Area | Decision | Status | Rationale |
|---|---|---|---|
| **Runtime & Binary** | All-Go (Go 1.25), single `onepace` binary with `serve`, `scrape`, and `version` subcommands (`CGO_ENABLED=0` static build) | `version` implemented; `serve`/`scrape` stubs (**Planned** Slices 4.1 / 2.3) | Low memory footprint, single container artifact, shared types between scraper and server with zero schema drift. |
| **Database & Storage** | No database. Immutable JSON snapshot (`data/index.json`, `meta/series/onepace.json`, `catalog/series/seriesCatalog.json`, `static/*.srt`) | Seed catalog + Go structs implemented; `atomic.Pointer` store & reload (**Planned** Slices 3.2 / 4.1) | Entire catalog fits in `<1 MB`; zero migrations, zero CGO, zero external DB outage surface. |
| **HTTP Router** | `github.com/go-chi/chi/v5` (`v5.5.0`, currently indirect in `go.mod`) | **Planned** (Slice 4.1) | Lightweight stdlib-compatible routing and middleware composition. |
| **Logging & Redaction** | stdlib `log/slog` (`json`/`text`) with `RedactURL` and `RedactAuth` | **Implemented** (`internal/logging`) | Structured logs without external deps; masks `/c/<token>`, query/fragment strings, `Bearer` headers, and `token=` params. |
| **Dependency Injection** | Manual wiring in `cmd/onepace/api.go` | **Planned** (Slice 4.1) | Explicit, small dependency graph with no reflection/container framework overhead. |
| **Debrid & Playback** | Thin `debrid.Provider` interface; **TorBox-only in v1**. Lazy `/play` resolution (no `createtorrent` during `/stream`); `requestdl` called with `redirect=false` returning `302` to signed CDN URL; uncached downloads redirect to embedded `caching.mp4` while pending | **Planned** (Slices 3.1, 3.2, 4.1) | Prevents account pollution while browsing, supports test fakes/future providers, and keeps raw user API keys out of `Location` headers and logs. |
| **User Config & Security** | Stateless `/c/{token}/...` URLs: `v1p.` base64url JSON in dev, `v1e.` AES-256-GCM when `CONFIG_SECRET` is set. Optional `ADDON_PASSWORD` gates `/configure` generation and HMAC-SHA256 signs tokens. No server-side `TORBOX_API_KEY` | **Planned** (Slice 1.2) | Multi-user isolation with zero server-side secret storage and no shared public quota drain. |
| **Web UI** | Go `templ` + vendored `htmx` + embedded CSS (One Piece dark nautical theme; no Node/npm build) | **Planned** (Slice 4.2) | Type-safe templates compiled directly into the Go binary with interactive key verification and install card generation. |
| **Data Sources & Freshness** | Google Sheets canonical metadata + `onepace.net/en/releases/rss.xml` enrichment (graceful degradation, extended cuts as 2nd variant) + `one-pace-public-subtitles` + `config/kai.json` gap-filler; hourly GitHub Actions scrape committing artifacts | Seed files (`config/arcs.json`, `config/kai.json`, `catalog/series/seriesCatalog.json`) present; scraper & CI **Planned** (Slices 2.1–2.3, 5.1) | Keeps serving container static and free of `GOOGLE_API_KEY` / `ffmpeg` runtime dependencies. |
| **Clients & Identity** | Stremio (`stremio://`) + Nuvio (`https://`), manifest ID `dev.vasujain.onepace-debrid` | **Planned** (Slices 4.1, 4.2) | Standard Stremio addon protocol; distinct ID avoids colliding with upstream addon. |

## 2. Implemented (Slice 1.1)

- `go.mod` / `go.sum`: module `github.com/vasujain275/onepace-debrid`, Go 1.25, direct `github.com/joho/godotenv v1.5.1`, indirect `github.com/go-chi/chi/v5 v5.5.0`.
- `cmd/onepace/main.go`: loads optional `.env` via `godotenv.Load()`; implements `version`; `serve` and `scrape` print pending notices and exit `1`.
- `internal/env/env.go` (+ `env_test.go`): `GetString`, `GetInt`, `GetBool`, `GetDuration`, `RequireString`.
- `internal/logging/logger.go`: `ParseLevel`, `New` (`slog` JSON/text logger).
- `internal/logging/redact.go` (+ `redact_test.go`): `RedactURL`, `RedactAuth`.
- `internal/catalog/types.go`: canonical JSON structs (`Index`, `EpisodeEntry`, `StreamVariant`, `SubtitleRef`, `CatalogResponse`, `CatalogItem`, `MetaResponse`, `Meta`, `Video`).
- Seed data: `config/arcs.json` (37 arcs), `config/kai.json` (83 episodes), `catalog/series/seriesCatalog.json`.
- Tooling: `Taskfile.yaml`, `.env.example`, `.air.toml`, `.gitignore`.

## 3. Planned Components (Not Yet Implemented)

| Slice | Package / Artifact | Responsibility |
|---|---|---|
| 1.2 | `internal/security` | `UserConfig` validation, AES-256-GCM / base64url token codec, `ADDON_PASSWORD` constant-time check & HMAC-SHA256 signing. |
| 2.1–2.3 | `internal/scraper` + `cmd/onepace` (`scrape`) | Google Sheets, Nyaa (`cache/nyaa.json`), bencode `.torrent` parsing, RSS enrichment + extended cuts, `ffmpeg` ASS→SRT conversion, Kai gap-filler, atomic artifact writes. |
| 3.1 | `internal/debrid`, `internal/debrid/torbox` | `Provider` interface, `infoHash`-keyed TTL cache, 5-step `MatchFile`, TorBox REST v1 client (`requestdl?redirect=false`). |
| 3.2 | `internal/catalog/store.go`, `internal/assets` | Lock-free `atomic.Pointer` snapshot store with reload support and embedded `caching.mp4`. |
| 4.1 | `internal/middleware`, `internal/addon`, `cmd/onepace/api.go` | `chi` server, CORS, redacted request logger, per-IP rate limiting, Stremio/Nuvio endpoints, lazy `/play`, `SIGHUP` + `POST /admin/reload`, graceful shutdown. |
| 4.2 | `internal/configure` | One Piece `templ` + vendored `htmx` configure UI, key verification, install URL card. |
| 5.1 | `Dockerfile`, `docker-compose.yaml`, `.github/workflows/*` | Multi-stage static container image, compose setup, CI checks, and hourly scrape workflow. |
