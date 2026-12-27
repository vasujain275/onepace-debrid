# Security Design & Status

This document records all **implemented** security controls in `onepace-debrid`, covering stateless `v2` (and backward-compatible `v1`) tokens, multi-debrid key isolation, strict Configure UI CSP, rate limiting, and filesystem/HTTP hardening.

## Control Summary

- **Log Redaction ([`internal/logging/redact.go`](../internal/logging/redact.go)):** `RedactURL` strips query strings/fragments and masks `/c/<token>` to `/c/[REDACTED]`; `RedactAuth` masks `Bearer <value>` and `token=<value>`.
- **Stateless Config Tokens ([`internal/security/`](../internal/security/)):** AES-256-GCM encryption (`v2e.` / `v1e.`), domain-separated HMAC-SHA256 signing (`ADDON_PASSWORD`), constant-time password verification, downgrade rejection, and masked edit views (`DecodeForEdit`).
- **Multi-Debrid Cache & Error Isolation ([`internal/debrid/`](../internal/debrid/)):** Provider-namespaced `infoHash` TTL `Cache` (`<provider>:<infoHash>` — never keyed by user API key), `ScrubSecret` across all 5 provider clients (`TorBox`, `Real-Debrid`, `AllDebrid`, `Premiumize`, `Debrid-Link`), `15s` request timeouts, `16 MiB` response caps, redirect suppression on `requestdl`, and `singleflight` coalescing scoped per `(userKeyHash, infoHash, provider)`.
- **Addon Endpoint Hardening ([`internal/addon/`](../internal/addon/)):** `validateDownloadURL` rejects empty/malformed/non-HTTP(S)/hostless/`/requestdl` URLs, `ADDON_PASSWORD` guards on unprefixed routes and `/c/{token}/*`, constant-time Bearer auth on `POST /admin/reload`, `NoStoreNoReferrer` on `/play`, `/static/*` traversal + `filepath.EvalSymlinks` confinement guard, allowlisted `/assets/{name}` status MP4s, and `/healthz` `503` when unloaded.
- **Configure UI Hardening ([`internal/configure/`](../internal/configure/), [`internal/middleware/`](../internal/middleware/)):** Strict `Content-Security-Policy`, `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY` (`middleware.SecurityHeaders`), zero inline `<script>` or `style=` attributes (JS externalized to `/ui/app.js`; HTMX `allowEval: false` and `includeIndicatorStyles: false`), `NoStoreNoReferrer`, `16 KiB` body cap, saved-key server-side verification without echoing raw keys, and bounded per-IP `RateLimiter` (`maxBuckets = 10000`) with HTMX `429` HTML banner responses.

---

## Stateless Config Tokens

Source: [`internal/security/config_token.go`](../internal/security/config_token.go)

`UserConfig` carries per-user settings inside `/c/{token}/...` URLs with zero server-side secret storage:

| Field | JSON Key | Type | Default / Rule |
|---|---|---|---|
| `Version` | `v` | `int` | Encoded as `2` (`v1` tokens accepted and migrated in memory on `Decode`) |
| `Providers` | `ps` | `[]ProviderConfig` | Ordered list (`{p, k}`), up to `5` unique supported providers, key max length `256` |
| `TorBoxKey` | `tb` | `string` | Legacy `v1` field (`omitempty`), migrated into `Providers` on `Decode`/`Validate` |
| `AllowUncached` | `u` | `bool` | `true` |
| `P2PFallback` | `p2p` | `bool` | `true` (forced `true` when `len(Providers) == 0`) |
| `Seed` | `s` | `SeedMode` | `1` (`SeedAuto`), must be `1` (`SeedAuto`), `2` (`SeedYes`), or `3` (`SeedNo`) |
| `PixeldrainMode` | `pd` | `string` | `"always"` (default when empty), `"fallback"`, or `"off"` |

### Wire Format

All encoded binary segments and signatures use unpadded URL-safe base64 (`base64.RawURLEncoding`).

- **With `CONFIG_SECRET` set (encrypted):**
  `v2e.<base64url(nonce12 || aes256gcm(json))>` (also decodes legacy `v1e.<...>`)
  Each `Encode` generates a fresh 12-byte random nonce via `crypto/rand`.
- **Without `CONFIG_SECRET` set (dev plaintext):**
  `v2p.<base64url(json)>` (also decodes legacy `v1p.<...>`)
- **With `ADDON_PASSWORD` set (signed):**
  Appends `.<base64url(hmac)>` to the payload above (`v2e.<body>.<sig>` or `v2p.<body>.<sig>`).

### Downgrade & Format Protection

- When `ADDON_PASSWORD` is set, `Decode` requires exactly 3 dot-separated parts and a valid HMAC signature; missing, malformed, or tampered tokens return `ErrInvalidSignature`.
- When `ADDON_PASSWORD` is unset, `Decode` requires exactly 2 dot-separated parts; unexpected 3-part tokens return `ErrInvalidToken`.
- Encrypted codecs accept only `v2e` or `v1e` and reject plaintext `v2p`/`v1p` tokens with `ErrInvalidToken` (preventing downgrade).
- Plain codecs reject `v2e`/`v1e` with `ErrDecryptionFailed` and accept only `v2p`/`v1p`.
- Unmarshaled `cfg.Version` must match the wire prefix version (`1` for `v1*`, `2` for `v2*`).

---

## `CONFIG_SECRET`

Generate a 32-byte key with:

```sh
openssl rand -base64 32
```

