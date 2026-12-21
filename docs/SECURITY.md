# Security Design & Status

This document records all **implemented** v1.0 security controls (Slices 1.1–5.2), including live TorBox CDN findings.

## Implementation Status

- **Implemented (Slice 1.1):** Log redaction helpers in [`internal/logging/redact.go`](../internal/logging/redact.go) (`RedactURL`, `RedactAuth`).
- **Implemented (Slice 1.2):** Stateless config tokens, AES-256-GCM encryption, domain-separated HMAC-SHA256 signing, constant-time password verification, and masked edit views in [`internal/security/`](../internal/security/).
- **Implemented (Slice 3.1):** Debrid cache isolation and TorBox API-key scrubbing in [`internal/debrid/cache.go`](../internal/debrid/cache.go) and [`internal/debrid/torbox/client.go`](../internal/debrid/torbox/client.go) (`requestdl?redirect=false`, redirect suppression, `scrub()`, non-wrapping `wrapNetErr`).
- **Implemented (Slice 4.1):** HTTP-layer controls in [`internal/middleware/`](../internal/middleware/), [`internal/addon/handler.go`](../internal/addon/handler.go), [`internal/addon/service.go`](../internal/addon/service.go), and [`cmd/onepace/api.go`](../cmd/onepace/api.go): `302` redirect handler for `/c/{token}/play/{episodeID}` where `validateDownloadURL` rejects empty/malformed/non-HTTP(S)/hostless/`/requestdl` URLs while permitting TorBox CDN `?token=` (confirmed live: `206` with vs `400` without; redacted from logs/errors), `ADDON_PASSWORD` guards on addon routes, constant-time Bearer auth on `POST /admin/reload`, `CONFIG_SECRET` startup warning, `NoStoreNoReferrer`, per-IP `/play` rate limiting, `ClientIP` proxy trust gate, `/static/*` traversal protection, and redacted request logging.
- **Implemented (Slice 4.2):** Configure UI controls in [`internal/configure/`](../internal/configure/) and [`cmd/onepace/api.go`](../cmd/onepace/api.go): `ADDON_PASSWORD` HTTP `401` enforcement on `POST /api/configure/generate`, `NoStoreNoReferrer` on `/configure`, `/c/{token}/configure`, and `/api/configure/*`, per-IP `RATE_LIMIT_CONFIGURE_RPM` limiting (default `20`), `16 KiB` body cap, `DecodeForEdit(token)` masked edit preview, `scrubSecret` on verify errors, `/ui/*` path traversal protection, `templ` auto-escaping, and zero external JS/CSS/font CDNs.
- **Implemented (Slice 5.1):** Non-root static Docker image (`golang:1.26-alpine` → `alpine:3.21`, `CGO_ENABLED=0`, UID `10001`, `17 MB`, no `ffmpeg`/`GOOGLE_API_KEY`), `.dockerignore`, and minimal-permission GitHub Actions workflows.
- **Implemented (Slice 5.2):** Compiled-router E2E security & acceptance suite in [`internal/addon/e2e_test.go`](../internal/addon/e2e_test.go) (7 `TestE2E*` functions (12 leaf cases)), strict base64 signature decoding (`base64.RawURLEncoding.Strict().DecodeString`), and live-verified `validateDownloadURL` semantics.

---

## Stateless Config Tokens (Implemented)

Source: [`internal/security/config_token.go`](../internal/security/config_token.go)

`UserConfig` carries per-user settings inside `/c/{token}/...` URLs with zero server-side secret storage:

| Field | JSON Key | Type | Default / Rule |
|---|---|---|---|
| `Version` | `v` | `int` | Must be `1` |
| `TorBoxKey` | `tb` | `string` | Trimmed, optional (`omitempty`), max length `256` |
| `AllowUncached` | `u` | `bool` | `true` |
| `P2PFallback` | `p2p` | `bool` | `true` (forced `true` when `TorBoxKey == ""`) |
| `Seed` | `s` | `SeedMode` | `1` (`SeedAuto`), must be `1` (`SeedAuto`), `2` (`SeedYes`), or `3` (`SeedNo`) |

