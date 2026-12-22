package addon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"sort"
	"strings"

	"github.com/vasujain275/onepace-debrid/internal/catalog"
	"github.com/vasujain275/onepace-debrid/internal/debrid"
	"github.com/vasujain275/onepace-debrid/internal/logging"
	"github.com/vasujain275/onepace-debrid/internal/security"
)

var (
	// ErrKeyRequired indicates a debrid playback request lacked a TorBox API key.
	ErrKeyRequired = errors.New("addon: torbox api key required")
	// ErrNotFound indicates the requested episode or stream variant does not exist.
	ErrNotFound = errors.New("addon: stream variant not found")
)

var readyStates = map[string]bool{
	"completed": true,
	"cached":    true,
	"seeding":   true,
	"uploading": true,
	"paused":    true,
}

// streamIDPrefixes lists all 37 arc prefixes from config/arcs.json with trailing "_".
var streamIDPrefixes = []string{
	"AL_",
	"AM_",
	"AR_",
	"BA_",
	"BUGGYS_CREW_",
	"COVER_KOBYMEPPO_",
	"COVER_SHSS_",
	"DI_",
	"DR_",
	"EH_",
	"EN_",
	"FI_",
	"GA_",
	"IM_",
	"JA_",
	"LI_",
	"LO_",
	"LR_",
	"MA_",
	"OR_",
	"PEN_",
	"PH_",
	"PW_",
	"REV_",
	"RM_",
	"RO_",
	"RTS_",
	"SAB_",
	"SK_",
	"SP_",
	"SY_",
	"TB_",
	"WA_",
	"WC_",
	"WH_",
	"WS_",
	"ZO_",
}

// Service implements Stremio addon manifest, catalog, meta, stream, and playback logic.
type Service struct {
	Store           *catalog.Store
	Debrid          debrid.Provider
	Cache           *debrid.Cache
	Codec           *security.ConfigCodec
	Logger          *slog.Logger
	Version         string
	SubtitleBaseURL string
}

// Manifest builds the Stremio addon manifest for the given install state.
func (s *Service) Manifest(cfg *security.UserConfig, passwordRequired bool) Manifest {
	return Manifest{
		ID:          ManifestID,
		Version:     normalizeVersion(s.Version),
		Name:        "One Pace Debrid",
		Description: "One Pace & One Piece Kai with TorBox debrid and optional P2P fallback.",
		Types:       []string{"series"},
		Resources: []any{
			"catalog",
			ManifestResource{Name: "meta", Types: []string{"series"}, IDPrefixes: []string{"onepace"}},
			ManifestResource{Name: "stream", Types: []string{"series"}, IDPrefixes: slices.Clone(streamIDPrefixes)},
		},
		Catalogs: []ManifestCatalog{
			{
				Type: "series",
				ID:   "seriesCatalog",
				Name: "One Pace",
				Extra: []ManifestExtra{
					{Name: "search", IsRequired: false},
				},
			},
		},
		BehaviorHints: ManifestBehaviorHints{
			Configurable:          true,
			ConfigurationRequired: passwordRequired && cfg == nil,
		},
	}
}

// Catalog returns the series catalog filtered by optional search query.
func (s *Service) Catalog(search string) catalog.CatalogResponse {
	return s.Store.Catalog(search)
}

// Meta returns the One Pace series metadata and episode list.
func (s *Service) Meta() catalog.MetaResponse {
	return s.Store.Meta()
}

