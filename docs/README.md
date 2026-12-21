# `onepace-debrid` Documentation

## Current Status

**v1.0 complete (Slices 1.1–5.2)** — All 11 planned slices are implemented and verified: single Go `1.26.0` binary (`onepace` with `serve`, `scrape`, `version`), `chi/v5`, `templ v0.3.1118`, vendored `htmx v2.0.4`, zero database, zero Node/npm build, stateless `internal/security` config tokens (`v1e.` AES-256-GCM + domain-separated HMAC-SHA256 with strict base64 decoding), full `internal/scraper` pipeline (live parity: 474 episodes — 472 One Pace + 2 Kai, 472/472 RSS-enriched, 12 Extended Cuts, 21/21 Arabasta titles/overviews, 8/8 `WA_5..12`, 3 upstream CRC mismatch warnings: `SK_14`, `PEN_5`, `PH_13`), `internal/debrid` + TorBox REST v1 client, lock-free `atomic.Pointer` catalog `Store`, embedded `caching.mp4`, `internal/middleware`, Stremio/Nuvio addon endpoints (`internal/addon`), One Piece Grand Line configure UI (`internal/configure`, 5 crew medallions, desktop watermarks, Thousand Sunny crest, Wanted-poster `InstallCard`), `17 MB` non-root Docker image (`6.852 MiB` idle RSS), CI/hourly scrape workflows, compiled-router E2E suite (`internal/addon/e2e_test.go`, 7 `TestE2E*` functions (12 leaf cases)), live TorBox E2E verification, browser visual QA (desktop `1280×800` & mobile `375×812`), and final documentation.

Real-device Stremio (Desktop/Android/Web/iOS) and Nuvio playback remain manual checks in [QA-CHECKLIST.md](./QA-CHECKLIST.md).

## Index

- [../README.md](../README.md) — User-facing overview, credits, hosted instance install, screenshots, and doc links.
- [SELF-HOSTING.md](./SELF-HOSTING.md) — Docker/GHCR self-hosting, Docker Compose, catalog mounts, and `VERSION`-based releases.
- [PLAN.md](./PLAN.md) — Master implementation plan, shared contracts, orchestration protocol, and slice tracker (11/11 `[x]`).
- [ARCHITECTURE.md](./ARCHITECTURE.md) — Locked-in architectural decisions, request lifecycle, route table, and component status.
- [SECURITY.md](./SECURITY.md) — Token wire format, `CONFIG_SECRET`, `ADDON_PASSWORD` (strict base64 HMAC), TorBox CDN `?token=` live finding, redaction, and HTTP/container controls.
- [DATA-PIPELINE.md](./DATA-PIPELINE.md) — End-to-end scraper pipeline, live-upstream fixes, invariants, failure modes, and Live Parity v3 status.
- [OPERATIONS.md](./OPERATIONS.md) — `serve` & `scrape` environment variables, startup warnings, `SIGHUP` / `POST /admin/reload`, `task templ`, health check, Docker/Compose, GitHub Actions, and reverse-proxy HTTPS checklist.
- [CODEMAP.md](./CODEMAP.md) — Package and file map.
- [QA-CHECKLIST.md](./QA-CHECKLIST.md) — Manual Stremio (Desktop/Android/Web/iOS) and Nuvio smoke checks.