### Wire Format

All encoded binary segments and signatures use unpadded URL-safe base64 (`base64.RawURLEncoding`).

- **With `CONFIG_SECRET` set (encrypted):**
  `v1e.<base64url(nonce12 || aes256gcm(json))>`
  Each `Encode` generates a fresh 12-byte random nonce via `crypto/rand`.
- **Without `CONFIG_SECRET` set (dev plaintext):**
  `v1p.<base64url(json)>`
- **With `ADDON_PASSWORD` set (signed):**
  Appends `.<base64url(hmac)>` to the payload above (`v1e.<body>.<sig>` or `v1p.<body>.<sig>`).

### Downgrade & Format Protection

- When `ADDON_PASSWORD` is set, `Decode` requires exactly 3 dot-separated parts and a valid HMAC signature; missing, malformed, or tampered tokens return `ErrInvalidSignature`.
- When `ADDON_PASSWORD` is unset, `Decode` requires exactly 2 dot-separated parts; unexpected 3-part tokens return `ErrInvalidToken`.
- Encrypted codecs reject any prefix other than `v1e` (including `v1p.`) with `ErrInvalidToken`.
- Plain codecs reject `v1e.` with `ErrDecryptionFailed` and any other prefix besides `v1p` with `ErrInvalidToken`.

---

## `CONFIG_SECRET` (Implemented)

Generate a 32-byte key with:

```sh
openssl rand -base64 32
```

- `ParseSecret(b64)` trims whitespace and decodes standard padded base64 (`base64.StdEncoding`) to exactly 32 bytes. Empty/whitespace-only input returns `nil, nil` (plaintext `v1p.` mode).
- `NewConfigCodec(secret, addonPassword)` accepts only 0- or 32-byte keys (defensively copies the key slice) and returns `ErrInvalidSecret` otherwise.
- `ConfigCodec.Encrypted()` reports whether AES-256-GCM mode is active (used for the startup `WARN` log in `cmd/onepace/api.go` when unset).
- v1 uses a single `CONFIG_SECRET` with no rotation ring; rotating it invalidates existing `v1e.` tokens.

---

## `ADDON_PASSWORD` & HMAC Signing (Implemented)

Source: [`internal/security/hmac.go`](../internal/security/hmac.go)

- Signing key derivation is domain-separated:
  `key = SHA256("onepace-debrid:url-sig:" + addonPassword)`
- MAC covers the payload part (`v1e.<body>` or `v1p.<body>`) using HMAC-SHA256, encoded with `base64.RawURLEncoding`, decoded strictly with `base64.RawURLEncoding.Strict().DecodeString` (rejecting non-canonical trailing padding bits), and verified with `hmac.Equal`.
- `ConfigCodec.VerifyPassword(candidate)` uses `subtle.ConstantTimeCompare`. It returns `true` when `ADDON_PASSWORD` is empty.
- The raw `ADDON_PASSWORD` is never embedded in tokens or URLs.

---

## Secret Isolation & Redaction (Implemented)

- **No server-side TorBox key:** Architectural invariant — there is no `TORBOX_API_KEY` env var fallback. Each user supplies their own key or runs keyless P2P.
- **Safe errors:** Sentinel errors in [`internal/security/errors.go`](../internal/security/errors.go) (`ErrInvalidSecret`, `ErrInvalidToken`, `ErrInvalidSignature`, `ErrInvalidConfig`, `ErrDecryptionFailed`) never include raw secrets, TorBox keys, passwords, or token strings.
- **Masked edit preview:** `ConfigCodec.DecodeForEdit(token)` returns `EditableConfig` with `HasTorBoxKey` and `MaskedKey` (`tb_••••abcd` for `tb_`-prefixed keys longer than 7 chars, `••••abcd` for other keys longer than 4 chars, `••••` for shorter keys, or `""` when keyless), never exposing the full TorBox key or addon password.
- **Log redaction:** [`internal/logging/redact.go`](../internal/logging/redact.go) provides `RedactURL` (strips query strings/fragments, masks `/c/<token>` to `/c/[REDACTED]`) and `RedactAuth` (masks `Bearer <value>` and `token=<value>`).