// Streams builds ordered TorBox and/or P2P stream entries for episodeID.
func (s *Service) Streams(ctx context.Context, episodeID string, cfg security.UserConfig, baseURL, token string) (StreamResponse, error) {
	ep, ok := s.Store.Episode(episodeID)
	if !ok {
		return StreamResponse{Streams: []StreamObject{}}, nil
	}

	variants := orderVariants(ep.Variants)
	streams := []StreamObject{}
	base := strings.TrimRight(baseURL, "/")
	subBase := base
	if sb := strings.TrimRight(strings.TrimSpace(s.SubtitleBaseURL), "/"); sb != "" {
		subBase = sb
	}

	useTorBox := cfg.TorBoxKey != "" && s.Debrid != nil
	var (
		cacheStatus map[string]bool
		checkFailed bool
	)
	if useTorBox {
		cacheStatus, checkFailed = s.checkCachedVariants(ctx, cfg.TorBoxKey, variants)
		for _, v := range variants {
			variantName := normalizeVariantName(v.Variant)
			hash := normalizeHash(v.InfoHash)
			isCached := cacheStatus[hash]

			if !checkFailed && !isCached && !cfg.AllowUncached {
				continue
			}

			label := "[TB DL]"
			if checkFailed {
				label = "[TB?]"
			} else if isCached {
				label = "[TB+]"
			}

			playURL := base + "/c/" + url.PathEscape(token) + "/play/" + url.PathEscape(ep.ID) + "?variant=" + url.QueryEscape(variantName)
			streams = append(streams, StreamObject{
				Name:      formatStreamName(label, v.Resolution),
				Title:     formatStreamTitle(ep, v),
				URL:       playURL,
				Subtitles: rewriteSubtitles(subBase, v.Subtitles),
				BehaviorHints: &StreamBehaviorHints{
					BingeGroup: "onepace-debrid-" + v.Source + "-" + variantName,
					Filename:   v.FileName,
				},
			})
		}
	}

	for _, v := range variants {
		if !isValidPixeldrainID(v.PixeldrainID) {
			continue
		}
		variantName := normalizeVariantName(v.Variant)
		streams = append(streams, StreamObject{
			Name:      formatStreamName("[PD]", v.Resolution),
			Title:     formatStreamTitle(ep, v, "Direct HTTPS (Pixeldrain)"),
			URL:       "https://pixeldrain.net/api/file/" + v.PixeldrainID,
			Subtitles: rewriteSubtitles(subBase, v.Subtitles),
			BehaviorHints: &StreamBehaviorHints{
				BingeGroup: "onepace-debrid-pd-" + v.Source + "-" + variantName,
				Filename:   v.FileName,
			},
		})
	}

	if cfg.TorBoxKey == "" || cfg.P2PFallback {
		for _, v := range variants {
			variantName := normalizeVariantName(v.Variant)
			streams = append(streams, StreamObject{
				Name:      formatStreamName("[P2P]", v.Resolution),
				Title:     formatStreamTitle(ep, v),
				InfoHash:  normalizeHash(v.InfoHash),
				FileIdx:   v.FileIdx,
				Sources:   trackerSources(v.Trackers),
				Subtitles: rewriteSubtitles(subBase, v.Subtitles),
				BehaviorHints: &StreamBehaviorHints{
					BingeGroup: "onepace-debrid-p2p-" + v.Source + "-" + variantName,
					Filename:   v.FileName,
				},
			})
		}
	} else if checkFailed && len(streams) == 0 {
		streams = append(streams, StreamObject{
			Name:  "[TB?] One Pace",
			Title: "TorBox cache check temporarily unavailable",
		})
	}

	return StreamResponse{Streams: streams}, nil
}

// ResolvePlay ensures the requested variant exists in TorBox and returns a signed CDN URL,
// or debrid.ErrNotReady when TorBox is still caching the torrent.
func (s *Service) ResolvePlay(ctx context.Context, episodeID, variantName string, cfg security.UserConfig, userIP string) (string, error) {
	if cfg.TorBoxKey == "" {
		return "", ErrKeyRequired
	}
	if s.Debrid == nil {
		return "", errors.New("addon: debrid provider not configured")
	}

	v, ok := s.Store.Variant(episodeID, variantName)
	if !ok {
		return "", ErrNotFound
	}

	targetHash := normalizeHash(v.InfoHash)
	torrents, err := s.Debrid.ListTorrents(ctx, cfg.TorBoxKey)
	if err != nil {
		return "", err
	}

	var torrentID int
	found := false
	for _, t := range torrents {
		if normalizeHash(t.Hash) == targetHash && targetHash != "" {
			torrentID = t.ID
			found = true
			break
		}
	}

	if !found {
		magnet := buildMagnet(v.InfoHash, v.FileName, v.Trackers)
		created, err := s.Debrid.CreateTorrent(ctx, cfg.TorBoxKey, magnet, debrid.SeedMode(cfg.Seed), !cfg.AllowUncached)
		if err != nil {
			return "", err
		}
		if created == nil {
			return "", errors.New("addon: debrid create returned empty torrent")
		}
		torrentID = created.ID
	}

	info, err := s.Debrid.GetTorrent(ctx, cfg.TorBoxKey, torrentID)
	if err != nil {
		return "", err
	}
	if info == nil || !isTorrentReady(*info) {
		return "", debrid.ErrNotReady
	}

	file, err := debrid.MatchFile(info.Files, v)
	if err != nil {
		return "", err
	}

	dlURL, err := s.Debrid.RequestDownloadLink(ctx, cfg.TorBoxKey, info.ID, file.ID, userIP)
	if err != nil {
		return "", err
	}

	if err := validateDownloadURL(dlURL); err != nil {
		return "", err
	}

	return dlURL, nil
}

