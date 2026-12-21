<div align="center">
  <img src="docs/assets/logos/one-pace-logo.svg" alt="One Pace" height="82" />
  <br /><br />
  <table align="center">
    <tr>
      <td align="center" valign="middle"><img src="docs/assets/logos/stremio-logo.svg" alt="Stremio" height="36" align="middle" /></td>
      <td align="center" valign="middle">&nbsp;&times;&nbsp;</td>
      <td align="center" valign="middle"><img src="docs/assets/logos/nuvio-logo.png" alt="Nuvio" height="36" align="middle" /></td>
    </tr>
  </table>

  # One Pace Debrid

  Watch One Pace and One Piece Kai in Stremio and Nuvio, with TorBox or direct P2P.

  <p align="center">
    <a href="#lineage--credits">Credits</a> &middot;
    <a href="#try-the-free-hosted-instance">Try It</a> &middot;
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
- **Dec 2026 — vasujain275** rewrote it in Go as **One Pace Debrid** — fast, tiny, stateless, with RSS metadata and extended cuts.

Made possible by [One Pace](https://onepace.net), One Piece Kai, [Stremio](https://www.stremio.com), [Nuvio](https://nuvio.tv), and the [#onepace:garnier.dev](https://matrix.to/#/#onepace:garnier.dev) Matrix room.

---

## Try the Free Hosted Instance

Head over to **[onepace.vasujain.me/configure](https://onepace.vasujain.me/configure)** to get set up in under a minute.

It is free to use with no account required, and nothing is saved on the server. Bring your own TorBox API key for instant debrid streaming, or leave it blank to watch over direct P2P.

- **Stremio:** Click **1-Click Install in Stremio** on your generated card.
- **Nuvio:** Copy the generated addon link and paste it into Nuvio.

---

## Screenshots

### Desktop

<table>
  <tr>
    <td align="center"><a href="docs/assets/screenshots/configure-desktop.png"><img src="docs/assets/screenshots/configure-desktop.png" width="420" alt="One Pace Debrid configure page on desktop" /></a><br /><strong>Configure</strong><br /><sub>Simple setup with optional TorBox key check</sub></td>
    <td align="center"><a href="docs/assets/screenshots/install-card-desktop.png"><img src="docs/assets/screenshots/install-card-desktop.png" width="420" alt="One Pace Debrid install card on desktop" /></a><br /><strong>Install Card</strong><br /><sub>One-click Stremio install and copyable Nuvio link</sub></td>
  </tr>
</table>

### Mobile

<table>
  <tr>
    <td align="center"><a href="docs/assets/screenshots/configure-mobile.png"><img src="docs/assets/screenshots/configure-mobile.png" width="210" alt="One Pace Debrid configure page on mobile" /></a><br /><strong>Configure</strong><br /><sub>Clean layout on small screens</sub></td>
    <td align="center"><a href="docs/assets/screenshots/install-card-mobile.png"><img src="docs/assets/screenshots/install-card-mobile.png" width="210" alt="One Pace Debrid install card on mobile" /></a><br /><strong>Install Card</strong><br /><sub>Easy tap controls and copy link</sub></td>
  </tr>
</table>

<sub>Click any image to view it at full size.</sub>

---

## Self-Hosting

Prefer to run your own copy? We ship ready-to-run Docker images and a Docker Compose setup, and new multi-arch releases publish automatically whenever the version in [VERSION](VERSION) is bumped.

Read **[docs/SELF-HOSTING.md](docs/SELF-HOSTING.md)** for the quick setup guide.

---

## More Docs

- [Self-Hosting Guide](docs/SELF-HOSTING.md) — Docker images, Compose setup, and releases
- [Security](docs/SECURITY.md) — How config links and API keys are protected
- [Data Pipeline](docs/DATA-PIPELINE.md) — How episode metadata and subtitles are updated
- [Architecture](docs/ARCHITECTURE.md) — How the addon is built and routes requests
- [QA Checklist](docs/QA-CHECKLIST.md) — Stremio and Nuvio playback smoke tests
- [All Documentation](docs/README.md) — Full index including operations and codemap
