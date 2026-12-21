# Self-Hosting

Run your own copy of One Pace Debrid using the pre-built multi-arch Docker image or Docker Compose.

## Environment Setup

Generate a 32-byte key for `v1e.` AES-256-GCM config tokens:

```sh
openssl rand -base64 32
```

Create a `.env` file pointing at the public Cloudflare Pages static data feed — **zero `GOOGLE_API_KEY`, zero `ffmpeg`, and zero manual scrape required**:

```env
CONFIG_SECRET=<paste-32-byte-base64-key>
REMOTE_DATA_URL=https://onepace-data.vasujain.me
# Optional: poll interval for version.json (default 6h, with jitter)
REMOTE_SYNC_INTERVAL=6h
# Optional: gate /configure generation and HMAC-SHA256-sign all /c/{token}/* URLs
ADDON_PASSWORD=
# Optional: canonical HTTPS origin behind a reverse proxy
PUBLIC_URL=https://onepace.example.com
```

On startup, `onepace serve` fetches `version.json` and SHA-256-verified catalog artifacts from `REMOTE_DATA_URL`, serves subtitles from that origin, and polls every `REMOTE_SYNC_INTERVAL` with `If-None-Match` (`ETag`) conditional requests. See [`.env.example`](../.env.example) and [OPERATIONS.md](./OPERATIONS.md) for all available settings.

## Option A — Pre-built GHCR Image

Multi-arch images are published for `linux/amd64` and `linux/arm64`:

```sh
docker run -d --name onepace-debrid --restart unless-stopped \
  -p 8080:8080 \
  --env-file .env \
  ghcr.io/vasujain275/onepace-debrid:latest

curl -fsS http://127.0.0.1:8080/healthz
```

## Option B — Docker Compose from Source

```sh
cp .env.example .env
# Edit .env with CONFIG_SECRET (REMOTE_DATA_URL defaults to https://onepace-data.vasujain.me)
docker compose up -d --build
curl -fsS http://127.0.0.1:8080/healthz
```

`docker-compose.yaml` binds port `8080` and runs as non-root UID `10001`.

## Local-Only / Air-Gapped Mode

To run without the remote feed, set `REMOTE_DATA_URL=""`, generate `data/index.json` and `meta/series/onepace.json` once via `onepace scrape` (requires `GOOGLE_API_KEY`; see [DATA-PIPELINE.md](./DATA-PIPELINE.md)), and mount `data/`, `meta/`, `catalog/`, and `static/` read-only into `/app/` (commented `:ro` mounts are included in `docker-compose.yaml`).

## Setting Up Your Own Scraper & Cloudflare Pages Feed

Most self-hosters can use the public `REMOTE_DATA_URL` feed above with zero extra tokens. If you fork this repo to run your own [`.github/workflows/scrape.yml`](../.github/workflows/scrape.yml) and Cloudflare Pages feed, add these repository secrets (**Settings → Secrets and variables → Actions**):

<details>
<summary>Step-by-step token & secret setup (Google Cloud + Cloudflare UI)</summary>

1. **`GOOGLE_API_KEY`** *(GitHub Actions secret — scraper only)*
   - In Google Cloud Console, enable **Google Sheets API**.
   - Go to **APIs & Services → Credentials → `+ Create Credentials` → `API key`**.
   - **Skip/cancel** any "Which API / User data / Application data" wizard — that only creates OAuth clients or service accounts, not API keys.
   - Open the new key and restrict it to **Google Sheets API**.

2. **`CLOUDFLARE_ACCOUNT_ID`** *(GitHub Actions secret)*
   - Cloudflare Dashboard → **Workers & Pages** → **Account Details** → copy **Account ID**.

3. **`CLOUDFLARE_API_TOKEN`** *(GitHub Actions secret — new Policies UI)*
   - Profile icon → **API Tokens** → **Create Token** → **Start from scratch → Start with an Account policy**.
   - Select your account, search **`Pages`** (under **Developer Platform**), and pick **`Cloudflare Pages → Edit`**.
   - Click **Continue to summary → Create Token** and copy the token.
   - *Troubleshooting:* only add a User policy **`User Details → Read`** if Wrangler fails with auth code `10000`.

4. **`CONFIG_SECRET`** *(optional server `.env` secret)*
   - Run `openssl rand -base64 32` to enable AES-256-GCM `v1e.` config tokens.

5. **`ADDON_PASSWORD`** *(optional server `.env` secret)*
   - Any passphrase; gates `/configure` generation and HMAC-SHA256-signs all `/c/{token}/*` URLs.

6. **`RELOAD_URL` + `ADMIN_RELOAD_TOKEN`** *(optional GitHub Actions secrets for instant reload)*
   - Set `ADMIN_RELOAD_TOKEN` to the same random Bearer token in both your server `.env` and GitHub Actions secrets, and set `RELOAD_URL` to `https://<your-host>/admin/reload` so `scrape.yml` triggers an immediate reload after publishing.

</details>

## Releases & Versioning

The release version lives in [`VERSION`](../VERSION) (currently `v0.2.0`). Bumping `VERSION` on `main` triggers [`.github/workflows/release-version.yml`](../.github/workflows/release-version.yml), which:

1. Validates `VERSION` and matches it against `HEAD:VERSION`.
2. Builds and pushes the multi-arch image `ghcr.io/vasujain275/onepace-debrid:<version>` (`linux/amd64`, `linux/arm64`).
3. Creates an annotated git tag `<version>` and publishes a GitHub Release.
4. Promotes `ghcr.io/vasujain275/onepace-debrid:latest` automatically for stable `vX.Y.Z` releases matching `main`.

## Further Reading

- [OPERATIONS.md](./OPERATIONS.md) — full env var reference, `SIGHUP` and `POST /admin/reload` reloads, health checks, and reverse-proxy HTTPS checklist
- [DATA-PIPELINE.md](./DATA-PIPELINE.md) — running `onepace scrape` and maintaining episode metadata
- [SECURITY.md](./SECURITY.md) — token encryption, `ADDON_PASSWORD`, and secret redaction