func (s *Service) checkCachedVariants(ctx context.Context, apiKey string, variants []catalog.StreamVariant) (map[string]bool, bool) {
	seen := make(map[string]struct{}, len(variants))
	hashes := make([]string, 0, len(variants))
	for _, v := range variants {
		h := normalizeHash(v.InfoHash)
		if h == "" {
			continue
		}
		if _, dup := seen[h]; dup {
			continue
		}
		seen[h] = struct{}{}
		hashes = append(hashes, h)
	}

	status := make(map[string]bool, len(hashes))
	if len(hashes) == 0 {
		return status, false
	}

	misses := hashes
	if s.Cache != nil {
		var hits map[string]debrid.CachedResult
		hits, misses = s.Cache.GetMany(hashes)
		for h, res := range hits {
			status[h] = res.Cached
		}
	}

	if len(misses) == 0 {
		return status, false
	}

	fetched, err := s.Debrid.CheckCached(ctx, apiKey, misses)
	if err != nil {
		s.logger().Warn("torbox checkcached failed", "error", scrubSecret(err.Error(), apiKey))
		return status, true
	}

	for _, h := range misses {
		res := fetched[h]
		status[h] = res.Cached
		if s.Cache != nil {
			s.Cache.Set(h, res.Cached)
		}
	}
	return status, false
}

func (s *Service) logger() *slog.Logger {
	if s.Logger != nil {
		return s.Logger
	}
	return slog.Default()
}

func orderVariants(in []catalog.StreamVariant) []catalog.StreamVariant {
	out := make([]catalog.StreamVariant, len(in))
	copy(out, in)
	sort.SliceStable(out, func(i, j int) bool {
		return variantRank(out[i].Variant) < variantRank(out[j].Variant)
	})
	return out
}

func variantRank(v string) int {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "regular":
		return 0
	case "extended":
		return 1
	default:
		return 2
	}
}

func normalizeVariantName(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return "regular"
	}
	return strings.ToLower(v)
}

func normalizeVersion(v string) string {
	v = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(v), "v"))
	if v == "" || v == "dev" {
		return "1.0.0"
	}
	return v
}

func normalizeHash(h string) string {
	return strings.ToLower(strings.TrimSpace(h))
}

func formatStreamName(label, resolution string) string {
	name := label + " One Pace"
	if res := strings.TrimSpace(resolution); res != "" {
		name += " " + res
	}
	return name
}

func formatStreamTitle(ep catalog.EpisodeEntry, v catalog.StreamVariant, extraBadges ...string) string {
	var lines []string
	if t := strings.TrimSpace(ep.Title); t != "" {
		lines = append(lines, t)
	}

	var badges []string
	if hasDualAudio(v.AudioTracks) {
		badges = append(badges, "Dual Audio")
	}
	if strings.EqualFold(strings.TrimSpace(v.Variant), "extended") {
		badges = append(badges, "Extended Cut")
	}
	badges = append(badges, extraBadges...)
	if strings.EqualFold(strings.TrimSpace(v.Source), "kai") {
		badges = append(badges, "One Piece Kai (Hardcoded Sub)")
	}
	if len(badges) > 0 {
		lines = append(lines, strings.Join(badges, " | "))
	}

	var meta []string
	if ch := strings.TrimSpace(ep.MangaChapters); ch != "" {
		meta = append(meta, "Ch. "+ch)
	}
	if v.FileSize > 0 {
		meta = append(meta, formatBytes(v.FileSize))
	}
	if len(meta) > 0 {
		lines = append(lines, strings.Join(meta, " • "))
	}

	if fn := strings.TrimSpace(v.FileName); fn != "" {
		lines = append(lines, fn)
	}

	return strings.Join(lines, "\n")
}

