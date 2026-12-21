# Security Design & Status

This document distinguishes **implemented** security primitives from **planned** HTTP/debrid wiring.

## Implementation Status

- **Implemented (Slice 1.1):** Log redaction helpers in [`internal/logging/redact.go`](../internal/logging/redact.go) (`RedactURL`, `RedactAuth`).
- **Implemented (Slice 1.2):** Stateless config tokens, AES-256-GCM encryption, domain-separated HMAC-SHA256 signing, constant-time password verification, and masked edit views in [`internal/security/`](../internal/security/).
- **Implemented (Slice 3.1):** Debrid cache isolation and TorBox API-key scrubbing in [`internal/debrid/cache.go`](../internal/debrid/cache.go) and [`internal/debrid/torbox/client.go`](../internal/debrid/torbox/client.go) (`requestdl?redirect=false`, redirect suppression, `scrub()`, non-wrapping `wrapNetErr`).
- **Planned (Slices 4.1, 4.2):** HTTP-layer `302` redirect handler for `/c/{token}/play/{episodeID}`, `ADDON_PASSWORD` HTTP route guards, `CONFIG_SECRET` startup warning, `no-store`/`no-referrer` headers, rate limiting, and redacted request logging middleware.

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
- `ConfigCodec.Encrypted()` reports whether AES-256-GCM mode is active (used for the planned startup warning when unset).
- v1 uses a single `CONFIG_SECRET` with no rotation ring; rotating it invalidates existing `v1e.` tokens.

---

## `ADDON_PASSWORD` & HMAC Signing (Implemented)

Source: [`internal/security/hmac.go`](../internal/security/hmac.go)

- Signing key derivation is domain-separated:
  `key = SHA256("onepace-debrid:url-sig:" + addonPassword)`
- MAC covers the payload part (`v1e.<body>` or `v1p.<body>`) using HMAC-SHA256, encoded with `base64.RawURLEncoding`, and verified with `hmac.Equal`.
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

- **TorBox `requestdl` isolation:** `RequestDownloadLink` sends `redirect=false`, disables HTTP redirect following (`http.ErrUseLastResponse` on a shallow-copied client), and validates the returned JSON CDN URL before returning it so the user's `?token=...` query parameter is never forwarded on redirects.
- **Error scrubbing & bounds:** `torbox.Client` enforces a `15s` request timeout and `16 MiB` response body cap. `scrub()` masks raw, query-escaped, and path-escaped API keys plus `logging.RedactAuth` patterns. `wrapNetErr` preserves only `context.Canceled`/`context.DeadlineExceeded` and formats other errors via `scrub()` without wrapping the underlying network error, preventing API keys from leaking through `url.Error` or error chains.
- **Global cache isolation:** `debrid.Cache` is keyed solely by lowercase trimmed `infoHash` (never by API key), with default `5m` cached / `1m` uncached TTLs and a `4096`-entry cap using expired-then-oldest eviction.

---

## Planned Security Controls (Not Yet Implemented)

- **HTTP-layer `302` redirect handler (Slice 4.1):** Mount `/c/{token}/play/{episodeID}` to call `torbox.Client.RequestDownloadLink` (`redirect=false` already implemented in Slice 3.1) and respond `302` to the signed CDN URL with `Cache-Control: no-store` so user TorBox API keys never leak into player `Location` headers or logs.
- **HTTP `ADDON_PASSWORD` guards (Slices 4.1 / 4.2):**
  - Return `403` on bare `/stream/...` and `/catalog/...` routes and on unsigned/tampered `/c/{token}/...` requests.
  - Return `behaviorHints.configurationRequired: true` on bare `GET /manifest.json`.
  - Return `401` on `POST /api/configure/generate` when password is missing or invalid.
- **Startup warning (Slice 4.1):** Log a loud warning when `CONFIG_SECRET` is unset (`!codec.Encrypted()`).
- **Response headers & throttling (Slices 4.1 / 4.2):** `Cache-Control: no-store` and `Referrer-Policy: no-referrer` on configure routes, per-IP rate limiting on `/api/configure/*` and `/c/*/play/*`, and redacted `slog` request logging middleware.