- `ParseSecret(b64)` trims whitespace and decodes standard padded base64 (`base64.StdEncoding`) to exactly 32 bytes. Empty/whitespace-only input returns `nil, nil` (plaintext `v2p.` mode).
- `NewConfigCodec(secret, addonPassword)` accepts only 0- or 32-byte keys (defensively copies the key slice) and returns `ErrInvalidSecret` otherwise.
- `ConfigCodec.Encrypted()` reports whether AES-256-GCM mode is active (used for the startup `WARN` log in `cmd/onepace/api.go` when unset).

---

## `ADDON_PASSWORD` & HMAC Signing

Source: [`internal/security/hmac.go`](../internal/security/hmac.go)

- Signing key derivation is domain-separated:
  `key = SHA256("onepace-debrid:url-sig:" + addonPassword)`
- MAC covers the payload part (`v2e.<body>`, `v2p.<body>`, `v1e.<body>`, or `v1p.<body>`) using HMAC-SHA256, encoded with `base64.RawURLEncoding`, decoded strictly with `base64.RawURLEncoding.Strict().DecodeString` (rejecting non-canonical trailing padding bits), and verified with `hmac.Equal`.
- `ConfigCodec.VerifyPassword(candidate)` uses `subtle.ConstantTimeCompare`. It returns `true` when `ADDON_PASSWORD` is empty.
- The raw `ADDON_PASSWORD` is never embedded in tokens or URLs.

---

## Secret Isolation & Redaction

- **No server-side provider API keys:** Architectural invariant — there are no server-side provider key env vars. Each user supplies their own key(s) inside the stateless token or runs keyless (`Pixeldrain` / `P2P`).
- **Safe errors:** Sentinel errors in [`internal/security/errors.go`](../internal/security/errors.go) (`ErrInvalidSecret`, `ErrInvalidToken`, `ErrInvalidSignature`, `ErrInvalidConfig`, `ErrDecryptionFailed`) never include raw secrets, provider keys, passwords, or token strings.
- **Masked edit preview:** `ConfigCodec.DecodeForEdit(token)` returns `EditableConfig` with `MaskedProviders` (`tb_••••abcd` for `tb_`-prefixed keys longer than 7 chars, `••••abcd` for other keys longer than 4 chars, `••••` for shorter keys), never exposing full API keys or `ADDON_PASSWORD`.
- **Saved-key verify without secret echo:** In edit mode (`/c/{token}/configure`), clicking **Verify Key** with a blank key input and `keep_existing_<provider>` checked sends `existing_token` to `POST /api/configure/verify`, which decodes the token server-side via `Codec.Decode` and verifies the saved key against the provider without ever echoing the raw key in HTML, JSON, or logs.

---

## Debrid Client & Cache Isolation

Sources: [`internal/debrid/cache.go`](../internal/debrid/cache.go), [`internal/debrid/http.go`](../internal/debrid/http.go), [`internal/debrid/torbox/client.go`](../internal/debrid/torbox/client.go), and sibling provider packages.

- **TorBox `requestdl` isolation:** `RequestDownloadLink` sends `redirect=false`, disables HTTP redirect following (`http.ErrUseLastResponse`), and validates the returned CDN URL via `validateDownloadURL` in [`internal/addon/service.go`](../internal/addon/service.go) (requiring HTTP(S), non-empty host, and rejecting `/requestdl` bounce URLs). Because TorBox CDN URLs carry `?token=<USER_API_KEY>`, `/c/{token}/play/{episodeID}` responds with `Cache-Control: no-store` and `Referrer-Policy: no-referrer`, and logs/errors strictly scrub secrets.
- **Error scrubbing & bounds:** All provider HTTP clients enforce request timeouts (`15s`) and response body caps (`16 MiB`), scrub raw/query-escaped/path-escaped keys (`debrid.ScrubSecret`) plus `logging.RedactAuth` patterns, and avoid wrapping raw `url.Error` chains that might contain sensitive headers or query parameters.
- **Global cache isolation:** `debrid.Cache` is keyed by `<provider>:<lowercaseInfoHash>` (never by API key), with configurable cached/uncached TTLs (`5m` / `1m` defaults) and a `4096`-entry cap using expired-then-oldest eviction.

---

## HTTP Security Controls

- **Configure CSP & framing headers (`middleware.SecurityHeaders`):** Applied on `/ui/*`, `/configure`, `/c/{token}/configure`, `/api/configure/verify`, and `/api/configure/generate`:
  - `Content-Security-Policy: default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data: https:; connect-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'`
  - `X-Content-Type-Options: nosniff`
  - `X-Frame-Options: DENY`
- **No inline JS or inline CSS:** All Configure UI JavaScript lives in embedded `/ui/app.js` alongside vendored `htmx.min.js` v2.0.4 (configured with `"allowEval": false` and `"includeIndicatorStyles": false`) and `styles.css`. `templ` auto-escapes all interpolated HTML values.
- **Bounded rate limiting (`middleware.RateLimiter`):** Per-IP token bucket (`RATE_LIMIT_CONFIGURE_RPM=20`, `RATE_LIMIT_PLAY_RPM=60`) bounded at `maxBuckets = 10000` (evicts expired buckets first, then oldest `lastSeen` when full). Returns HTTP `429` with `Retry-After: 60` (styled HTML `.error-banner` when `HX-Request: true`, plain text otherwise).
- **Filesystem confinement on `/static/*`:** Normalizes paths with `filepath.Clean` + `filepath.Abs` and verifies `filepath.EvalSymlinks` stays strictly within the resolved `<DATA_DIR>/static` root (blocking directory listings, `..` traversal, and symlink escapes).
- **Allowlisted status assets (`/assets/{name}`):** Serves only the 7 embedded status MP4 files via an explicit map allowlist.
- **Container hardening:** Non-root multi-stage static Docker image (`CGO_ENABLED=0`, UID `10001`, no `ffmpeg` or `GOOGLE_API_KEY`).