func hasDualAudio(tracks []string) bool {
	var hasEN, hasJA bool
	for _, t := range tracks {
		switch strings.ToLower(strings.TrimSpace(t)) {
		case "en":
			hasEN = true
		case "ja":
			hasJA = true
		}
	}
	return hasEN && hasJA
}

func formatBytes(n int64) string {
	const (
		kb = 1024.0
		mb = kb * 1024.0
		gb = mb * 1024.0
	)
	f := float64(n)
	switch {
	case f >= gb:
		return fmt.Sprintf("%.2f GB", f/gb)
	case f >= mb:
		return fmt.Sprintf("%.1f MB", f/mb)
	case f >= kb:
		return fmt.Sprintf("%.1f KB", f/kb)
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func rewriteSubtitles(baseURL string, refs []catalog.SubtitleRef) []StreamSubtitle {
	if len(refs) == 0 {
		return nil
	}
	base := strings.TrimRight(baseURL, "/")
	out := make([]StreamSubtitle, 0, len(refs))
	for _, ref := range refs {
		rel := strings.TrimLeft(ref.Path, "/")
		out = append(out, StreamSubtitle{
			ID:   ref.ID,
			Lang: ref.Lang,
			URL:  base + "/" + rel,
		})
	}
	return out
}

func trackerSources(trackers []string) []string {
	if len(trackers) == 0 {
		return nil
	}
	out := make([]string, 0, len(trackers))
	for _, tr := range trackers {
		tr = strings.TrimSpace(tr)
		if tr == "" {
			continue
		}
		out = append(out, "tracker:"+tr)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func buildMagnet(infoHash, displayName string, trackers []string) string {
	var b strings.Builder
	b.WriteString("magnet:?xt=urn:btih:")
	b.WriteString(normalizeHash(infoHash))
	if dn := strings.TrimSpace(displayName); dn != "" {
		b.WriteString("&dn=")
		b.WriteString(url.QueryEscape(dn))
	}
	for _, tr := range trackers {
		tr = strings.TrimSpace(tr)
		if tr == "" {
			continue
		}
		b.WriteString("&tr=")
		b.WriteString(url.QueryEscape(tr))
	}
	return b.String()
}

func isTorrentReady(info debrid.TorrentInfo) bool {
	if info.Progress < 1 {
		return false
	}
	return readyStates[strings.ToLower(strings.TrimSpace(info.DownloadState))]
}

// validateDownloadURL ensures the upstream redirect targets an HTTP(S) host
// and does not bounce back to the TorBox /requestdl API endpoint.
// Query ?token= is permitted on TorBox's own CDN URL (confirmed live:
// nexus-*.tb-cdn.pw returns 400 without ?token= and 206 with it); request logs,
// error paths, and config tokens strictly redact secrets.
func validateDownloadURL(dlURL string) error {
	if strings.TrimSpace(dlURL) == "" {
		return errors.New("addon: refused empty download link")
	}
	u, err := url.Parse(dlURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return errors.New("addon: refused invalid download link")
	}
	if strings.Contains(strings.ToLower(u.Path), "/requestdl") {
		return errors.New("addon: refused requestdl API download link")
	}
	return nil
}

func isValidPixeldrainID(id string) bool {
	if id == "" {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		isAlphaNum := (c >= '0' && c <= '9') || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
		if !isAlphaNum {
			return false
		}
	}
	return true
}

func scrubSecret(s, secret string) string {
	if secret != "" {
		s = strings.ReplaceAll(s, secret, "[REDACTED]")
		if esc := url.QueryEscape(secret); esc != secret {
			s = strings.ReplaceAll(s, esc, "[REDACTED]")
		}
		if esc := url.PathEscape(secret); esc != secret {
			s = strings.ReplaceAll(s, esc, "[REDACTED]")
		}
	}
	return logging.RedactAuth(s)
}