---

## Debrid Client & Cache Isolation (Implemented)

Sources: [`internal/debrid/cache.go`](../internal/debrid/cache.go), [`internal/debrid/torbox/client.go`](../internal/debrid/torbox/client.go)

- **TorBox `requestdl` isolation & live CDN finding:** `RequestDownloadLink` sends `redirect=false`, disables HTTP redirect following (`http.ErrUseLastResponse` on a shallow-copied client), and parses the JSON CDN URL so `onepace` never follows redirects with the user's API key on the API endpoint. Live testing against TorBox revealed that `requestdl?redirect=false` returns `https://nexus-*.tb-cdn.{pw,st}/...?token=<USER_API_KEY>`, which **requires** `?token=` to stream (verified `206 Partial Content` with `?token=` vs `400` without it). Accordingly, `validateDownloadURL` in [`internal/addon/service.go`](../internal/addon/service.go) permits non-`/requestdl` HTTP(S) CDN URLs (while rejecting empty, invalid-scheme, hostless, or `/requestdl` bounce URLs). Because the CDN `Location` header necessarily carries TorBox's `?token=`, `/c/{token}/play/{episodeID}` sends `Cache-Control: no-store` and `Referrer-Policy: no-referrer`, and server logs, error paths, and config tokens strictly redact secrets.
- **Error scrubbing & bounds:** `torbox.Client` enforces a `15s` request timeout and `16 MiB` response body cap. `scrub()` masks raw, query-escaped, and path-escaped API keys plus `logging.RedactAuth` patterns. `wrapNetErr` preserves only `context.Canceled`/`context.DeadlineExceeded` and formats other errors via `scrub()` without wrapping the underlying network error, preventing API keys from leaking through `url.Error` or error chains.
- **Global cache isolation:** `debrid.Cache` is keyed solely by lowercase trimmed `infoHash` (never by API key), with default `5m` cached / `1m` uncached TTLs and a `4096`-entry cap using expired-then-oldest eviction.

---

## Implemented HTTP Security Controls (Slice 4.1)

Sources: [`internal/middleware/`](../internal/middleware/), [`internal/addon/`](../internal/addon/), [`cmd/onepace/api.go`](../cmd/onepace/api.go)

- **Redirect isolation & URL check on `/c/{token}/play/{episodeID}`:** Calls `RequestDownloadLink` (`redirect=false`), validates the target with `validateDownloadURL` (requires HTTP(S) with non-empty host and refuses any path containing `/requestdl` — returns `502` otherwise), and responds `302` with `Cache-Control: no-store` and `Referrer-Policy: no-referrer`. Query `?token=` is permitted on TorBox's own CDN URL (see live finding above: `206` with `?token=` vs `400` without it); upstream error messages logged by `service.go` and `handler.go` are passed through `scrubSecret`.
- **Addon `ADDON_PASSWORD` guards:**
  - Rejects invalid or unsigned `/c/{token}/...` requests with `403`.
  - Returns `403` on unprefixed `/catalog/...`, `/meta/...`, and `/stream/...` routes when `ADDON_PASSWORD` is set.
  - Returns `behaviorHints.configurationRequired: true` on bare `GET /manifest.json` when `ADDON_PASSWORD` is set.
