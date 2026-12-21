# Manual QA Checklist — Stremio & Nuvio

Real-device playback on **Stremio** (Desktop, Android, Web, iOS) and **Nuvio** has **not** been tested in automated verification. Run through these manual smoke checks against a deployed HTTPS instance before announcing a release.

## Automated Pre-Flight (Already Verified)

- [x] `internal/addon/e2e_test.go` — 7 `TestE2E*` functions (12 leaf cases) covering keyless P2P, TorBox cached/reuse, uncached→`caching.mp4`→completed, cached-only fallback, Extended Cut, `ADDON_PASSWORD`, `CONFIG_SECRET` (`v1e.`), concurrent `/play` + `/admin/reload` under `-race`, and combined route coexistence.
- [x] Live TorBox E2E (`allow_uncached=false`) — `VerifyKey` `200`, `RO_1` `[TB+]` + `[P2P]`, `WA_62` regular + extended cut (4 streams), `PEN_7` Kai, `/play/RO_1?variant=regular` → `302` (`nexus-290.weur.tb-cdn.st`, `no-store`/`no-referrer`) → `206 Partial Content` (16 bytes, `Accept-Ranges: bytes`), zero keys/tokens in server logs.
- [x] Live scrape parity (with `GOOGLE_API_KEY`, `SUBTITLES_DIR=/nonexistent`) — 474 episodes (472 One Pace + 2 Kai), 472/472 RSS-enriched, 12 Extended Cuts, 21/21 Arabasta titles/overviews, 8/8 `WA_5..12`.
- [x] Docker runtime — `17 MB` image, non-root UID `10001`, `6.852 MiB` idle RSS.
- [x] Configure UI browser QA — desktop (`1280×800`) and mobile (`375×812`), 0 console errors, 0 failed requests, 0 overflow.

---

## Pre-Test Setup

- [ ] Deploy over HTTPS with `CONFIG_SECRET` set (verify startup logs do **not** warn about plaintext `v1p.` mode).
- [ ] Confirm `GET /healthz` returns `200` with `"status":"ok"` and expected episode count (`474`).
- [ ] Optional: run one scrape with `one-pace/one-pace-public-subtitles` checked out and `ffmpeg` installed if testing `.srt` subtitle tracks.

---

## Configure UI (`/configure`)

- [ ] Page renders cleanly on desktop and mobile with all 5 crew medallions, Thousand Sunny crest, and Wanted-poster install card.
- [ ] Live **Verify Key** succeeds with a valid TorBox key and shows a clear error (without echoing the key) for an invalid key.
- [ ] Generated install URL starts with `/c/v1e.` when `CONFIG_SECRET` is set (and has a 3rd `.sig` segment when `ADDON_PASSWORD` is set).
- [ ] Opening `/c/{token}/configure` shows a masked key indicator (`tb_••••` / `••••`) and never pre-fills the raw TorBox key or `ADDON_PASSWORD`.
- [ ] When `ADDON_PASSWORD` is set, submitting `/api/configure/generate` with a wrong or empty password returns `401`.

---

## Stremio — Manual Playback Checks

Repeat on each target platform:

### Stremio Desktop
- [ ] 1-click `stremio://` install registers **One Pace** (`dev.vasujain.onepace-debrid`) without colliding with `sh.arl.onepace-stremio`.
- [ ] Catalog loads, search works, and One Pace series meta shows arcs/seasons cleanly (including Arabasta titles and `WA_5..12`).
- [ ] Cached TorBox episode (e.g. `RO_1`): `[TB+]` stream plays immediately, seeking works (HTTP Range / `206`).
- [ ] Extended Cut episode (e.g. `WA_62`): both `regular` and `extended` streams appear and play the intended cut.
- [ ] One Piece Kai episode (e.g. `PEN_7`): appears at the end of the matching arc season and plays.
- [ ] Uncached TorBox episode (`allow_uncached=true`): first play shows `caching.mp4` status clip cleanly; after completion on TorBox, re-playing starts the episode.
- [ ] Uncached TorBox episode (`allow_uncached=false`): TorBox uncached stream is omitted; P2P fallback appears if enabled.
- [ ] Keyless P2P install (when `ADDON_PASSWORD` is unset): bare `/manifest.json` installs and P2P streams resolve.
- [ ] External subtitles (`.srt`) load if `static/*.srt` were generated with `SUBTITLES_DIR`.

### Stremio Android (Phone / TV)
- [ ] Install via `stremio://` or HTTPS manifest URL succeeds.
- [ ] `[TB+]` stream plays and seeks smoothly in default player (and external player if used).
- [ ] `caching.mp4` renders without player crash when an uncached torrent is queued.
- [ ] Extended Cut and Kai episodes are selectable and playable.

### Stremio Web
- [ ] Addon installs over HTTPS (CORS headers allow browser requests).
- [ ] Catalog, meta, and stream lists load without CORS or mixed-content errors.
- [ ] Playback works in target browser / external player bridge.

### Stremio iOS
- [ ] Manifest installs cleanly over HTTPS.
- [ ] `[TB+]` playback and seeking work in configured player (e.g. Outplayer / Infuse / VLC).
- [ ] Confirm redirect `Location` headers handle `no-referrer` / `no-store` without issues.

---

## Nuvio — Manual Playback Checks

- [ ] Confirm TorBox is **not** also configured in Nuvio's native debrid settings (avoid double-configuration).
- [ ] Paste the generated `https://.../c/{token}/manifest.json` URL into Nuvio and install.
- [ ] Catalog, series meta, and arc/season listing match Stremio.
- [ ] `[TB+]` episode (e.g. `RO_1`) plays and seeks cleanly.
- [ ] Extended Cut episode (e.g. `WA_62`) shows both `regular` and `extended` options.
- [ ] Kai episode (e.g. `PEN_7`) plays cleanly.
- [ ] Uncached flow (`allow_uncached=true`) displays `caching.mp4` while downloading and transitions to the episode once cached.
- [ ] Keyless P2P mode (if enabled) works without Nuvio errors.

---

## Post-Test Security & Log Check

- [ ] Inspect server logs after playback tests: confirm `0` raw TorBox API keys, `0` raw config tokens, and `/c/[REDACTED]` in request logs.
- [ ] Verify `/c/{token}/play/{episodeID}` returns `302` with `Cache-Control: no-store` and `Referrer-Policy: no-referrer`.
- [ ] Confirm `POST /admin/reload` rejects missing/invalid Bearer tokens (`401`) or returns `404` when `ADMIN_RELOAD_TOKEN` is unset.
