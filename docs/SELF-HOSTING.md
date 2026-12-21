# Self-Hosting

Run your own copy of One Pace Debrid using the pre-built multi-arch Docker image or Docker Compose.

## Prerequisites

A fresh clone only includes `catalog/series/seriesCatalog.json`. Before `onepace serve` starts, generate `data/index.json` and `meta/series/onepace.json` once using `onepace scrape` (requires `GOOGLE_API_KEY`; see [DATA-PIPELINE.md](./DATA-PIPELINE.md)) or reuse artifacts from the hourly [`.github/workflows/scrape.yml`](../.github/workflows/scrape.yml) workflow, then mount them read-only into the container.

## Environment Setup

Generate a 32-byte key for `v1e.` AES-256-GCM config tokens:

```sh
openssl rand -base64 32
```

Create a `.env` file:

```env
CONFIG_SECRET=<paste-32-byte-base64-key>
# Optional: gate /configure generation and HMAC-SHA256-sign all /c/{token}/* URLs
ADDON_PASSWORD=
# Optional: canonical HTTPS origin behind a reverse proxy
PUBLIC_URL=https://onepace.example.com
```

See [`.env.example`](../.env.example) and [OPERATIONS.md](./OPERATIONS.md) for all available settings.

## Option A — Pre-built GHCR Image

Multi-arch images are published for `linux/amd64` and `linux/arm64`:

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

## Option B — Docker Compose from Source

```sh
cp .env.example .env
# Edit .env with CONFIG_SECRET and populate/uncomment data/, meta/, catalog/, static/ mounts
docker compose up -d --build
curl -fsS http://127.0.0.1:8080/healthz
```

`docker-compose.yaml` binds port `8080`, runs as non-root UID `10001`, and includes commented `:ro` bind mounts for zero-rebuild catalog reloads.

## Releases & Versioning

The release version lives in [`VERSION`](../VERSION) (currently `v0.1.0`). Bumping `VERSION` on `main` triggers [`.github/workflows/release-version.yml`](../.github/workflows/release-version.yml), which:

1. Validates `VERSION` and matches it against `HEAD:VERSION`.
2. Builds and pushes the multi-arch image `ghcr.io/vasujain275/onepace-debrid:<version>` (`linux/amd64`, `linux/arm64`).
3. Creates an annotated git tag `<version>` and publishes a GitHub Release.
4. Promotes `ghcr.io/vasujain275/onepace-debrid:latest` automatically for stable `vX.Y.Z` releases matching `main`.

## Further Reading

- [OPERATIONS.md](./OPERATIONS.md) — full env var reference, `SIGHUP` and `POST /admin/reload` reloads, health checks, and reverse-proxy HTTPS checklist
- [DATA-PIPELINE.md](./DATA-PIPELINE.md) — running `onepace scrape` and maintaining episode metadata
- [SECURITY.md](./SECURITY.md) — token encryption, `ADDON_PASSWORD`, and secret redaction