- **Admin reload auth:** `POST /admin/reload` returns `404` when `ADMIN_RELOAD_TOKEN` is unset and checks `Authorization: Bearer <token>` with `subtle.ConstantTimeCompare` (`401` on mismatch).
- **Startup warning:** `NewApplication` logs a loud `WARN` when `CONFIG_SECRET` is unset (`v1p.` dev fallback).
- **Log redaction:** `middleware.RequestLogger` passes `r.URL.RequestURI()` through `logging.RedactURL` and never logs raw tokens, query strings, or `Authorization` headers.
- **Headers & throttling:** `middleware.NoStoreNoReferrer` sets `Cache-Control: no-store` and `Referrer-Policy: no-referrer` on `/c/{token}/play/{episodeID}`. `middleware.RateLimiter` enforces a per-IP token bucket (`RATE_LIMIT_PLAY_RPM`, code default `60`, returning `429` with `Retry-After: 60`) with idle bucket cleanup and `Stop()` on shutdown. `middleware.ClientIP` honors `X-Forwarded-For` / `X-Real-IP` when `TRUST_PROXY=true` (code default `true`).
- **Static path confinement:** `/static/*` normalizes paths with `filepath.Clean` + `filepath.Abs` and verifies the target resides strictly under `<DATA_DIR>/static/`, blocking traversal and directory listings.

## Implemented Configure UI Controls (Slice 4.2)

Sources: [`internal/configure/`](../internal/configure/), [`cmd/onepace/api.go`](../cmd/onepace/api.go)

- **Server-side password gate:** `POST /api/configure/generate` returns `401` when `ADDON_PASSWORD` is set and the submitted password is missing or invalid (`ConfigCodec.VerifyPassword`).
- **Headers & throttling:** `middleware.NoStoreNoReferrer` covers `/configure`, `/c/{token}/configure`, and `/api/configure/*`. `ConfigureLimiter` enforces `RATE_LIMIT_CONFIGURE_RPM` (default `20`, returning `429 Retry-After: 60`) on `/api/configure/verify` and `/api/configure/generate`, with `Stop()` on shutdown.
- **Input bounds & secret scrubbing:** Both configure POST endpoints wrap `r.Body` in `http.MaxBytesReader` (`16 KiB`), and verification error text passes through `scrubSecret`.
- **Masked edit preview:** `/c/{token}/configure` calls `DecodeForEdit(token)` so raw TorBox keys and `ADDON_PASSWORD` are never pre-filled or leaked; keeping an existing key requires the original valid token to be re-decoded server-side.
- **Asset & XSS isolation:** `/ui/*` validates paths strictly against embedded `StaticFS` (`static/`), rejecting traversal and directory listings. `templ` auto-escapes all interpolated values; vendored `htmx.min.js` v2.0.4 and `styles.css` ship with zero external JS/CSS/font CDNs.

## Verification & Release Status (v1.0)

- **Automated E2E suite ([`internal/addon/e2e_test.go`](../internal/addon/e2e_test.go)):** 7 `TestE2E*` functions (12 leaf cases) pass under `-race`, covering keyless mode, cached/reuse playback, uncached→`caching.mp4`→completed, cached-only fallback, Extended Cut, `ADDON_PASSWORD`, `CONFIG_SECRET` (`v1e.`), concurrent `/play` + `/admin/reload`, and route coexistence.
- **Live TorBox verification (`allow_uncached=false`):** Verified `VerifyKey` `200`, `v1e.` encrypted token, `/play/RO_1?variant=regular` → `302` (`nexus-290.weur.tb-cdn.st`, `no-store`/`no-referrer`, non-`/requestdl`) → `206 Partial Content` (16 real bytes, `Accept-Ranges: bytes`), with `0` keys, `0` raw tokens, and `/c/[REDACTED]` in server logs.
- **Known limitation:** TorBox's CDN requires `?token=<USER_API_KEY>` in the `302` `Location` header; always terminate behind HTTPS and do not share resolved playback URLs. Real-device Stremio/Nuvio playback remains tracked in [QA-CHECKLIST.md](./QA-CHECKLIST.md).
