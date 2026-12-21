<div align="center">
  <img src="docs/assets/logos/one-pace-logo.svg" alt="One Pace" height="84" />
  <br /><br />
  <p align="center">
    <img src="docs/assets/logos/stremio-logo.svg" alt="Stremio" height="40" />
    &nbsp;&nbsp;&nbsp;×&nbsp;&nbsp;&nbsp;
    <img src="docs/assets/logos/nuvio-logo.png" alt="Nuvio" height="40" />
    <br />
    <sub>Stremio &nbsp;&middot;&nbsp; Nuvio</sub>
  </p>

  # One Pace Debrid

  **A fast, stateless, single-binary Go addon for One Pace & One Piece Kai — powered by TorBox or keyless P2P on Stremio and Nuvio.**

  <p align="center">
    <a href="#free-hosted-instance">Hosted Instance</a> &middot;
    <a href="#screenshots">Screenshots</a> &middot;
    <a href="#self-hosting-with-docker">Self-Hosting</a> &middot;
    <a href="#lineage-and-credits">Lineage</a> &middot;
    <a href="#security">Security</a> &middot;
    <a href="#documentation">Docs</a>
  </p>
</div>

---

## Free Hosted Instance

> **No server needed — try it free at [`https://onepace.vasujain.me`](https://onepace.vasujain.me).**
>
> Open **[`https://onepace.vasujain.me/configure`](https://onepace.vasujain.me/configure)**, optionally paste your **own TorBox API key**, and generate your personal install card.
>
> - **Zero accounts, zero database, nothing stored server-side.** Your preferences (and optional TorBox key) are encrypted inside your stateless `/c/{token}/...` addon URL.
> - **No shared quota.** Use your own TorBox subscription, or leave the key blank for **keyless P2P** playback.

### Install

- **Stremio:** Click **Install in Stremio** on the generated card (`stremio://...` 1-click install).
- **Nuvio:** Copy the generated `https://.../c/{token}/manifest.json` URL and add it as an addon in Nuvio.

> **Nuvio warning:** Do **not** also configure TorBox inside Nuvio's native debrid settings when using this addon's TorBox stream URLs. Double-configuring can interfere with playback URLs and resolution.

*(When `ADDON_PASSWORD` is unset, keyless P2P users can also install the bare `/manifest.json` directly.)*

---

## Screenshots

Captured from the live Grand Line configure UI across desktop (`1280×800`) and mobile (`375×812`) viewports.

### Desktop

<table>
  <tr>
    <td align="center"><a href="docs/assets/screenshots/configure-desktop.png"><img src="docs/assets/screenshots/configure-desktop.png" width="420" alt="One Pace Debrid configure page on desktop with Grand Line dark theme and Straw Hat crew medallions" /></a><br /><strong>Configure Page (Desktop)</strong><br /><sub>Grand Line dark theme, Straw Hat crew SVGs &amp; live key verify</sub></td>
    <td align="center"><a href="docs/assets/screenshots/install-card-desktop.png"><img src="docs/assets/screenshots/install-card-desktop.png" width="420" alt="Wanted poster install card on desktop with Stremio install button and copyable Nuvio manifest URL" /></a><br /><strong>Wanted Poster Install Card</strong><br /><sub>1-click Stremio link, copyable Nuvio URL &amp; security stamp</sub></td>
  </tr>
</table>

### Mobile

<table>
  <tr>
    <td align="center"><a href="docs/assets/screenshots/configure-mobile.png"><img src="docs/assets/screenshots/configure-mobile.png" width="210" alt="One Pace Debrid configure page on mobile at 375px viewport width" /></a><br /><strong>Configure (Mobile)</strong><br /><sub>Responsive 375px layout, single-row crew strip</sub></td>
    <td align="center"><a href="docs/assets/screenshots/install-card-mobile.png"><img src="docs/assets/screenshots/install-card-mobile.png" width="210" alt="Wanted poster install card on mobile with stacked controls" /></a><br /><strong>Install Card (Mobile)</strong><br /><sub>Stacked controls, brass corner rivets</sub></td>
  </tr>
</table>

<sub>Tap any screenshot to open the full-resolution capture. Browser QA verified desktop and mobile configure UI with zero console errors, failed requests, or horizontal overflow; real-device Stremio and Nuvio playback checks are tracked in <a href="docs/QA-CHECKLIST.md">docs/QA-CHECKLIST.md</a>.</sub>

---

## Why This Exists

- **All-Go single binary:** Go `1.26` (`chi/v5`, `templ`, vendored `htmx`) with zero database and zero Node/npm build. Produces a **`17 MB` Docker image** running at **`6.85 MiB` idle RSS** with 474 live episodes loaded (manifest ID `dev.vasujain.onepace-debrid`).
- **Canonical + enriched catalog:** Combines **Google Sheets (canonical)** with **One Pace RSS** (`onepace.net/en/releases/rss.xml`) enrichment — trackers, resolution, audio/subtitle tracks, dubtitles, manga chapters, **12 live Extended Cuts** as a second stream variant, arc-batch pack fallback, and `outdated` filtering — plus **One Piece Kai** gap-filler episodes and public **`.ass` → `.srt`** subtitles converted via hourly CI.
- **Lazy TorBox playback:** `/stream` checks cache status only (`[TB+]` cached, `[TB DL]` uncached when enabled) and never pollutes your TorBox account while browsing. `/play` reuses or queues the torrent on demand, redirects to an embedded `caching.mp4` status clip while uncached torrents cache, and supports an optional cached-only toggle.
- **Zero-downtime snapshots:** Serves immutable `data/`, `meta/`, `catalog/`, and `static/` artifacts behind `atomic.Pointer` with live `SIGHUP` and authenticated `POST /admin/reload` reloads.

---

## Self-Hosting with Docker

> **Catalog snapshot prerequisite:** A fresh clone only ships `catalog/series/seriesCatalog.json`. Before `onepace serve` starts, generate `data/index.json` and `meta/series/onepace.json` once via `onepace scrape` (requires `GOOGLE_API_KEY`; see [docs/DATA-PIPELINE.md](docs/DATA-PIPELINE.md)) or reuse artifacts from the hourly [`.github/workflows/scrape.yml`](.github/workflows/scrape.yml) workflow, then mount them read-only.

Generate a 32-byte key for `v1e.` AES-256-GCM config tokens and create `.env`:

```sh
openssl rand -base64 32
```

```env
CONFIG_SECRET=<paste-32-byte-base64-key>
# Optional: gate /configure generation & HMAC-SHA256-sign all /c/{token}/* URLs
ADDON_PASSWORD=
# Optional: canonical HTTPS origin behind a reverse proxy
PUBLIC_URL=https://onepace.example.com
```

### Option A — Pre-built multi-arch GHCR image (`linux/amd64`, `linux/arm64`)

```sh
docker run -d --name onepace-debrid --restart unless-stopped \
  -p 8080:8080 \
  --env-file .env \
  -v "$(pwd)/data:/app/data:ro" \
  -v "$(pwd)/meta:/app/meta:ro" \
  -v "$(pwd)/catalog:/app/catalog:ro" \
  -v "$(pwd)/static:/app/static:ro" \
  ghcr.io/vasujain275/onepace-debrid:latest

curl -fsS http://127.0.0.1:8080/healthz
```

### Option B — Docker Compose from source

```sh
cp .env.example .env
# Edit .env with CONFIG_SECRET and populate/uncomment data/, meta/, catalog/, static/ mounts
docker compose up -d --build
curl -fsS http://127.0.0.1:8080/healthz
```

`docker-compose.yaml` binds port `8080`, runs as non-root UID `10001`, and includes commented `:ro` bind mounts for zero-rebuild catalog reloads.

### Releases & Versioning

The release version lives in [`VERSION`](VERSION) (currently **`v0.1.0`**). Bumping `VERSION` on `main` triggers [`.github/workflows/release-version.yml`](.github/workflows/release-version.yml), which:

1. Validates `VERSION` and matches it against `HEAD:VERSION`.
2. Builds and pushes the multi-arch image `ghcr.io/vasujain275/onepace-debrid:<version>` (`linux/amd64`, `linux/arm64`).
3. Creates an annotated git tag `<version>` and publishes a GitHub Release.
4. Promotes `ghcr.io/vasujain275/onepace-debrid:latest` automatically for stable `vX.Y.Z` releases matching `main`.

---

## Security

- **No server-side `TORBOX_API_KEY` fallback:** Each user supplies their own key inside their `/c/{token}/...` config URL or uses keyless P2P.
- **Encrypted & signed tokens:** Setting `CONFIG_SECRET` encrypts tokens with AES-256-GCM (`v1e.` prefix; unencrypted `v1p.` dev fallback logs a loud startup warning). Optional `ADDON_PASSWORD` gates `/configure` generation and HMAC-SHA256-signs all `/c/{token}/*` routes using strict canonical base64url decoding.
- **Live TorBox CDN note:** TorBox's `requestdl?redirect=false` returns `https://nexus-*.tb-cdn.{pw,st}/...?token=<key>`, which TorBox CDN requires for playback (`206 Partial Content` with `?token=`, `400` without it). `validateDownloadURL` blocks `/requestdl` API bounces and non-HTTP(S)/hostless targets; `302` responses send `Cache-Control: no-store` and `Referrer-Policy: no-referrer`, and server logs, errors, and tokens always redact secrets.

See [docs/SECURITY.md](docs/SECURITY.md) for the full threat model and wire format.

---

## Lineage and Credits

This addon stands on the shoulders of years of community work:

- **Dec 2022 — `fedew04`** ([`fedew04/OnePaceStremio`](https://github.com/fedew04/OnePaceStremio)): Original Stremio addon for One Pace (no Kai).
- **Jul 2023 — `vasujain275`** ([`vasujain275/onepace-stremio-v2`](https://github.com/vasujain275/onepace-stremio-v2)): BeamUp-hosted rewrite using One Pace's real-time GraphQL API.
- **Aug 2023 — `roshank231`** ([`roshank231/optest`](https://github.com/roshank231/optest)): Fork adding One Piece Kai support to fill missing sections.
- **Oct 2023–Sep 2025 — `au2001` & `trulow`** (`au2001/onepace-stremio`): Automated updates, created the Matrix community ([`#onepace:garnier.dev`](https://matrix.to/#/#onepace:garnier.dev)), migrated to GraphQL, and restored updates via Google Sheets after site changes.
- **Apr 2026 — `vasujain275`** ([`vasujain275/onepace-stremio-debrid`](https://github.com/vasujain275/onepace-stremio-debrid)): TypeScript fork focused on TorBox and debrid playback.
- **Dec 2026 — `vasujain275`** (`onepace-debrid`): This all-Go single-binary rewrite with RSS enrichment, Extended Cuts, stateless encrypted/HMAC config URLs, and a One Piece `templ` + `htmx` configure UI.

**Community & Upstream Projects:** [One Pace](https://onepace.net) volunteer team ([about](https://onepace.net/about)) · One Piece Kai ([`u/Emigliore`](https://www.reddit.com/comments/mbsv0n/) & [updated batch](https://www.reddit.com/comments/17phccc/)) · [Stremio](https://www.stremio.com) · [Nuvio](https://nuvio.tv) · Matrix [`#onepace:garnier.dev`](https://matrix.to/#/#onepace:garnier.dev)

---

## Documentation

| Document | Summary |
|---|---|
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) | Architecture, request lifecycle, and route table |
| [docs/DATA-PIPELINE.md](docs/DATA-PIPELINE.md) | Scraper pipeline, RSS enrichment, subtitles, and parity notes |
| [docs/SECURITY.md](docs/SECURITY.md) | Token format, `CONFIG_SECRET`, `ADDON_PASSWORD`, redaction, and TorBox CDN findings |
| [docs/OPERATIONS.md](docs/OPERATIONS.md) | Env vars, Docker/Compose, GHCR releases, CI/CD, and zero-downtime reloads |
| [docs/CODEMAP.md](docs/CODEMAP.md) | Package, file, and workflow map |
| [docs/QA-CHECKLIST.md](docs/QA-CHECKLIST.md) | Manual Stremio and Nuvio real-device smoke checks |
| [docs/PLAN.md](docs/PLAN.md) | Implementation plan, contracts, and slice history |

<sub>Local development: `task templ` regenerates templates, `go test -race ./...` runs unit + compiled-router E2E tests, and `go run ./cmd/onepace serve` starts the server.</sub>
