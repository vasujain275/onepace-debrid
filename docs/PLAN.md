# `onepace-debrid` — Master Implementation Plan (Orchestrator-Ready)

> **Repository:** `github.com/vasujain275/onepace-debrid`  
> **Target Local Path:** `/home/vasu/personal/onepace-debrid`  
> **Legacy Reference Repo (read-only seed/parity source):** `/home/vasu/personal/onepace-stremio-debrid`  
> **Execution Model:** Strictly compatible with the [`orchestrate`](file:///home/vasu/.agents/skills/orchestrate/SKILL.md) skill. **The parent orchestrator agent NEVER writes code, edits files, scouts, or reviews.**

---

## 1. Locked-In Architectural Decisions

| Area | Decision | Rationale |
|---|---|---|
| **Language & Runtime** | **All-Go** (Go 1.25+, `chi/v5`, single binary `onepace` with `serve` and `scrape` subcommands) | ~10–25 MB RSS, ~20 MB static Docker image (`CGO_ENABLED=0`), shared structs between scraper and server, zero schema drift. |
| **Go Conventions** | Aligned with [`go-api-backend`](file:///home/vasu/.agents/skills/go-api-backend/SKILL.md) (`internal/env`, `internal/logging`, `internal/security`, `types.go`/`service.go`/`handler.go`, `Taskfile.yaml`, `.air.toml`, `.env.example`, graceful shutdown, table-driven tests) | Matches maintainer conventions while omitting unused DB/JWT/Redis/email layers. |
| **Repository Boundary** | **Single self-contained new repo** (`onepace-debrid`) holding Go scraper, Go server, generated JSON/SRT artifacts, and GitHub Actions | Zero cross-repo sync complexity; legacy TS repo stays untouched as read-only parity baseline. |
| **Database** | **None** (no Turso, no SQLite, no Postgres) | 463 episodes / 234 unique torrents fit in `<1 MB` immutable JSON snapshot behind `atomic.Pointer`. Zero migrations, zero CGO, zero external DB outage surface. |
| **Generated Data Layout** | `data/index.json` + `meta/series/onepace.json` + `catalog/series/seriesCatalog.json` + `static/*.srt` | Compact git diffs vs 465 separate JSON files; preserves `fileName`, `crc32`, `fileSize`, `trackers`, `source`, RSS metadata, and relative subtitle paths. |
| **Freshness Model** | GitHub Actions runs `onepace scrape` hourly and commits artifacts; server loads from disk with `SIGHUP` + optional authenticated `POST /admin/reload` | Preserves static inspectability and zero runtime `GOOGLE_API_KEY`/`ffmpeg` requirement on the serving container. |
| **Data Sources** | **Google Sheets canonical** (arc order, episode numbers, titles, overviews) + **`https://onepace.net/en/releases/rss.xml` enrichment** (matched by `infoHash`/`crc32`) + `one-pace-public-subtitles` + `scripts/kai.json` | RSS adds `resolution`, `audioTracks`, `subtitleTracks`, `dubtitles`, `mangaChapters`, `cut` (`regular`/`extended`), `trackers`, and direct `.torrent` URLs without extra API keys. Gracefully degrades if beta RSS changes/fails. |
| **Extended Cuts** | Exposed as a **2nd stream variant** per episode when present in RSS (`cut/extended`) | Richer viewing choice without altering canonical episode numbering or metadata. |
| **Debrid Abstraction** | Thin `debrid.Provider` interface; **only TorBox implemented in v1** | Minimal extra code (~15 lines), enables easy unit-test fakes and future RD/AD/PM adapters. |
| **TorBox Playback Flow** | **Lazy `/play` resolution** (never calls `createtorrent` during `/stream`); **uncached downloads enabled by default** (toggleable to cached-only on `/configure`) | Prevents account pollution while browsing. While an uncached torrent is downloading, `/play` redirects to a bundled `caching.mp4` status clip. |
| **P2P Fallback** | **Optional** (keyless installs or toggleable `p2pFallback`); TorBox streams always listed first | Works both with and without TorBox; keeps Stremio + Nuvio compatibility clean. |
| **No Server-Side TorBox Key** | **No `TORBOX_API_KEY` env var fallback** | Every user supplies their own key (or runs keyless P2P). Eliminates accidental public quota drain. |
| **User Config & Security** | Stateless URL token `/c/{token}/...`. Plain base64url JSON in local dev; **AES-256-GCM encrypted** when `CONFIG_SECRET` is set (random 12-byte nonce). **Optional `ADDON_PASSWORD`** gates `/configure` generation (constant-time compare) AND **HMAC-SHA256 signs** tokens (never raw password in URL). | Supports 100+ users with zero server-side key storage. |
| **CDN Redirect Leak Prevention** | Server calls TorBox `requestdl` with **`redirect=false`**, extracts the temporary signed CDN URL from JSON, and responds `302` to that CDN URL | Prevents raw user TorBox API key (`?token=...`) from ever appearing in player `Location` headers or logs. |
| **Hardening Defaults** | In-memory `checkcached` TTL cache keyed by **`infoHash` only** (`5m` cached / `1m` uncached), per-IP rate limit on `/api/configure/*` and `/play`, token-redacted `slog` middleware, CORS (`*`), `Cache-Control: no-store` & `Referrer-Policy: no-referrer` on configure routes, `/healthz`, graceful shutdown | Clean, bounded protection with zero external cache infra. |
| **Web UI** | **Go + `templ` + `htmx`**, **One Piece themed** (Grand Line dark nautical aesthetic, gold/crimson Wanted-poster accents, inline SVG compass/Jolly Roger), hand-crafted embedded CSS (no Node/npm build) | Type-safe templates compiled straight into the Go binary; crisp Comet-inspired UX with HTMX live key check & install card generation. |
| **Target Clients** | **Stremio** (`stremio://` 1-click install) + **Nuvio** (copyable `https://` manifest URL + double-config warning) | Standard Stremio addon protocol works natively in both apps. |
| **Manifest ID** | `dev.vasujain.onepace-debrid` (distinct from upstream `sh.arl.onepace-stremio`) | Prevents install collisions with upstream addon. |
| **Thumbnails** | **Deferred post-v1** (Sheets already has `463/463` titles, `461/463` overviews, `463/463` dates; `0/463` thumbnails) | Keeps v1 API-key-free and focused. |

---

## 2. Target Repository Structure

```text
onepace-debrid/
├── cmd/
│   └── onepace/
│       ├── main.go               # CLI entrypoint: `serve` | `scrape` | `version`
│       └── api.go                # HTTP server struct, chi router mount, DI, graceful shutdown
├── internal/
│   ├── assets/
│   │   ├── assets.go             # //go:embed caching.mp4
│   │   └── caching.mp4           # Short status video shown while TorBox caches uncached torrent
│   ├── env/
│   │   └── env.go                # GetString, GetInt, GetBool, RequireString helpers
│   ├── logging/
│   │   ├── logger.go             # slog JSON/text setup + context handler
│   │   └── redact.go             # Redact /c/<token>/..., query strings, Bearer/token values
│   ├── middleware/
│   │   ├── cors.go               # Access-Control-Allow-Origin: * + OPTIONS preflight
│   │   ├── logging.go            # Token-redacted request logger
│   │   ├── ratelimit.go          # Per-IP token-bucket limiter (configurable RPM)
│   │   └── security.go           # no-store / no-referrer headers helper
│   ├── security/
│   │   ├── config_token.go       # UserConfig struct, validate, encode/decode (AES-256-GCM + base64url fallback)
│   │   ├── hmac.go               # ADDON_PASSWORD verification (constant-time) + HMAC-SHA256 URL signing
│   │   └── security_test.go
│   ├── catalog/
│   │   ├── types.go              # Shared canonical structs (Index, EpisodeEntry, StreamVariant, Meta, Video, Subtitle)
│   │   ├── store.go              # Immutable Snapshot behind atomic.Pointer + Reload() + SIGHUP support
│   │   └── store_test.go
│   ├── debrid/
│   │   ├── types.go              # Provider interface, CachedResult, TorrentInfo, TorrentFile, SeedMode, domain errors
│   │   ├── cache.go              # Global infoHash-keyed TTL cache (5m cached / 1m uncached, bounded size)
│   │   ├── matcher.go            # Multi-step file matcher: CRC32 -> exact basename -> exact size -> fileIdx
│   │   ├── torbox/
│   │   │   ├── client.go         # TorBox REST v1 client (checkcached, createtorrent, mylist, requestdl, user/me)
│   │   │   └── client_test.go
│   │   ├── cache_test.go
│   │   └── matcher_test.go
│   ├── addon/
│   │   ├── types.go              # Stremio Manifest, CatalogResponse, MetaResponse, StreamResponse, StreamObject
│   │   ├── service.go            # Manifest, Catalog (w/ search), Meta, Stream builder, Play lazy resolver
│   │   ├── handler.go            # chi routes for /manifest.json, /c/{token}/*, /static/*, /assets/caching.mp4, /healthz, /admin/reload
│   │   └── addon_test.go
│   ├── configure/
│   │   ├── types.go              # ViewModel, VerifyRequest, GenerateRequest
│   │   ├── service.go            # Calls debrid.Provider.VerifyKey, checks ADDON_PASSWORD, builds install URLs
│   │   ├── handler.go            # GET /, GET /configure, GET /c/{token}/configure, POST /api/configure/{verify,generate}
│   │   ├── static/
│   │   │   ├── styles.css        # Hand-crafted One Piece Grand Line dark theme (embedded)
│   │   │   └── htmx.min.js       # Vendored HTMX (embedded; zero CDN runtime failure)
│   │   ├── templates/
│   │   │   ├── layout.templ      # Base layout, inline SVG Jolly Roger/Log Pose accents, footer
│   │   │   ├── configure.templ   # Main configure form card (One Piece styled)
│   │   │   └── partials.templ    # HTMX fragments: verify badge, install card (Stremio + Nuvio), error banner
│   │   └── configure_test.go
│   └── scraper/
│       ├── types.go              # Arc, SheetEpisode, RSSItem, KaiDataset, ScrapeOptions
│       ├── sheets.go             # Google Sheets REST v4 client (EPISODES + DESCRIPTIONS)
│       ├── nyaa.go               # Rate-limited Nyaa HTML lookup + atomic cache/nyaa.json
│       ├── torrent.go            # .torrent fetch/cache + bencode parser (infoHash, fileName, crc32, fileSize, trackers)
│       ├── rss.go                # onepace.net/en/releases/rss.xml parser + <dl> metadata extractor
│       ├── subtitles.go          # ffmpeg .ass -> .srt conversion + {...} strip + relative URL output
│       ├── kai.go                # One Piece Kai gap-filler logic
│       ├── runner.go             # Full orchestrator: Sheets + RSS + Extended Cuts + stale cleanup + atomic writes
│       └── *_test.go
├── config/
│   ├── arcs.json                 # Seeded from legacy scripts/arcs.json
│   └── kai.json                  # Seeded from legacy scripts/kai.json
├── data/
│   └── index.json                # Generated canonical enriched episode/stream index
├── catalog/
│   └── series/seriesCatalog.json # Series catalog payload
├── meta/
│   └── series/onepace.json       # Series metadata + videos[]
├── static/
│   └── *.srt                     # Generated subtitle files
├── cache/                        # Gitignored runtime scraper cache (nyaa.json, *.torrent)
├── docs/
│   ├── PLAN.md                   # This file
│   ├── README.md
│   ├── ARCHITECTURE.md
│   ├── CODEMAP.md
│   ├── DATA-PIPELINE.md
│   ├── OPERATIONS.md
│   ├── SECURITY.md
│   └── QA-CHECKLIST.md
├── .github/
│   └── workflows/
│       ├── ci.yml                # templ check, gofmt, go vet, go test -race, build, docker smoke
│       └── scrape.yml            # hourly scrape + ffmpeg + subtitles checkout + commit + optional reload webhook
├── Taskfile.yaml
├── Dockerfile
├── docker-compose.yaml
├── .air.toml
├── .env.example
├── .gitignore
├── go.mod
├── go.sum
└── README.md
```

---

## 3. Shared Contracts (Verbatim Reference)

### 3.1 Environment Variables (`.env.example`)

```env
# Server
PORT=8080
HOST=0.0.0.0
PUBLIC_URL=                        # Optional canonical base URL (e.g. https://onepace.example.com). Empty = derive from request headers/host.
LOG_LEVEL=info                     # debug | info | warn | error
LOG_FORMAT=json                    # json | text
DATA_DIR=.                         # Directory containing data/, catalog/, meta/, static/
TRUST_PROXY=true                   # Honor X-Forwarded-For / X-Forwarded-Proto when behind Caddy/Cloudflare/Fly

# Security (Stateless Multi-User Config)
CONFIG_SECRET=                     # Optional 32-byte base64 key (openssl rand -base64 32). Enables AES-256-GCM token encryption. Logs loud warning if unset.
ADDON_PASSWORD=                    # Optional. If set, gates /configure generation AND HMAC-signs all /c/{token}/* URLs.
ADMIN_RELOAD_TOKEN=                # Optional. Enables POST /admin/reload (Bearer token) for zero-downtime disk reload.

# Hardening & Caching
TORBOX_CACHE_TTL_CACHED=5m
TORBOX_CACHE_TTL_UNCACHED=1m
RATE_LIMIT_CONFIGURE_RPM=20        # Per-IP requests/min on /api/configure/*
RATE_LIMIT_PLAY_RPM=60             # Per-IP requests/min on /c/*/play/*

# Scraper (`onepace scrape` only — NOT required for `onepace serve`)
GOOGLE_API_KEY=                    # Required for Sheets ingest
SUBTITLES_DIR=./scripts/subtitles/main/Release/Final Subs
RSS_URL=https://onepace.net/en/releases/rss.xml
RSS_ENABLED=true
```

### 3.2 `UserConfig` (encoded inside `/c/{token}/...`)

```go
type SeedMode int

const (
	SeedAuto SeedMode = 1 // TorBox API: 1 = auto
	SeedYes  SeedMode = 2 // TorBox API: 2 = seed
	SeedNo   SeedMode = 3 // TorBox API: 3 = don't seed
)

type UserConfig struct {
	Version       int      `json:"v"`             // Schema version = 1
	TorBoxKey     string   `json:"tb,omitempty"`  // Empty = keyless P2P-only mode
	AllowUncached bool     `json:"u"`             // Default: true
	P2PFallback   bool     `json:"p2p"`           // Default: true when keyless, configurable otherwise
	Seed          SeedMode `json:"s"`             // Default: SeedAuto (1)
}
```

**Token wire format:**
- **With `CONFIG_SECRET` set:** `v1e.<base64url(nonce12 || aes256gcm(json))>` (plus `.sig` suffix using HMAC-SHA256 when `ADDON_PASSWORD` is set).
- **Without `CONFIG_SECRET`:** `v1p.<base64url(json)>` (plus `.sig` suffix when `ADDON_PASSWORD` is set).
- **HMAC input when `ADDON_PASSWORD` is set:** `HMAC-SHA256(key=SHA256("onepace-debrid:url-sig:"+ADDON_PASSWORD), msg=payloadPart)` encoded as base64url (unpadded). Verified with `hmac.Equal`.
- **Rule:** When `ADDON_PASSWORD` is set:
  - Unsigned tokens are rejected with `403`.
  - Bare `GET /manifest.json` returns manifest with `behaviorHints: { configurable: true, configurationRequired: true }` and **no** playable streams.
  - Bare `GET /stream/...` or `GET /catalog/...` returns `403`.
  - `POST /api/configure/generate` rejects missing/wrong password with `401`.
  - `GET /c/{token}/configure` may pre-fill non-secret toggles (and optionally masked key indicator), **never** pre-fills/leaks the raw password, and still requires the password to regenerate a signed URL.

### 3.3 `data/index.json` Schema

```json
{
  "schemaVersion": 1,
  "generatedAt": "2026-12-21T00:00:00Z",
  "episodes": {
    "RO_1": {
      "id": "RO_1",
      "season": 1,
      "episode": 1,
      "arc": "Romance Dawn",
      "title": "Romance Dawn, the Dawn of an Adventure",
      "animeEpisodes": "1-3",
      "mangaChapters": "1-2",
      "variants": [
        {
          "variant": "regular",
          "source": "onepace",
          "infoHash": "cdab4a928dbbff643bbe5531f216eb36a60c85af",
          "fileIdx": 0,
          "fileName": "[One Pace][1-2] Romance Dawn 01 [1080p][XXXXXXXX].mkv",
          "crc32": "XXXXXXXX",
          "fileSize": 524288000,
          "resolution": "1080p",
          "audioTracks": ["en", "ja"],
          "subtitleTracks": ["en", "de", "fr"],
          "dubtitles": ["en"],
          "trackers": ["http://nyaa.tracker.wf:7777/announce"],
          "subtitles": [
            { "id": "RO_1_eng", "lang": "eng", "path": "static/RO_1_eng.srt" }
          ]
        }
      ]
    }
  }
}
```

Notes:
- `variant`: `"regular"` | `"extended"`
- `source`: `"onepace"` | `"kai"`
- `fileIdx`: pointer `*int` (`omitempty` — omitted for single-file torrents)
- `subtitles[].path`: **relative** path (`static/<id>_<lang>.srt`); server prepends `PUBLIC_URL` (or derived request scheme + host) at response time.
- **Note on legacy parity:** The legacy repo currently has `463` meta videos, `465` stream files (`4` orphans: `BA_9`, `SK_26`, `SK_27`, `SK_28`), and `2` meta videos without streams (`PH_13`, `WA_1`). Document any discrepancy found during live scrape parity cleanly.

### 3.4 `debrid.Provider` Interface

```go
type SeedMode int

type CachedResult struct {
	InfoHash string
	Cached   bool
}

type TorrentFile struct {
	ID       int
	Name     string
	Size     int64
	MimeType string
}

type TorrentInfo struct {
	ID            int
	Hash          string
	Name          string
	Size          int64
	Progress      float64
	DownloadState string // e.g. "completed", "downloading", "stalledDL", etc.
	Cached        bool
	Files         []TorrentFile
}

type Provider interface {
	Name() string
	VerifyKey(ctx context.Context, apiKey string) error
	CheckCached(ctx context.Context, apiKey string, hashes []string) (map[string]CachedResult, error)
	ListTorrents(ctx context.Context, apiKey string) ([]TorrentInfo, error)
	GetTorrent(ctx context.Context, apiKey string, torrentID int) (*TorrentInfo, error)
	CreateTorrent(ctx context.Context, apiKey string, magnet string, seed SeedMode, cachedOnly bool) (*TorrentInfo, error)
	RequestDownloadLink(ctx context.Context, apiKey string, torrentID int, fileID int, userIP string) (string, error)
}
```

Sentinel errors in `internal/debrid/types.go`:
- `ErrUnauthorized` (HTTP 401/403 from provider)
- `ErrRateLimited` (HTTP 429)
- `ErrNotCached` (TorBox `404 DOWNLOAD_NOT_CACHED` when `add_only_if_cached=true`)
- `ErrNotReady` (torrent exists in account, not yet completed)
- `ErrFileNotFound` (no matching file in `TorrentInfo.Files`)

### 3.5 HTTP Route Table

| Route | Auth / Guard | Behavior |
|---|---|---|
| `GET /healthz` | None | `200 {"status":"ok","episodes":N,"loadedAt":"..."}` |
| `GET /` | None | Redirect `302` → `/configure` |
| `GET /configure` | `no-store`, `no-referrer` | Renders One Piece `templ` configure page |
| `GET /c/{token}/configure` | `no-store`, `no-referrer` | Pre-fills non-secret settings (password required to regenerate if `ADDON_PASSWORD` set) |
| `POST /api/configure/verify` | Rate limit, `no-store` | HTMX fragment verifying TorBox API key via `VerifyKey` |
| `POST /api/configure/generate` | Rate limit, `no-store`, checks `ADDON_PASSWORD` if set | HTMX fragment returning install card (`stremio://` link + copyable HTTPS URL for Nuvio + double-config note) |
| `GET /manifest.json` | None | Keyless manifest (`configurationRequired: true` if `ADDON_PASSWORD` set, else `false`) |
| `GET /c/{token}/manifest.json` | Valid token (+ valid HMAC if `ADDON_PASSWORD` set) | Addon manifest with `id: dev.vasujain.onepace-debrid` |
| `GET /c/{token}/catalog/series/seriesCatalog.json` | Valid token | Series catalog (also supports `/search={q}.json` extra route) |
| `GET /c/{token}/meta/series/onepace.json` | Valid token | Full One Pace series metadata + `videos[]` |
| `GET /c/{token}/stream/series/{id}.json` | Valid token | Checks TorBox cache (if key set), returns TorBox lazy `/play` URLs first (+ Extended Cut variant if present) + optional P2P fallback |
| `GET /c/{token}/play/{episodeID}` | Valid token, rate limit | Query `?variant=regular\|extended`. Lazy: `ListTorrents` match hash → else `CreateTorrent` → `GetTorrent` → if not ready `302 /assets/caching.mp4` → `MatchFile` → `RequestDownloadLink(redirect=false, userIP)` → `302 <signed CDN URL>` |
| `GET /static/*` | CORS `*` | Serves `*.srt` subtitles with `Cache-Control: public, max-age=86400` |
| `GET /assets/caching.mp4` | CORS `*` | Serves embedded status MP4 (`internal/assets`) |
| `POST /admin/reload` | Bearer `ADMIN_RELOAD_TOKEN` (disabled if unset) | Atomically reloads `data/index.json`, `meta/`, `catalog/` from disk |

*(Also mount unprefixed `/catalog/...`, `/meta/...`, `/stream/...` for keyless P2P installs **only when `ADDON_PASSWORD` is unset**; return `403` when `ADDON_PASSWORD` is set.)*

### 3.6 `MatchFile` Priority Order (`internal/debrid/matcher.go`)

1. Exact `[CRC32]` case-insensitive substring match inside `file.Name` (normalized with `filepath.Base`).
2. Exact basename match (case-insensitive) against `variant.FileName`.
3. Exact `file.Size == variant.FileSize` (when `variant.FileSize > 0` and uniquely matches 1 file).
4. Single-file torrent fallback (`len(files) == 1`).
5. Valid `variant.FileIdx` bounds fallback (`*fileIdx >= 0 && *fileIdx < len(files)`).
6. Otherwise return `debrid.ErrFileNotFound`.

---

## 4. Orchestration Operating Protocol (`orchestrate` Skill)

### 4.1 Hard Rule
> **The parent orchestrator agent ONLY orchestrates.** It plans, spawns named subagents, passes verified scout reports into self-contained briefs, inspects verdicts, routes `NEEDS_FIX` loops, and tracks slice completion. **It NEVER writes code, edits files, runs broad reconnaissance directly, or self-reviews.**

### 4.2 Role Routing Table

| Role | Writes? | Responsibilities | Model / Reasoning (Codex `orchestrate`) |
|---|---|---|---|
| `scout` | **No** | Read-only recon: paths, line refs, existing contracts, constraints, available tools/gates. Never edits files. | `gpt-6-luna` / `low` |
| `worker` | **Yes** | Bounded Go backend, scraper, infra, test, and docs edits within assigned disjoint files. | `gpt-6-luna` / `xhigh` |
| `designer` | **Yes** | Bounded `templ` + `htmx` + One Piece CSS/SVG UI edits within assigned disjoint files. | `gpt-6-luna` / `xhigh` |
| `reviewer` | **No** | Independently inspects `git diff` + runs actual verification gates. Returns `PASS` or `NEEDS_FIX` with blocking `file:line` findings. Never edits files. | `gpt-6-luna` / `xhigh` |
| `committer` | **Yes (git only)** | Runs `git status` / `git diff --cached` safety check (no `.env`, secrets, `cache/`), stages **only** slice files, commits with conventional commit message, reports SHA. *(Uses `worker` role if no dedicated `committer` profile exists.)* | `gpt-6-luna` / `low` or `xhigh` per profile |

### 4.3 Mandatory Per-Slice 5-Phase Workflow

Every slice below **must** execute all five phases in order:

```text
1. SCOUT PHASE
   └─ Spawn 1+ read-only `scout` subagents.
   └─ Collect exact file paths, line refs, verbatim contracts, dependencies, and real available gates.

2. WORKER PHASE (disjoint file ownership!)
   └─ Spawn 1+ bounded `worker` / `designer` subagents with self-contained briefs embedding scout findings + verbatim contract.
   └─ Parallelize ONLY when file ownership sets are 100% disjoint.
   └─ Workers report: files changed, test outcomes, deviations, risks.

3. REVIEWER ↔ FIXER LOOP (repeat until PASS)
   └─ Spawn read-only `reviewer` subagent against real `git diff` and acceptance criteria.
   └─ Reviewer independently runs verification gates and returns `PASS` or `NEEDS_FIX`.
   └─ If `NEEDS_FIX`: spawn fixer (`worker`/`designer`) for ALL blocking findings → re-run focused `reviewer`.
   └─ NEVER proceed to Docs or Commit while verdict is `NEEDS_FIX`.

4. DOCS PHASE
   └─ Spawn `worker` to update/create only the docs impacted by this slice (truth-first: describe implemented code, not unbuilt slices).
   └─ Spawn `reviewer` to check doc accuracy against code/diff. Fix if `NEEDS_FIX`.

5. COMMIT PHASE
   └─ Spawn `committer` (`worker` scoped strictly to git) to stage ONLY this slice's files (+ docs), verify no secrets/cache/unrelated files staged, commit with conventional message, and return SHA + clean status.
   └─ Advance to next slice with the new accepted baseline.
```

### 4.4 Self-Contained Brief Template

```text
Bounded <scout|worker|designer|reviewer|committer> in /home/vasu/personal/onepace-debrid (Go 1.25, chi/v5, templ, htmx).
Do NOT touch <out-of-scope files/dirs>.

## Goal
<exact slice goal and testable acceptance criteria>

## Current state (from scout)
<file:line evidence, verbatim excerpts, dependencies, known constraints>

## Contract / Ownership
Allowed files: <explicit list>
Forbidden files: <explicit list>
<verbatim structs/interfaces/routes/error codes shared across parallel agents>

## Tests
<required positive, negative, edge, and regression test cases>

## Gates
<exact commands to run; report exit codes and distinguish blocked/unavailable tools>

## Report
First line (reviewer only): PASS | NEEDS_FIX
Include: files touched, commands run + exit codes, deviations (must be explicit), risks/blockers. Max <N> words.
```

### 4.5 Canonical Verification Gates

Once Slice 1.1 establishes the repo, standard gates are:
- `test -z "$(gofmt -l cmd internal)"`
- `go vet ./...`
- `go test -race ./...`
- `go build -o bin/onepace ./cmd/onepace`
- *(From Slice 4.2 onward)* `templ generate` followed by `git diff --exit-code '*_templ.go'`
- *(In Slice 5.1+)* `docker build -t onepace-debrid:test .`

*(If a tool like `templ`, `ffmpeg`, or `docker` is missing in the environment, `scout` detects it upfront and `reviewer` reports it as `BLOCKED`/`NOT_RUN` — never fabricated as passing.)*

---

## 5. Phase & Slice Dependency Graph

```mermaid
flowchart TD
    S11["Slice 1.1: Repo Scaffold & Core Contracts"] --> S12["Slice 1.2: Security & Config Tokens"]
    S11 --> S21["Slice 2.1: Sheets, Nyaa & Torrent Ingest"]
    S11 --> S22["Slice 2.2: One Pace RSS Enrichment"]
    S11 --> S31["Slice 3.1: Debrid Interface, TorBox, Matcher & Cache"]
    S21 --> S23["Slice 2.3: Subtitles, Kai, Scrape Runner & Parity"]
    S22 --> S23
    S11 --> S32["Slice 3.2: In-Memory Store & Status MP4"]
    S23 --> S32
    S12 --> S41["Slice 4.1: chi Server, Middleware & Stremio/Nuvio Routes"]
    S31 --> S41
    S32 --> S41
    S12 --> S42["Slice 4.2: One Piece templ + htmx Configure UI"]
    S31 --> S42
    S41 --> S51["Slice 5.1: Dockerfile, Compose & GitHub Actions"]
    S42 --> S51
    S51 --> S52["Slice 5.2: E2E Acceptance, Final Docs & Release Readiness"]
```

---

## 6. Detailed Phases & Slices

---

### Phase 1 — Foundation & Core Contracts

#### Slice 1.1 — Repository Scaffold, Shared Types & Core Primitives

- **Goal:** Create the runnable Go repo skeleton at `/home/vasu/personal/onepace-debrid`, initialize git, copy seed data (`arcs.json`, `kai.json`, `seriesCatalog.json`) from `/home/vasu/personal/onepace-stremio-debrid`, define shared canonical structs, and implement `env`, `logging` (with token redactor), `Taskfile.yaml`, `.env.example`, `.air.toml`, `.gitignore`, and minimal `cmd/onepace/main.go` (`serve`, `scrape`, `version`).
- **Acceptance Criteria:**
  - `go.mod` uses `github.com/vasujain275/onepace-debrid`, Go 1.25+, `github.com/go-chi/chi/v5`, `github.com/joho/godotenv`.
  - `internal/env` exposes `GetString`, `GetInt`, `GetBool`, `GetDuration`, `RequireString` with unit tests.
  - `internal/logging` sets up `slog` + `RedactURL(raw string) string` that masks `/c/<token>/...` → `/c/[REDACTED]/...` and strips query strings (`?token=...`) with unit tests.
  - `internal/catalog/types.go` defines canonical `Index`, `EpisodeEntry`, `StreamVariant`, `SubtitleRef`, `CatalogResponse`, `CatalogItem`, `MetaResponse`, `Meta`, `Video`.
  - `cmd/onepace/main.go` parses `serve` / `scrape` / `version` subcommands cleanly (returning non-zero on unknown command).
  - `config/arcs.json`, `config/kai.json`, `catalog/series/seriesCatalog.json` seeded verbatim from `/home/vasu/personal/onepace-stremio-debrid`.
  - `Taskfile.yaml`, `.env.example`, `.air.toml`, `.gitignore` (ignores `bin/`, `cache/`, `.env`, `scripts/subtitles/`).
  - Repo builds and tests pass cleanly.

- **Subagent Workflow:**
  1. **Scout(s):**
     - *Scout-A (Environment & Tools):* Inspect `/home/vasu/personal/onepace-debrid` (confirm contents/git status), check installed versions of `go`, `templ`, `task`, `ffmpeg`, `docker`, `golangci-lint`.
     - *Scout-B (Legacy Seed Data):* Inspect `/home/vasu/personal/onepace-stremio-debrid/{scripts/arcs.json,scripts/kai.json,catalog/series/seriesCatalog.json,meta/series/onepace.json}` (top 40 lines of `onepace.json`) and confirm exact schemas & line counts.
  2. **Worker(s) (2 parallel, disjoint ownership):**
     - *Worker-1 (Scaffold & Config):* Creates `git init` (if not initialized), `go.mod`, `cmd/onepace/main.go`, `Taskfile.yaml`, `.env.example`, `.air.toml`, `.gitignore`, copies seed JSON files into `config/` and `catalog/series/`. Runs `go mod tidy`.
     - *Worker-2 (Core Packages):* Creates `internal/env/{env.go,env_test.go}`, `internal/logging/{logger.go,redact.go,redact_test.go}`, `internal/catalog/types.go`.
     - *(Wait for Worker-1's `go.mod` only if needed; alternatively create `go.mod` first or let Worker-2 run tests after Worker-1 completes.)*
  3. **Reviewer ↔ Fixer Loop:**
     - *Reviewer:* Checks `git status`, `gofmt`, `go vet ./...`, `go test -race ./...`, `go build -o bin/onepace ./cmd/onepace`, verifies no secrets or unwanted files copied from legacy repo, verifies `RedactURL` handles `/c/tok/play/RO_1`, `/c/tok/manifest.json`, `?token=secret`, and bare paths.
     - *Fixer (if `NEEDS_FIX`):* Resolves all blocking findings; focused re-review until `PASS`.
  4. **Docs Phase:**
     - *Worker-Docs:* Creates `docs/README.md` (linking `PLAN.md` + current slice state) and initial `docs/ARCHITECTURE.md` (recording locked-in decisions, why no DB, why All-Go, why `chi`, why `slog`, why manual DI).
     - *Reviewer:* Verifies docs accurately reflect only implemented foundation.
  5. **Commit Phase:**
     - *Committer:* Stages Slice 1.1 files + docs, commits `feat: scaffold onepace-debrid repo and core contracts`.

---

#### Slice 1.2 — Stateless Config Token & `ADDON_PASSWORD` Security Package

- **Goal:** Implement `internal/security` providing `UserConfig` validation, base64url JSON encoding (dev fallback), AES-256-GCM encryption/decryption (when `CONFIG_SECRET` set), and HMAC-SHA256 URL signing/verification (when `ADDON_PASSWORD` set, using `subtle.ConstantTimeCompare` and `hmac.Equal`).
- **Acceptance Criteria:**
  - `ConfigCodec` struct constructed with `{ Secret []byte (0 or 32 bytes), AddonPassword string }`.
  - Rejects invalid non-empty `CONFIG_SECRET` lengths at construction (must decode to 32 bytes for AES-256-GCM).
  - Empty `CONFIG_SECRET` triggers `Encode` prefix `v1p.` and returns `Encrypted() == false` so server startup logs a loud warning.
  - Non-empty `CONFIG_SECRET` produces `v1e.<base64url(nonce12 || ciphertext || tag)>` with a fresh `crypto/rand` nonce per call.
  - Non-empty `ADDON_PASSWORD` appends `.<base64url(hmac)>`; `Decode` rejects unsigned or tampered tokens with `ErrInvalidSignature`.
  - `VerifyPassword(candidate string) bool` uses `subtle.ConstantTimeCompare`; returns `true` when `ADDON_PASSWORD == ""`.
  - `UserConfig.Validate()` enforces `Version == 1`, `Seed ∈ {1,2,3}`, trims `TorBoxKey`, rejects oversized keys (>256 chars), forces `P2PFallback = true` if keyless unless explicitly overridden.
  - `DecodeForEdit(token)` returns non-secret fields + `HasTorBoxKey bool` + `MaskedKey string` (e.g. `tb_••••abcd`) so `/{token}/configure` can show status safely without leaking secrets.
  - Table-driven tests cover: round-trip plain, round-trip encrypted, wrong secret, bit-flipped ciphertext, truncated nonce, missing signature when password set, wrong password signature, invalid JSON, schema version mismatch, empty/default config, non-determinism of random nonce.

- **Subagent Workflow:**
  1. **Scout:** Read `internal/catalog/types.go`, `internal/env/env.go`, `go.mod`, verify Go crypto stdlib usage and existing conventions.
  2. **Worker (1 bounded):** Creates `internal/security/{config_token.go,hmac.go,errors.go,security_test.go}`. No edits outside `internal/security/`.
  3. **Reviewer ↔ Fixer Loop:** Audits cryptographic correctness (random nonce, no ECB/static IV, constant-time compares, no secret values inside error strings), runs `gofmt`, `go vet ./internal/security/...`, `go test -race -v ./internal/security/...`. Loops fix/re-review until `PASS`.
  4. **Docs Phase:** *Worker-Docs* creates `docs/SECURITY.md` documenting token wire format, `CONFIG_SECRET` generation (`openssl rand -base64 32`), `ADDON_PASSWORD` behavior, no-server-key guarantee, and `requestdl?redirect=false` plan (clearly marked planned until Slice 3.1). *Reviewer* checks accuracy.
  5. **Commit Phase:** *Committer* commits `feat(security): add stateless config tokens and HMAC password signing`.

---

### Phase 2 — Go Scraper & Data Pipeline

#### Slice 2.1 — Google Sheets, Nyaa & Torrent Bencode Ingest

- **Goal:** Port `scripts/sheets.ts` and `.torrent` parsing from `scripts/parse.ts` into Go, preserving `fileName`, `crc32`, `fileSize`, and `trackers`, with atomic `cache/nyaa.json` persistence and rate limiting (`1 req/s`).
- **Acceptance Criteria:**
  - `internal/scraper/sheets.go`: fetches `EPISODES` overview (`B2:B`), batch-fetches per-arc rows (`'<title>'!B2:G`), fetches `DESCRIPTIONS` (`A2:D`), strips `\s+\((TBR|WIP)\)$`, skips `(G8)` episodes, parses release dates, attaches CRC32 and Nyaa URL. Uses plain `net/http` against Google Sheets REST v4 (no heavy SDK!).
  - `internal/scraper/nyaa.go`: supports both `https://nyaa.si/view/<id>` and `https://nyaa.si/?q=<hash>`, extracts `<kbd>([0-9a-f]{40})</kbd>`, enforces `1 req/s` limiter, caches bidirectionally in `cache/nyaa.json` with **mutex + atomic temp-file rename** (fixing legacy unawaited write bug!).
  - `internal/scraper/torrent.go`: caches `<infoHash>.torrent` under `cache/`, accepts direct `.torrent` URL override (for RSS direct URLs!), decodes bencode (`github.com/jackpal/bencode-go` or `github.com/anacrolix/torrent/metainfo` — scout recommends smallest pure-Go option), computes SHA-1 infoHash, extracts `Files[] { Index, Name, Size }` + `Trackers[]`, matches target file ending with `[<CRC32>].mkv`, sets `FileIdx = nil` for single-file torrents.
  - Comprehensive unit tests using `httptest.Server` fixtures and synthetic bencode `.torrent` bytes (single-file, multi-file, missing CRC32, rate-limit caching hit, atomic `nyaa.json` persistence, redirect handling on `?q=`).

- **Subagent Workflow:**
  1. **Scout(s):**
     - *Scout-A:* Read `/home/vasu/personal/onepace-stremio-debrid/scripts/sheets.ts` and `scripts/parse.ts` verbatim; document every regex, spreadsheet ID, column index, edge case (`(G8)`, `(TBR|WIP)`, `q=` redirect), and cache filename.
     - *Scout-B:* Inspect `internal/scraper/` (empty), `internal/catalog/types.go`, `go.mod`. Recommend minimal pure-Go bencode dependency (`CGO_ENABLED=0`).
  2. **Worker(s) (2 parallel, disjoint ownership after shared `internal/scraper/types.go` defined):**
     - *Worker-1:* Creates `internal/scraper/types.go` (shared contract), `internal/scraper/sheets.go`, `internal/scraper/sheets_test.go`.
     - *Worker-2:* Creates `internal/scraper/nyaa.go`, `internal/scraper/torrent.go`, `internal/scraper/nyaa_test.go`, `internal/scraper/torrent_test.go`. *(If both need `types.go`, run a tiny contract commit or have Worker-1 define only `types.go` first in brief order.)*
  3. **Reviewer ↔ Fixer Loop:** Verifies exact parity of Sheets URLs/ranges/regexes, checks atomic cache writes (no race/lost writes under `-race`), verifies `torrent.go` preserves `fileName`, `crc32`, `fileSize`, `trackers`, runs `gofmt`, `go vet ./...`, `go test -race ./internal/scraper/...`. Loop until `PASS`.
  4. **Docs Phase:** *Worker-Docs* starts `docs/DATA-PIPELINE.md` (ingest layer). *Reviewer* checks accuracy.
  5. **Commit Phase:** *Committer* commits `feat(scraper): port Sheets, Nyaa, and torrent bencode ingest to Go`.

---

#### Slice 2.2 — One Pace RSS Enrichment (`onepace.net/en/releases/rss.xml`)

- **Goal:** Build `internal/scraper/rss.go` using Go stdlib `encoding/xml` to fetch and parse `https://onepace.net/en/releases/rss.xml`, extracting `resolution`, `audioTracks`, `subtitleTracks`, `dubtitles`, `mangaChapters`, `animeEpisodes`, `cut` (`regular`/`extended`), `crc32`, `infoHash`, `trackers`, and direct `https://onepace.net/torrents/<hash>.torrent` URL. Must gracefully degrade on network failure or beta format drift.
- **Acceptance Criteria:**
  - Parses RSS `<item>` elements including `torrent:infoHash`, `torrent:magnetURI`, `torrent:fileName`, `<enclosure url="...">`, `<category>` (`cut/regular`, `cut/extended`), `<link>`, `<pubDate>`, and HTML `<dl><dt>/<dd>` inside `<description>` CDATA.
  - Parses `dn=` / title CRC32 (`\[([0-9A-Fa-f]{8})\]`) and extracts `tr=` tracker list from `magnetURI`.
  - Distinguishes individual episode items from multi-episode batch items (`01-24`).
  - Indexes parsed items by lowercase `infoHash`, uppercase `crc32`, and normalized `(arcTitle, episodeNumber, cut)` key so Extended Cuts can be paired with their matching regular Sheets episode.
  - On HTTP error, timeout, or invalid XML: returns empty index + structured `slog.Warn` (never fails the scrape!).
  - Unit tests use a realistic trimmed XML fixture under `internal/scraper/testdata/rss_sample.xml` covering: regular cut, extended cut, older item without `<dl>`, batch pack, missing enclosure, malformed HTML inside CDATA, and HTTP 500 graceful fallback.

- **Subagent Workflow:**
  1. **Scout:** Inspect live sample structure (or confirm exact fields: `cut/regular`, `cut/extended`, `Covered manga chapters`, `Covered anime episodes`, `Resolution`, `Subtitle tracks`, `Dubtitles`, `Audio tracks`, `enclosure`, `torrent:infoHash`, `torrent:magnetURI`, `torrent:fileName`). Verify `internal/scraper/types.go` contracts.
  2. **Worker (1 bounded):** Creates `internal/scraper/rss.go`, `internal/scraper/rss_test.go`, `internal/scraper/testdata/rss_sample.xml`.
  3. **Reviewer ↔ Fixer Loop:** Checks XML namespace handling (`http://xmlns.ezrss.it/0.1/`), HTML entity unescaping in `magnetURI`, graceful error handling, no external XML deps needed, runs `gofmt`, `go vet ./internal/scraper/...`, `go test -race -v ./internal/scraper/...`. Loop until `PASS`.
  4. **Docs Phase:** *Worker-Docs* updates `docs/DATA-PIPELINE.md` with RSS enrichment fields & graceful degradation notes. *Reviewer* verifies.
  5. **Commit Phase:** *Committer* commits `feat(scraper): add One Pace RSS metadata and extended-cut enrichment`.

---

#### Slice 2.3 — Subtitles Converter, Kai Gap-Filler, `scrape` Runner & Parity Check

- **Goal:** Port `scripts/subtitles.ts`, `scripts/utils.ts` (anime range parser + diff logging), and `scripts/scrape.ts` (including Kai fallback) into Go; integrate RSS enrichment & Extended Cut alternate variants; write `data/index.json`, `meta/series/onepace.json`, `catalog/series/seriesCatalog.json`, and `static/*.srt`; wire `onepace scrape`; and verify parity against `/home/vasu/personal/onepace-stremio-debrid`.
- **Acceptance Criteria:**
  - `internal/scraper/subtitles.go`: maps all 12 language names from legacy `LANG_CODES` (`Alternate`/`English`/`Extended`→`eng`, `Arabic`→`ara`, `Deutsch`→`ger`, `French`→`fre`, `Italian`→`ita`, `Japanese`→`jpn`, `Polish`→`pol`, `Portugues`→`por`, `Spanish`→`spa`, `Turkish`→`tur`), runs `ffmpeg` via `os/exec`, strips `{...}` ASS tags, emits **relative** `static/<id>_<lang>.srt` paths (no hardcoded domain!), deduplicates languages per episode, removes stale `.srt` files.
  - `internal/scraper/kai.go`: exact port of `getCoveredAnimeEpisodes` (including `Episode of ...` specials and `... (movie N)` skip rules) + Kai gap-filling appending synthetic episodes at end of matching arc season with `source: "kai"`.
  - `internal/scraper/runner.go`:
    - Orchestrates Sheets + optional RSS (degrades gracefully) + Torrent matching + Subtitles + Kai.
    - When RSS provides a matching `cut/extended` item for an episode, downloads/parses its torrent (preferring direct `enclosure` URL before Nyaa) and appends it as a second `StreamVariant` (`variant: "extended"`).
    - Writes `data/index.json` and `meta/series/onepace.json` atomically (`*.tmp` → `os.Rename`).
    - Logs concise release/update summary (compatible with CI notifications).
    - Validates invariants: every arc exists in `config/arcs.json`; no duplicate episode IDs.
  - `cmd/onepace/main.go` wires `scrape` subcommand reading env flags (`GOOGLE_API_KEY`, `SUBTITLES_DIR`, `RSS_URL`, `RSS_ENABLED`, `DATA_DIR`).
  - Unit tests cover: `getCoveredAnimeEpisodes` (singles, ranges, intro, specials, movies, unknown error), subtitle tag stripping + language dedupe (with fake runner interface when `ffmpeg` absent), Kai gap fill, Extended Cut pairing, atomic output writes, stale `.srt` cleanup.
  - Parity test/report compares a fixture/dry-run (or live run if `GOOGLE_API_KEY` + subtitles repo available) against legacy `/home/vasu/personal/onepace-stremio-debrid/meta/series/onepace.json` and records exact diffs (including legacy's 4 orphan streams and 2 streamless videos).

- **Subagent Workflow:**
  1. **Scout:** Read legacy `scripts/subtitles.ts`, `scripts/utils.ts`, `scripts/scrape.ts` verbatim; inspect `internal/scraper/*.go` and `cmd/onepace/main.go`. Report whether `ffmpeg` and `GOOGLE_API_KEY` exist in the current environment.
  2. **Worker(s) (2 parallel, disjoint ownership):**
     - *Worker-1:* Creates `internal/scraper/subtitles.go`, `internal/scraper/subtitles_test.go`, `internal/scraper/kai.go`, `internal/scraper/kai_test.go`.
     - *Worker-2:* Creates `internal/scraper/runner.go`, `internal/scraper/runner_test.go`, updates `cmd/onepace/main.go` (`scrape` subcommand). *(Waits for or aligns strictly with Worker-1 function signatures specified in brief.)*
  3. **Reviewer ↔ Fixer Loop:** Checks exact legacy parity (language codes, anime range regex, Kai ordering, stale cleanup), verifies relative subtitle paths, atomic JSON writes, RSS fallback behavior, runs `gofmt`, `go vet ./...`, `go test -race ./...`, `go build -o bin/onepace ./cmd/onepace`. Loop until `PASS`.
  4. **Docs Phase:** *Worker-Docs* completes `docs/DATA-PIPELINE.md` (end-to-end flow, invariants, failure modes, RSS beta fallback, Extended Cuts) and updates `docs/CODEMAP.md`. *Reviewer* checks.
  5. **Commit Phase:** *Committer* commits `feat(scraper): complete Go scraper runner with subtitles, Kai fallback, and extended cuts`.

---

### Phase 3 — Debrid Layer & In-Memory Store

#### Slice 3.1 — Debrid Interface, TorBox Client, File Matcher & TTL Cache

- **Goal:** Implement `internal/debrid` (`Provider` interface, sentinel errors, `infoHash`-keyed TTL cache, multi-step `MatchFile`) and `internal/debrid/torbox` (complete TorBox REST v1 client with `requestdl?redirect=false` and token-safe errors).
- **Acceptance Criteria:**
  - `internal/debrid/types.go`: verbatim `Provider` interface, DTOs, and sentinel errors (`ErrUnauthorized`, `ErrRateLimited`, `ErrNotCached`, `ErrNotReady`, `ErrFileNotFound`).
  - `internal/debrid/cache.go`: thread-safe `infoHash`-keyed TTL cache (`5m` cached / `1m` uncached, configurable, lowercase normalized hash keys, max entries bound with expired/oldest eviction so memory stays tiny). **Never keyed by API key.**
  - `internal/debrid/matcher.go`: implements exact 5-step priority (`[CRC32]` → basename → unique `fileSize` → single-file → `fileIdx` bounds → `ErrFileNotFound`).
  - `internal/debrid/torbox/client.go`:
    - Base URL configurable (default `https://api.torbox.app/v1/api`, for `httptest`).
    - `VerifyKey`: `GET /user/me` with `Authorization: Bearer <key>`. Maps 401/403 → `ErrUnauthorized`, 429 → `ErrRateLimited`.
    - `CheckCached`: batches hashes in chunks of `100`, `GET /torrents/checkcached?hash=...&format=object&list_files=true`.
    - `ListTorrents`: `GET /torrents/mylist` (handles array `data`).
    - `GetTorrent`: `GET /torrents/mylist?id=<torrentID>` (handles single-object `data`).
    - `CreateTorrent`: `POST /torrents/createtorrent` (`multipart/form-data`: `magnet`, `seed`, `add_only_if_cached`). Maps `404` / `DOWNLOAD_NOT_CACHED` → `ErrNotCached`.
    - `RequestDownloadLink`: `GET /torrents/requestdl?token=<key>&torrent_id=<tid>&file_id=<fid>&redirect=false[&user_ip=<ip>]`. Returns JSON `data` string (signed CDN URL). **Never returns or logs the outbound URL containing `token=`.**
    - Proper HTTP timeout (e.g. `15s`) and context cancellation on all calls.
  - Exhaustive unit tests (`cache_test.go`, `matcher_test.go`, `torbox/client_test.go`): batching >100 hashes, cache TTL expiry & eviction, all 6 matcher branches, TorBox 200/401/404 `DOWNLOAD_NOT_CACHED`/429/malformed JSON, `redirect=false` extraction, error string never contains API key.

- **Subagent Workflow:**
  1. **Scout:** Inspect `internal/catalog/types.go`, `internal/logging/redact.go`, `go.mod`. Verify TorBox endpoint contract from Section 3.4 & security rules.
  2. **Worker(s) (2 parallel, disjoint ownership):**
     - *Worker-1:* Creates `internal/debrid/{types.go,cache.go,matcher.go,cache_test.go,matcher_test.go}`.
     - *Worker-2:* Creates `internal/debrid/torbox/{client.go,client_test.go}`. *(Receives verbatim `internal/debrid/types.go` contract in brief.)*
  3. **Reviewer ↔ Fixer Loop:** Audits error messages for API-key leaks, checks `redirect=false` handling, checks batching & `data` array vs object decoding on `/mylist`, checks race safety on TTL cache, runs `gofmt`, `go vet ./...`, `go test -race -v ./internal/debrid/...`. Loop until `PASS`.
  4. **Docs Phase:** *Worker-Docs* updates `docs/SECURITY.md` (`requestdl?redirect=false` now implemented, cache isolation) and `docs/CODEMAP.md`. *Reviewer* verifies.
  5. **Commit Phase:** *Committer* commits `feat(debrid): add Provider interface, TorBox client, matcher, and TTL cache`.

---

#### Slice 3.2 — Immutable In-Memory Catalog Store & Embedded Status MP4

- **Goal:** Implement `internal/catalog/store.go` loading `catalog/series/seriesCatalog.json`, `meta/series/onepace.json`, and `data/index.json` into an immutable snapshot swapped via `atomic.Pointer`, plus embed a tiny valid `caching.mp4` status video in `internal/assets/`.
- **Acceptance Criteria:**
  - `Store.Load(dataDir string) error` reads all three JSON files, validates non-empty episode map, builds lookup maps, and atomically swaps snapshot (leaves old snapshot intact if reload fails!).
  - Read methods (lock-free via `atomic.Pointer.Load()`): `Catalog(search string)`, `Meta()`, `Episode(id string)`, `Variant(episodeID, variant string)`, `Stats() (episodes int, loadedAt time.Time)`.
  - Case-insensitive `search` filtering for Stremio `catalog` extra (`search`).
  - `internal/assets/caching.mp4`: small valid MP4 (<200 KB) embedded via `//go:embed caching.mp4` in `internal/assets/assets.go` (generated with `ffmpeg` if available — e.g. 6-second dark Grand Line status card "Caching on TorBox — try again shortly" — or clearly flagged as blocked if `ffmpeg` is absent; never fake corrupt bytes!).
  - Unit tests including concurrent reads + repeated `Load()` reload test under `-race`, failed-reload-preserves-previous-snapshot test, search filter test, missing variant fallback.

- **Subagent Workflow:**
  1. **Scout:** Inspect `internal/catalog/types.go`, check `ffmpeg` availability for generating `caching.mp4`, check `data/`/`meta/`/`catalog/` layout.
  2. **Worker(s) (2 parallel, disjoint ownership):**
     - *Worker-1:* Creates `internal/catalog/{store.go,store_test.go}`.
     - *Worker-2:* Generates `internal/assets/caching.mp4` (if `ffmpeg` present) and creates `internal/assets/{assets.go,assets_test.go}` validating non-empty MP4 `ftyp` box header.
  3. **Reviewer ↔ Fixer Loop:** Checks atomic swap semantics (failed reload never blanks snapshot), verifies `caching.mp4` size & valid MP4 header, runs `gofmt`, `go vet ./...`, `go test -race -v ./internal/catalog/... ./internal/assets/...`. Loop until `PASS`.
  4. **Docs Phase:** *Worker-Docs* updates `docs/ARCHITECTURE.md` (in-memory snapshot + reload lifecycle) and `docs/CODEMAP.md`. *Reviewer* verifies.
  5. **Commit Phase:** *Committer* commits `feat(catalog): add atomic in-memory store and embedded caching status MP4`.

---

### Phase 4 — HTTP Server, Stremio/Nuvio Protocol & One Piece Web UI

#### Slice 4.1 — `chi` Server, Middleware & Stremio/Nuvio Addon Endpoints

- **Goal:** Implement `internal/middleware/*`, `internal/addon/{types.go,service.go,handler.go}`, and wire `cmd/onepace/api.go` + `serve` subcommand with graceful shutdown, `SIGHUP` reload, `POST /admin/reload`, CORS, rate limiting, token-redacted logging, and complete Stremio + Nuvio addon protocol endpoints.
- **Acceptance Criteria:**
  - `internal/middleware`:
    - `cors.go`: `Access-Control-Allow-Origin: *`, handles `OPTIONS` preflight cleanly.
    - `logging.go`: `slog` request log passing path through `logging.RedactURL`; never logs raw token or query string.
    - `ratelimit.go`: thread-safe per-IP token-bucket limiter (`RATE_LIMIT_CONFIGURE_RPM`, `RATE_LIMIT_PLAY_RPM`) with periodic stale-bucket cleanup; honors `X-Forwarded-For` when `TRUST_PROXY=true`.
    - `security.go`: `NoStoreNoReferrer` middleware setting `Cache-Control: no-store` and `Referrer-Policy: no-referrer`.
  - `internal/addon/service.go`:
    - `Manifest(cfg *security.UserConfig, passwordRequired bool)`: returns `id: "dev.vasujain.onepace-debrid"`, `resources: ["catalog", {"name":"meta","types":["series"]}, "stream"]`, `catalogs: [{type:"series", id:"seriesCatalog", name:"One Pace", extra:[{name:"search", isRequired:false}]}]`, `behaviorHints: { configurable: true, configurationRequired: ... }`.
    - `Streams(ctx, episodeID, cfg, baseURL, token)`:
      - Loads episode variants (`regular` first, then `extended` if present).
      - If `cfg.TorBoxKey != ""`: checks `debrid.Cache`, calls `CheckCached` for misses, stores results in TTL cache.
      - Emits TorBox `/c/{token}/play/{episodeID}?variant=<v>` streams FIRST:
        - Badges: `[TB+]`, `[TB DL]`, `1080p`, `Dual Audio` (if `en`+`ja`), `Extended Cut` (if `extended`), `One Piece Kai (Hardcoded Sub)` (if `source == "kai"`), manga chapters, file size.
        - If `!cfg.AllowUncached` and uncached: omits TorBox stream for that variant.
        - Rewrites `subtitles[].url` using `baseURL + "/" + path`.
        - Sets `behaviorHints: { bingeGroup: "onepace-debrid-<source>-<variant>", filename: variant.FileName }`.
      - If `cfg.TorBoxKey == ""` OR `cfg.P2PFallback`: appends P2P `infoHash` + `fileIdx` + `sources: ["tracker:..."]` + `subtitles` stream(s) after TorBox stream(s).
      - Graceful degradation: if TorBox `CheckCached` fails (`ErrRateLimited` / network timeout), logs redacted warning; returns P2P fallback if enabled or uncached notice stream.
    - `ResolvePlay(ctx, episodeID, variantName, cfg, userIP)`:
      - Requires `cfg.TorBoxKey != ""` (else `400`).
      - Looks up episode + variant (`404` if missing).
      - Calls `ListTorrents` to find existing torrent matching `infoHash` (avoids duplicates / slot exhaustion).
      - If absent, calls `CreateTorrent(magnet with trackers, cfg.Seed, !cfg.AllowUncached)`.
        - On `ErrNotCached` (when cached-only): return friendly error / `404`.
      - Calls `GetTorrent(torrentID)`. If `DownloadState != "completed"` (or `Progress < 1`): returns `ErrNotReady` → handler responds `302 /assets/caching.mp4`.
      - Calls `debrid.MatchFile`.
      - Calls `RequestDownloadLink(torrentID, file.ID, userIP)` (`redirect=false`).
      - Handler responds `302` with `Location: <signed CDN URL>` and `Cache-Control: no-store`.
  - `cmd/onepace/api.go` wires: `/healthz`, `/manifest.json`, `/c/{token}/{manifest.json,catalog/...,meta/...,stream/...,play/{episodeID}}`, conditional unprefixed keyless routes (disabled with `403` when `ADDON_PASSWORD` set), `/static/*`, `/assets/caching.mp4`, `/admin/reload` (only when `ADMIN_RELOAD_TOKEN` set), `SIGHUP` reload goroutine, `SIGINT`/`SIGTERM` graceful shutdown (30s drain), loud startup warning if `CONFIG_SECRET` unset.
  - Integration tests (`addon_test.go`) using `httptest` + fake `debrid.Provider` covering: manifest (with/without `ADDON_PASSWORD`), catalog search, meta, stream (keyless P2P, TorBox cached, TorBox uncached w/ `AllowUncached=true` and `false`, Extended Cut 2nd stream, Kai badge, dynamic subtitle URLs, TorBox error fallback), play (existing torrent reuse, new torrent created, not-ready → `302 /assets/caching.mp4`, completed → `302 <signed CDN URL>` with NO API key in `Location`, `ErrNotCached`, invalid token/HMAC → `403`), rate limit `429`, `/admin/reload` auth, log output contains zero API keys or raw tokens.

- **Subagent Workflow:**
  1. **Scout:** Inspect `internal/security`, `internal/catalog`, `internal/debrid`, `internal/assets`, `internal/logging`, `internal/env`, `cmd/onepace/main.go`. Confirm exact signatures & types.
  2. **Worker(s) (2 parallel, disjoint ownership):**
     - *Worker-1:* Creates `internal/middleware/{cors.go,logging.go,ratelimit.go,security.go,middleware_test.go}`.
     - *Worker-2:* Creates `internal/addon/{types.go,service.go,handler.go,addon_test.go}` and updates `cmd/onepace/{main.go,api.go}`. *(Receives verbatim middleware function signatures in brief so both compile cleanly together.)*
  3. **Reviewer ↔ Fixer Loop:** Inspects every route against Section 3.5, checks `ADDON_PASSWORD` cannot be bypassed via unprefixed routes, verifies `Location` header never contains TorBox API key, verifies logs redact `/c/<token>/`, verifies CORS `*`, runs `gofmt`, `go vet ./...`, `go test -race ./...`, `go build -o bin/onepace ./cmd/onepace`. Loop until `PASS`.
  4. **Docs Phase:** *Worker-Docs* updates `docs/ARCHITECTURE.md` (request lifecycle & route table), `docs/CODEMAP.md`, `docs/OPERATIONS.md` (`serve` env vars, `SIGHUP`, `/admin/reload`). *Reviewer* verifies.
  5. **Commit Phase:** *Committer* commits `feat(addon): implement chi server, middleware, and Stremio/Nuvio endpoints`.

---

#### Slice 4.2 — One Piece-Themed `templ` + `htmx` Configure Web UI

- **Goal:** Build the Comet-inspired, **One Piece themed** web configuration interface at `/configure` (and edit mode at `/c/{token}/configure`) using Go + `templ` + vendored `htmx` + embedded hand-crafted CSS (zero Node/npm build!).
- **Acceptance Criteria:**
  - Vendored `internal/configure/static/htmx.min.js` + `styles.css` embedded via `//go:embed` (zero broken external JS CDNs).
  - **One Piece Visual Theme** (`styles.css` + inline SVGs in `layout.templ`):
    - Dark Grand Line nautical palette (deep ocean slate `#0B1320`, aged parchment accents `#F2E6C9`, Straw Hat gold `#EAB308`, Jolly Roger crimson `#C81E1E`, crisp readable contrast ≥4.5:1 WCAG).
    - Inline SVG Straw Hat / Log Pose compass emblem, subtle wanted-poster border/stamp motif on the install card, tasteful micro-animations, responsive mobile + desktop layout.
  - Form features (`configure.templ`):
    - TorBox API key password input (with show/hide toggle & link to TorBox API settings) + **HTMX "Verify Key" button** (`POST /api/configure/verify` → inline verified/invalid badge partial).
    - `ADDON_PASSWORD` field rendered **only when server has `ADDON_PASSWORD` configured**.
    - Toggles: **Allow Uncached Downloads** (checked by default!), **Include P2P Fallback** (checked by default), **Seeding Preference** (`Auto` / `Seed` / `Don't Seed`).
    - Submit button ("Set Sail — Generate Install Link") → HTMX `POST /api/configure/generate` returning `partials.templ` install card:
      - **1-Click Install in Stremio** (`stremio://<host>/c/<token>/manifest.json`)
      - **Copy HTTPS URL for Nuvio** (`https://<host>/c/<token>/manifest.json`) with one-click copy feedback
      - Brief Nuvio tip: *don't double-configure TorBox in Nuvio's native settings if using this addon's TorBox stream URLs*
      - Edit/Reconfigure link (`/c/<token>/configure`)
      - Clear security badge noting whether `CONFIG_SECRET` encryption is active (or dev-mode warning if unset).
  - Route wiring mounted in `cmd/onepace/api.go` (`GET /` → `302 /configure`, `GET /configure`, `GET /c/{token}/configure`, `POST /api/configure/verify`, `POST /api/configure/generate`, `GET /ui/*` embedded static assets) with `NoStoreNoReferrer` + rate limiting on `/api/configure/*`.
  - Backend tests (`configure_test.go`): verify key success/401/429, generate success (plain + encrypted + HMAC-signed), generate rejected on wrong/missing `ADDON_PASSWORD` (`401`), edit mode pre-fills toggles & masked key without leaking raw API key or password, `no-store` & `no-referrer` headers present, XSS auto-escaping verified (templ guarantees this).

- **Subagent Workflow:**
  1. **Scout:** Inspect `cmd/onepace/api.go`, `internal/security`, `internal/middleware`, `internal/debrid`, check if `templ` CLI is installed (and note exact version / install step if missing).
  2. **Worker + Designer (2 parallel, disjoint ownership):**
     - *Worker (Backend Handler & Service):* Creates `internal/configure/{types.go,service.go,handler.go,configure_test.go}` and wires routes in `cmd/onepace/api.go`. *(Shares verbatim ViewModel & HTMX endpoint contract with Designer!)*
     - *Designer (Templates, CSS, SVG & HTMX):* Downloads/vendors `htmx.min.js`, creates `internal/configure/static/{styles.css,htmx.min.js}`, `internal/configure/templates/{layout.templ,configure.templ,partials.templ}`, runs `templ generate` to emit `*_templ.go`.
  3. **Reviewer ↔ Fixer Loop:** Checks `templ generate` clean (no drift), inspects HTML/accessibility/contrast/mobile CSS/no inline secret leakage, checks `ADDON_PASSWORD` enforced server-side (not just hidden in UI), checks `no-store`/`no-referrer`, runs `gofmt`, `go vet ./...`, `go test -race ./...`, `go build -o bin/onepace ./cmd/onepace`. Loop until `PASS`.
  4. **Docs Phase:** *Worker-Docs* updates `docs/ARCHITECTURE.md` (UI layer + `templ`), `docs/CODEMAP.md`, `docs/SECURITY.md` (`no-store`, `no-referrer`, masked edit view), `Taskfile.yaml` (if `templ` target needs tweak). *Reviewer* checks.
  5. **Commit Phase:** *Committer* commits `feat(configure): add One Piece themed templ + htmx configure UI`.

---

### Phase 5 — Packaging, Automation & End-to-End Verification

#### Slice 5.1 — Multi-Stage Dockerfile, Compose & GitHub Actions Workflows

- **Goal:** Add production `Dockerfile` (`CGO_ENABLED=0` static binary, minimal Alpine/distroless runtime copying `bin/onepace` + `data/` + `meta/` + `catalog/` + `static/`), `docker-compose.yaml`, `.github/workflows/ci.yml`, and `.github/workflows/scrape.yml`.
- **Acceptance Criteria:**
  - `Dockerfile`: multi-stage build (`golang:1.25-alpine` builder → `scratch` or `alpine:3.21` with CA certs + non-root user), `CGO_ENABLED=0`, exposes `8080`, `HEALTHCHECK` against `/healthz`. (No `ffmpeg` or `GOOGLE_API_KEY` inside the runtime serve image!)
  - `docker-compose.yaml`: builds image, loads `.env`, exposes `8080:8080`, optional read-only volume mounts for `data/`, `meta/`, `catalog/`, `static/` if operator wants live reload without rebuild.
  - `.github/workflows/ci.yml`: PR/push check running `templ generate` + drift check, `gofmt` check, `go vet ./...`, `go test -race ./...`, `go build`, Docker build smoke test.
  - `.github/workflows/scrape.yml`: hourly cron (`0 * * * *`) + `workflow_dispatch`: checks out repo + `one-pace/one-pace-public-subtitles`, sets up Go + FFmpeg, restores/saves `cache/`, runs `onepace scrape`, commits only generated changes (`data/`, `meta/`, `catalog/`, `static/`), optionally triggers `POST $RELOAD_URL` with `ADMIN_RELOAD_TOKEN` when configured.
  - `docker build -t onepace-debrid:test .` succeeds (or marked `BLOCKED` if Docker daemon unavailable) and image size + non-root execution verified.

- **Subagent Workflow:**
  1. **Scout:** Inspect `Taskfile.yaml`, `.env.example`, `.gitignore`, legacy `/home/vasu/personal/onepace-stremio-debrid/.github/workflows/update.yaml`, check `docker` availability.
  2. **Worker (1 bounded):** Creates `Dockerfile`, `docker-compose.yaml`, `.dockerignore`, `.github/workflows/ci.yml`, `.github/workflows/scrape.yml`.
  3. **Reviewer ↔ Fixer Loop:** Audits Dockerfile security (non-root, CA certs for TorBox HTTPS, `CGO_ENABLED=0`, `.dockerignore` excludes `.env`/`cache/`/`.git`), audits workflow permissions (`contents: write` only on `scrape.yml`), validates YAML syntax, runs `docker build` (if available) + `go test -race ./...`. Loop until `PASS`.
  4. **Docs Phase:** *Worker-Docs* updates `docs/OPERATIONS.md` (Docker deploy, CI secrets/vars: `GOOGLE_API_KEY`, optional `RELOAD_URL` + `ADMIN_RELOAD_TOKEN`, reverse-proxy HTTPS checklist). *Reviewer* checks.
  5. **Commit Phase:** *Committer* commits `chore(deploy): add Dockerfile, compose, and GitHub Actions workflows`.

---

#### Slice 5.2 — End-to-End Acceptance Verification, Docs Finalization & Release Readiness

- **Goal:** Run a complete end-to-end verification pass against the compiled binary (and container if available) with a local mock TorBox HTTP server, finalize user-facing `README.md` and maintainer docs (`docs/QA-CHECKLIST.md`, `docs/ARCHITECTURE.md`, `docs/CODEMAP.md`), and verify release readiness.
- **Acceptance Criteria:**
  - All automated gates pass cleanly: `templ generate` (no drift), `gofmt`, `go vet ./...`, `go test -race ./...`, `go build -o bin/onepace ./cmd/onepace`, `docker build` (if available).
  - E2E smoke test script/suite (`internal/addon/e2e_test.go` or `tests/e2e_test.go`) exercising the **real compiled HTTP router** against a mock TorBox server:
    1. Keyless mode → P2P streams work, manifest `configurationRequired: false`.
    2. TorBox cached → `[TB+]` stream returned; `/play` reuses existing torrent or calls `createtorrent`, then `requestdl?redirect=false`, returns `302` to signed CDN URL (**no API key in `Location` header or logs!**).
    3. TorBox uncached (default `AllowUncached=true`) → `[TB DL]` stream returned; `/play` queues torrent, returns `302 /assets/caching.mp4` while downloading, then `302 <CDN URL>` once completed.
    4. TorBox uncached with `AllowUncached=false` → omitted (falls back to P2P if enabled).
    5. Extended Cut episode returns both `regular` and `extended` streams.
    6. `ADDON_PASSWORD` enabled → bare `/manifest.json` sets `configurationRequired: true`; bare `/stream/...` returns `403`; wrong password on `/api/configure/generate` returns `401`; signed token works; tampered token returns `403`.
    7. `CONFIG_SECRET` enabled → token starts with `v1e.`, does not contain base64 of raw TorBox key, server logs redact `/c/<token>/` completely.
    8. Concurrent `/play` + `/admin/reload` passes under `-race`.
  - Optional RSS + runtime RSS measurement recorded if Docker runs (confirming ~10–25 MB idle RSS target!).
  - Complete `README.md` covering: project overview (One Pace + Kai + TorBox), Stremio 1-click install, Nuvio install + double-config warning, self-hosting with Docker + `CONFIG_SECRET` + `ADDON_PASSWORD`, scraping, credits to upstream (`au2001`, `fedew04`, `roshank231`, One Pace volunteers).
  - `docs/QA-CHECKLIST.md` created with manual Stremio (Desktop/Android/Web/iOS) and Nuvio smoke checks.

- **Subagent Workflow:**
  1. **Scout:** Inspect the entire `/home/vasu/personal/onepace-debrid` tree for leftover TODOs, dead files, missing tests, doc drift, and verify current git status.
  2. **Worker (1 bounded):** Adds E2E acceptance test suite (`internal/addon/e2e_test.go`), fixes any minor gap discovered by test run.
  3. **Reviewer ↔ Fixer Loop:** Runs **every** verification gate + E2E suite, verifies zero secrets/tokens in captured test logs, checks `README` / doc claims against actual binary flags/env vars. Loops fix/re-review until `PASS`.
  4. **Docs Phase:** *Worker-Docs* finalizes `README.md`, `docs/QA-CHECKLIST.md`, `docs/README.md`, and checks off all completed slices in `docs/PLAN.md`. *Reviewer* performs final truth-first docs audit.
  5. **Commit Phase:** *Committer* commits `test(e2e): add acceptance suite and finalize docs for v1.0`.

---

## 7. Slice Completion Tracker

- [x] **Slice 1.1** — Repository Scaffold, Shared Types & Core Primitives
- [x] **Slice 1.2** — Stateless Config Token & `ADDON_PASSWORD` Security Package
- [x] **Slice 2.1** — Google Sheets, Nyaa & Torrent Bencode Ingest
- [x] **Slice 2.2** — One Pace RSS Enrichment (`onepace.net/en/releases/rss.xml`)
- [x] **Slice 2.3** — Subtitles Converter, Kai Gap-Filler, `scrape` Runner & Parity Check
- [x] **Slice 3.1** — Debrid Interface, TorBox Client, File Matcher & TTL Cache
- [x] **Slice 3.2** — Immutable In-Memory Catalog Store & Embedded Status MP4
- [x] **Slice 4.1** — `chi` Server, Middleware & Stremio/Nuvio Addon Endpoints
- [ ] **Slice 4.2** — One Piece-Themed `templ` + `htmx` Configure Web UI
- [ ] **Slice 5.1** — Multi-Stage Dockerfile, Compose & GitHub Actions Workflows
- [ ] **Slice 5.2** — End-to-End Acceptance Verification, Docs Finalization & Release Readiness

---

## 8. Explicit Post-v1 Scope (Out of Scope for This Plan)

- **Episode thumbnails** (optional TMDB/TVDB/Kitsu enrichment by first `animeEpisodes` number — Sheets currently has `0/463`).
- **Additional debrid providers** (Real-Debrid, AllDebrid, Premiumize) — plug straight into `debrid.Provider` later.
- **Persistent Turso/SQLite cache or opaque server-side config IDs** — only revisit if multi-replica deployment ever demands it.
- **`CONFIG_SECRET` key-rotation ring** — v1 uses a single `CONFIG_SECRET` (`ponytail:` ceiling: rotating invalidates old URLs).
- **Singleflight coalescing / Prometheus `/metrics`** — revisit only if real traffic justifies it.
- **Stream proxying through server IP** — TorBox already supports multi-IP use and direct CDN redirects; avoid unnecessary server bandwidth cost.
