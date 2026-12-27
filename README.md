<div align="center">
  <img src="docs/assets/logos/one-pace-logo.svg" alt="One Pace" height="86" />
  <br /><br />
  <p align="center">
    <a href="https://www.stremio.com"><img src="docs/assets/logos/stremio-logo.svg" alt="Stremio" height="38" align="middle" /></a>
    &nbsp;&nbsp;&nbsp;<strong>&times;</strong>&nbsp;&nbsp;&nbsp;
    <a href="https://nuvio.tv"><img src="docs/assets/logos/nuvio-logo.png" alt="Nuvio" height="38" align="middle" /></a>
  </p>

  # One Pace Debrid

  Watch One Pace, One Piece Kai, and community pacing edits in Stremio and Nuvio — with TorBox, Real-Debrid, AllDebrid, Premiumize, Debrid-Link, Pixeldrain, or direct P2P.

  <p align="center">
    <a href="https://github.com/vasujain275/onepace-debrid/releases/latest"><img src="https://img.shields.io/github/v/release/vasujain275/onepace-debrid?style=flat-square&color=EAB308&label=release" alt="Latest release" /></a>
    <a href="https://github.com/vasujain275/onepace-debrid/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/vasujain275/onepace-debrid/ci.yml?style=flat-square&label=CI" alt="CI status" /></a>
    <a href="https://github.com/vasujain275/onepace-debrid/actions/workflows/scrape.yml"><img src="https://img.shields.io/github/actions/workflow/status/vasujain275/onepace-debrid/scrape.yml?style=flat-square&label=data%20sync" alt="Data sync status" /></a>
    <img src="https://img.shields.io/badge/Go-1.26-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go 1.26" />
    <a href="https://onepace.191227.xyz"><img src="https://img.shields.io/badge/live-onepace.191227.xyz-10B981?style=flat-square" alt="Live instance" /></a>
  </p>

  <p align="center">
    <a href="#lineage--credits">Credits</a> &middot;
    <a href="#try-it-free">Try It</a> &middot;
    <a href="#screenshots">Screenshots</a> &middot;
    <a href="#self-hosting">Self-Hosting</a> &middot;
    <a href="#more-docs">More Docs</a>
  </p>
</div>

---

## Lineage & Credits

A heartfelt thank you to the creators and volunteers who kept this project alive over the years:

- **Dec 2022 — fedew04** built the original [OnePaceStremio](https://github.com/fedew04/OnePaceStremio) addon.
- **Jul 2023 — vasujain275** rebuilt it as [onepace-stremio-v2](https://github.com/vasujain275/onepace-stremio-v2) using One Pace's live API.
- **Aug 2023 — roshank231** added One Piece Kai support in [optest](https://github.com/roshank231/optest).
- **Oct 2023–Sep 2025 — au2001 & trulow** maintained and automated [onepace-stremio](https://github.com/au2001/onepace-stremio), added the Matrix community, and restored data with Google Sheets.
- **Apr 2026 — vasujain275** forked it into [onepace-stremio-debrid](https://github.com/vasujain275/onepace-stremio-debrid) for TorBox playback.
- **Dec 2026 — vasujain275** rewrote it in Go as **One Pace Debrid** — fast, tiny, stateless, with multi-debrid priority stacking, multi-edit catalogs, RSS release-ahead metadata, extended cuts, and hardened subtitles.

Made possible by [One Pace](https://onepace.net), One Piece Kai, [Stremio](https://www.stremio.com), [Nuvio](https://nuvio.tv), and the [#onepace:garnier.dev](https://matrix.to/#/#onepace:garnier.dev) Matrix room — with a big thanks to [Cloudflare Pages](https://www.cloudflare.com) for fast edge sync, [Pixeldrain](https://pixeldrain.com) for direct streams, and [TVMaze](https://www.tvmaze.com) for episode stills.

---

## Try It Free

Head over to **[onepace.191227.xyz/configure](https://onepace.191227.xyz/configure)** to get set up in under a minute.

It is free to use with no account required, and nothing is saved on the server. Bring one or more debrid API keys (**TorBox**, **Real-Debrid**, **AllDebrid**, **Premiumize**, or **Debrid-Link**) stacked in your preferred priority order, or skip keys to watch via **Pixeldrain** direct HTTPS streams (`Always` / `Fallback Only` / `Off`) or direct **P2P**.

- **Multi-Edit Catalogs:** Includes **One Pace** (auto gap-filled with **One Piece Kai**), Specials & Cover Stories, plus **Alternative Edits** (**Muhn Pace**, **Onigashima Paced**, and **Shaved Egghead & Kuma Cut**) filterable by genre.
- **Stremio & Stremio Web:** Click **1-Click Install in Stremio** or **Install in Stremio Web** on your generated card.
- **Nuvio:** Copy the generated HTTPS manifest URL and paste it into Nuvio.
- **Privacy & Playback Diagnostics:** Built-in P2P VPN/IP privacy notice, AES-256-GCM encrypted `v2e.` install URLs, 7 embedded status video clips for clear playback diagnostics, and clean SRT/WebVTT subtitles (including RTL BiDi normalization).

<p align="center">
  <a href="https://www.cloudflare.com"><img src="docs/assets/logos/cloudflare-logo.svg" alt="Cloudflare Pages" height="28" align="middle" /></a>
  &nbsp;Cloudflare Pages&nbsp;&nbsp;&nbsp;&nbsp;
  <a href="https://pixeldrain.com"><img src="docs/assets/logos/pixeldrain-logo.svg" alt="Pixeldrain" height="26" align="middle" /></a>
  &nbsp;Pixeldrain
</p>

---

## Screenshots

<p align="center">
  <a href="docs/assets/screenshots/nuvio-series.jpg"><img src="docs/assets/screenshots/nuvio-series.jpg" alt="Nuvio showing the One Pace series page with live episode thumbnails" width="100%" /></a>
</p>
<p align="center"><sub>Nuvio — One Pace series page with live episode thumbnails</sub></p>

<br />

<p align="center">
  <a href="docs/assets/screenshots/stremio-web-wa62.png"><img src="docs/assets/screenshots/stremio-web-wa62.png" alt="Stremio Web showing Wano 62 with Regular and Extended Cut streams" width="100%" /></a>
</p>
<p align="center"><sub>Stremio Web — Wano 62 with Regular &amp; Extended Cut streams</sub></p>

<br />

<p align="center">
  <a href="docs/assets/screenshots/configure-desktop.png"><img src="docs/assets/screenshots/configure-desktop.png" alt="One Pace Debrid configure page on desktop" width="100%" /></a>
</p>
<p align="center"><sub>Configure page — desktop</sub></p>

<br />

<p align="center">
  <a href="docs/assets/screenshots/install-card-desktop.png"><img src="docs/assets/screenshots/install-card-desktop.png" alt="One Pace Debrid encrypted install card on desktop" width="100%" /></a>
</p>
<p align="center"><sub>Encrypted install card — desktop</sub></p>

<br />

<p align="center">
  <a href="docs/assets/screenshots/configure-mobile.png"><img src="docs/assets/screenshots/configure-mobile.png" alt="One Pace Debrid configure page on mobile" width="320" /></a>
  &nbsp;&nbsp;&nbsp;&nbsp;
  <a href="docs/assets/screenshots/install-card-mobile.png"><img src="docs/assets/screenshots/install-card-mobile.png" alt="One Pace Debrid encrypted install card on mobile" width="320" /></a>
</p>
<p align="center"><sub>Mobile configure &amp; install card</sub></p>

---

## Self-Hosting

Prefer to run your own copy? Ready-to-run Docker images and a Compose setup are included, and new multi-arch releases publish automatically whenever [VERSION](VERSION) is bumped.

Read **[docs/SELF-HOSTING.md](docs/SELF-HOSTING.md)** for the quick setup guide.

---

## More Docs

- [Self-Hosting Guide](docs/SELF-HOSTING.md) — Docker images, Compose setup, and releases
- [Security](docs/SECURITY.md) — How config links and API keys are protected
- [Data Pipeline](docs/DATA-PIPELINE.md) — How episodes and artwork sync from `onepace.net`, Pixeldrain, Cloudflare Pages, and TVMaze
- [Architecture](docs/ARCHITECTURE.md) — How the addon is built and routes requests
- [QA Checklist](docs/QA-CHECKLIST.md) — Stremio and Nuvio playback smoke tests
- [All Documentation](docs/README.md) — Full index including operations and codemap
