package addon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/vasujain275/onepace-debrid/internal/catalog"
	"github.com/vasujain275/onepace-debrid/internal/debrid"
	"github.com/vasujain275/onepace-debrid/internal/logging"
	"github.com/vasujain275/onepace-debrid/internal/security"
)

const (
	torrentListCacheTTL        = 30 * time.Second
	defaultListCacheMaxEntries = 1024
)

var (
	// ErrKeyRequired indicates a debrid playback request lacked a configured API key for the provider.
	ErrKeyRequired = errors.New("addon: debrid api key required")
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

// defaultStreamIDPrefixes lists the fallback arc prefixes from config/arcs.json with trailing "_".
var defaultStreamIDPrefixes = []string{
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

type createCall struct {
	done chan struct{}
	val  *debrid.TorrentInfo
	err  error
}

type createSingleflight struct {
	mu    sync.Mutex
	calls map[string]*createCall
}

func (g *createSingleflight) Do(ctx context.Context, key string, fn func() (*debrid.TorrentInfo, error)) (*debrid.TorrentInfo, error) {
	g.mu.Lock()
	if g.calls == nil {
		g.calls = make(map[string]*createCall)
	}
	if call, ok := g.calls[key]; ok {
		g.mu.Unlock()
		select {
		case <-call.done:
			return call.val, call.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	call := &createCall{done: make(chan struct{})}
	g.calls[key] = call
	g.mu.Unlock()

	go func() {
		defer func() {
			if r := recover(); r != nil {
				call.val = nil
				call.err = fmt.Errorf("addon: create singleflight panic: %v", r)
			}
			g.mu.Lock()
			delete(g.calls, key)
			close(call.done)
			g.mu.Unlock()
		}()
		call.val, call.err = fn()
	}()

	select {
	case <-call.done:
		return call.val, call.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type torrentListEntry struct {
	torrents  []debrid.TorrentInfo
	expiresAt time.Time
}

type torrentListCache struct {
	mu         sync.Mutex
	entries    map[string]torrentListEntry
	maxEntries int
}

func (c *torrentListCache) cap() int {
	if c.maxEntries > 0 {
		return c.maxEntries
	}
	return defaultListCacheMaxEntries
}

func (c *torrentListCache) Get(key string, now time.Time) ([]debrid.TorrentInfo, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		return nil, false
	}
	entry, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	if !now.Before(entry.expiresAt) {
		delete(c.entries, key)
		return nil, false
	}
	return slices.Clone(entry.torrents), true
}

func (c *torrentListCache) Set(key string, torrents []debrid.TorrentInfo, expiresAt time.Time, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]torrentListEntry)
	}
	maxCap := c.cap()
	if _, exists := c.entries[key]; !exists && len(c.entries) >= maxCap {
		for k, e := range c.entries {
			if !now.Before(e.expiresAt) {
				delete(c.entries, k)
			}
		}
		for len(c.entries) >= maxCap {
			var (
				oldestKey string
				oldestExp time.Time
				found     bool
			)
			for k, e := range c.entries {
				if !found || e.expiresAt.Before(oldestExp) || (e.expiresAt.Equal(oldestExp) && k < oldestKey) {
					oldestKey = k
					oldestExp = e.expiresAt
					found = true
				}
			}
			if !found {
				break
			}
			delete(c.entries, oldestKey)
		}
	}
	c.entries[key] = torrentListEntry{
		torrents:  slices.Clone(torrents),
		expiresAt: expiresAt,
	}
}

func (c *torrentListCache) Invalidate(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries != nil {
		delete(c.entries, key)
	}
}

// Service implements Stremio addon manifest, catalog, meta, stream, and playback logic.
type Service struct {
	Store           *catalog.Store
	Debrid          *debrid.Registry
	Cache           *debrid.Cache
	Codec           *security.ConfigCodec
	Logger          *slog.Logger
	Version         string
	SubtitleBaseURL string

	createGroup createSingleflight
	listCache   torrentListCache
}

// Manifest builds the Stremio addon manifest for the given install state.
func (s *Service) Manifest(cfg *security.UserConfig, passwordRequired bool) Manifest {
	return Manifest{
		ID:          ManifestID,
		Version:     normalizeVersion(s.Version),
		Name:        "One Pace Debrid",
		Description: "One Pace & One Piece Kai with multi-debrid support and optional P2P fallback.",
		Types:       []string{"series"},
		Resources: []any{
			"catalog",
			ManifestResource{Name: "meta", Types: []string{"series"}, IDPrefixes: s.metaIDPrefixes()},
			ManifestResource{Name: "stream", Types: []string{"series"}, IDPrefixes: s.streamIDPrefixes()},
		},
		Catalogs: []ManifestCatalog{
			{
				Type:  "series",
				ID:    "seriesCatalog",
				Name:  "One Pace",
				Extra: s.catalogExtras(),
			},
		},
		BehaviorHints: ManifestBehaviorHints{
			Configurable:          true,
			ConfigurationRequired: passwordRequired && cfg == nil,
		},
	}
}

func (s *Service) metaIDPrefixes() []string {
	if s.Store != nil {
		if ids := s.Store.SeriesIDs(); len(ids) > 0 {
			if !slices.Contains(ids, "onepace") {
				ids = append(ids, "onepace")
				slices.Sort(ids)
			}
			return ids
		}
	}
	return []string{"onepace"}
}

func (s *Service) catalogExtras() []ManifestExtra {
	extra := []ManifestExtra{
		{Name: "search", IsRequired: false},
	}
	if s.Store != nil {
		genres := s.catalogGenres()
		if len(genres) > 1 {
			extra = append(extra, ManifestExtra{
				Name:       "genre",
				IsRequired: false,
				Options:    genres,
			})
		}
	}
	return extra
}

func (s *Service) catalogGenres() []string {
	cat := s.Store.Catalog("")
	seen := make(map[string]struct{})
	var genres []string
	for _, item := range cat.Metas {
		for _, g := range item.Genres {
			g = strings.TrimSpace(g)
			if g == "" {
				continue
			}
			key := strings.ToLower(g)
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			genres = append(genres, g)
		}
	}
	return genres
}

func (s *Service) streamIDPrefixes() []string {
	if s.Store != nil {
		ids := s.Store.EpisodeIDs()
		seen := make(map[string]struct{})
		var derived []string
		for _, id := range ids {
			idx := strings.IndexByte(id, '_')
			if idx <= 0 {
				continue
			}
			prefix := id[:idx+1]
			if _, ok := seen[prefix]; ok {
				continue
			}
			seen[prefix] = struct{}{}
			derived = append(derived, prefix)
		}
		if len(derived) > 0 {
			slices.Sort(derived)
			return derived
		}
	}
	return slices.Clone(defaultStreamIDPrefixes)
}

// Catalog returns the series catalog filtered by optional search query.
func (s *Service) Catalog(search string) catalog.CatalogResponse {
	return s.Store.Catalog(search)
}

// CatalogFiltered returns the series catalog filtered by optional search query and genre.
func (s *Service) CatalogFiltered(search, genre string) catalog.CatalogResponse {
	return *s.Store.CatalogFiltered(search, genre)
}

// Meta returns the One Pace series metadata and episode list.
func (s *Service) Meta() catalog.MetaResponse {
	return s.Store.Meta()
}

// MetaByID returns the series metadata and episode list for id.
func (s *Service) MetaByID(id string) (*catalog.MetaResponse, bool) {
	return s.Store.MetaByID(id)
}

// Streams builds ordered debrid, Pixeldrain, and/or P2P stream entries for episodeID.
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

	providers := cfg.EffectiveProviders()
	hasCachedDebrid := false

	if s.Debrid != nil {
		for _, pc := range providers {
			prov, ok := s.Debrid.Get(pc.Provider)
			if !ok {
				continue
			}

			cacheStatus, checkFailed := s.checkCachedVariants(ctx, prov, pc.APIKey, variants)
			for _, v := range variants {
				variantName := normalizeVariantName(v.Variant)
				hash := normalizeHash(v.InfoHash)
				isCached := cacheStatus[hash]

				if !checkFailed && !isCached && !cfg.AllowUncached {
					continue
				}

				code := prov.Code()
				label := "[" + code + " DL]"
				if checkFailed {
					label = "[" + code + "?]"
				} else if isCached {
					label = "[" + code + "+]"
					hasCachedDebrid = true
				}

				playURL := base + "/c/" + url.PathEscape(token) + "/play/" + url.PathEscape(ep.ID) +
					"?variant=" + url.QueryEscape(variantName) +
					"&provider=" + url.QueryEscape(prov.Name())
				streams = append(streams, StreamObject{
					Name:      formatStreamName(label, v.Resolution),
					Title:     formatStreamTitle(ep, v),
					URL:       playURL,
					Subtitles: rewriteSubtitles(subBase, v.Subtitles),
					BehaviorHints: &StreamBehaviorHints{
						BingeGroup: "onepace-debrid-" + prov.Name() + "-" + v.Source + "-" + variantName,
						Filename:   v.FileName,
					},
				})
			}
		}
	}

	pdMode := cfg.EffectivePixeldrainMode()
	emitPixeldrain := pdMode == security.PixeldrainAlways || (pdMode == security.PixeldrainFallback && !hasCachedDebrid)
	if emitPixeldrain {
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
	}

	if len(providers) == 0 || cfg.P2PFallback {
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
	}

	return StreamResponse{Streams: streams}, nil
}

// ResolvePlay ensures the requested variant exists on the selected debrid provider and returns
// a signed CDN URL, or debrid.ErrNotReady when the provider is still caching the torrent.
func (s *Service) ResolvePlay(ctx context.Context, episodeID, variantName, providerID string, cfg security.UserConfig, userIP string) (string, error) {
	providers := cfg.EffectiveProviders()
	if len(providers) == 0 {
		return "", ErrKeyRequired
	}
	if s.Debrid == nil {
		return "", errors.New("addon: debrid provider not configured")
	}

	selectedID := strings.ToLower(strings.TrimSpace(providerID))
	var apiKey string
	if selectedID == "" {
		selectedID = providers[0].Provider
		apiKey = providers[0].APIKey
	} else {
		var foundKey bool
		for _, pc := range providers {
			if pc.Provider == selectedID {
				apiKey = pc.APIKey
				foundKey = true
				break
			}
		}
		if !foundKey {
			if _, supported := debrid.ProviderMetaFor(selectedID); !supported {
				if _, registered := s.Debrid.Get(selectedID); !registered {
					return "", debrid.ErrUnsupportedProvider
				}
			}
			return "", ErrKeyRequired
		}
	}

	prov, ok := s.Debrid.Get(selectedID)
	if !ok {
		return "", debrid.ErrUnsupportedProvider
	}

	v, ok := s.Store.Variant(episodeID, variantName)
	if !ok {
		return "", ErrNotFound
	}

	targetHash := normalizeHash(v.InfoHash)
	userKey := userCacheKey(prov.Name(), apiKey)

	torrents, err := s.listTorrentsCached(ctx, prov, apiKey, userKey)
	if err != nil {
		return "", err
	}

	if torrentID, found := findMatchingTorrent(torrents, targetHash); found {
		dlURL, err := s.resolveFromTorrentID(ctx, prov, apiKey, v, torrentID, userIP)
		if err == nil {
			return dlURL, nil
		}
		if !errors.Is(err, debrid.ErrFileNotFound) {
			if !errors.Is(err, debrid.ErrNotReady) {
				s.listCache.Invalidate(userKey)
			}
			return "", err
		}
		// Existing torrent lacks the requested file (e.g., partial selection);
		// invalidate cached list and fall through once to CreateTorrent.
		s.listCache.Invalidate(userKey)
	}

	magnet := buildMagnet(v.InfoHash, v.FileName, v.Trackers)
	sfKey := userKey + ":" + targetHash
	created, err := s.createGroup.Do(ctx, sfKey, func() (*debrid.TorrentInfo, error) {
		createCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		info, err := prov.CreateTorrent(createCtx, apiKey, magnet, debrid.CreateOptions{
			Seed:       debrid.SeedMode(cfg.Seed),
			CachedOnly: !cfg.AllowUncached,
		})
		if err == nil {
			s.listCache.Invalidate(userKey)
		}
		return info, err
	})
	if err != nil {
		return "", err
	}
	if created == nil {
		return "", errors.New("addon: debrid create returned empty torrent")
	}

	return s.resolveFromTorrentID(ctx, prov, apiKey, v, created.ID, userIP)
}

func findMatchingTorrent(torrents []debrid.TorrentInfo, targetHash string) (string, bool) {
	if targetHash == "" {
		return "", false
	}
	var fallbackID string
	for _, t := range torrents {
		if normalizeHash(t.Hash) != targetHash || t.Status == debrid.StatusError {
			continue
		}
		if t.Status == debrid.StatusReady {
			return t.ID, true
		}
		if fallbackID == "" {
			fallbackID = t.ID
		}
	}
	if fallbackID != "" {
		return fallbackID, true
	}
	return "", false
}

func (s *Service) resolveFromTorrentID(ctx context.Context, prov debrid.Provider, apiKey string, v catalog.StreamVariant, torrentID, userIP string) (string, error) {
	info, err := prov.GetTorrent(ctx, apiKey, torrentID)
	if err != nil {
		return "", err
	}
	if info == nil {
		return "", debrid.ErrNotReady
	}

	if strings.EqualFold(strings.TrimSpace(info.DownloadState), "waiting_files_selection") {
		if err := prov.SelectFiles(ctx, apiKey, info.ID, nil); err != nil {
			return "", err
		}
		info, err = prov.GetTorrent(ctx, apiKey, info.ID)
		if err != nil {
			return "", err
		}
		if info == nil {
			return "", debrid.ErrNotReady
		}
	}

	if !isTorrentReady(*info) {
		return "", debrid.ErrNotReady
	}

	file, err := debrid.MatchFile(info.Files, v)
	if err != nil {
		return "", err
	}

	dlURL, err := prov.RequestDownloadLink(ctx, apiKey, info.ID, file.ID, userIP)
	if err != nil {
		return "", err
	}

	if err := validateDownloadURL(dlURL); err != nil {
		return "", err
	}

	return dlURL, nil
}

func (s *Service) listTorrentsCached(ctx context.Context, prov debrid.Provider, apiKey, userKey string) ([]debrid.TorrentInfo, error) {
	now := time.Now()
	if cached, ok := s.listCache.Get(userKey, now); ok {
		return cached, nil
	}
	torrents, err := prov.ListTorrents(ctx, apiKey)
	if err != nil {
		return nil, err
	}
	now = time.Now()
	s.listCache.Set(userKey, torrents, now.Add(torrentListCacheTTL), now)
	return torrents, nil
}

func (s *Service) checkCachedVariants(ctx context.Context, prov debrid.Provider, apiKey string, variants []catalog.StreamVariant) (map[string]bool, bool) {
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
		hits, misses = s.Cache.GetMany(prov.Name(), hashes)
		for h, res := range hits {
			status[h] = res.Cached
		}
	}

	if len(misses) == 0 {
		return status, false
	}

	fetched, err := prov.CheckCached(ctx, apiKey, misses)
	if err != nil {
		s.logger().Warn("debrid checkcached failed", "provider", prov.Name(), "error", debrid.ScrubSecret(err.Error(), apiKey))
		return status, true
	}

	toCache := make(map[string]debrid.CachedResult, len(misses))
	for _, h := range misses {
		res := fetched[h]
		res.InfoHash = h
		status[h] = res.Cached
		toCache[h] = res
	}
	if s.Cache != nil {
		s.Cache.SetMany(prov.Name(), toCache)
	}
	return status, false
}

func (s *Service) logger() *slog.Logger {
	if s.Logger != nil {
		return s.Logger
	}
	return slog.Default()
}

func userCacheKey(provider, apiKey string) string {
	sum := sha256.Sum256([]byte(apiKey))
	return provider + ":" + hex.EncodeToString(sum[:])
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
	for _, b := range extraBadges {
		if trimmed := strings.TrimSpace(b); trimmed != "" {
			badges = append(badges, trimmed)
		}
	}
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
	if v.DurationSec > 0 {
		meta = append(meta, formatDurationSec(v.DurationSec))
	}
	if v.FileSize > 0 {
		meta = append(meta, formatBytes(v.FileSize))
	}
	if len(meta) > 0 {
		lines = append(lines, strings.Join(meta, " • "))
	}

	if tech := formatTechSummary(v); tech != "" {
		lines = append(lines, tech)
	}

	if fn := strings.TrimSpace(v.FileName); fn != "" {
		lines = append(lines, fn)
	}

	return strings.Join(lines, "\n")
}

func formatTechSummary(v catalog.StreamVariant) string {
	var parts []string

	var videoSpecs []string
	if c := strings.TrimSpace(v.Codec); c != "" {
		videoSpecs = append(videoSpecs, c)
	}
	if bd := strings.TrimSpace(v.BitDepth); bd != "" {
		videoSpecs = append(videoSpecs, bd)
	}
	if hdr := strings.TrimSpace(v.HDR); hdr != "" {
		videoSpecs = append(videoSpecs, hdr)
	}
	if len(videoSpecs) > 0 {
		parts = append(parts, strings.Join(videoSpecs, " "))
	}

	if audio := formatLangCodes(v.AudioTracks); len(audio) > 0 {
		parts = append(parts, strings.Join(audio, "/")+" Audio")
	}

	if subs := formatSubtitleSummary(v); subs != "" {
		parts = append(parts, subs)
	}

	return strings.Join(parts, " • ")
}

func formatLangCodes(langs []string) []string {
	if len(langs) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(langs))
	out := make([]string, 0, len(langs))
	for _, raw := range langs {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		formatted := trimmed
		if len(trimmed) <= 3 {
			formatted = strings.ToUpper(trimmed)
		}
		key := strings.ToLower(formatted)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, formatted)
	}
	return out
}

func formatSubtitleSummary(v catalog.StreamVariant) string {
	langs := formatLangCodes(v.SubtitleTracks)
	if len(langs) == 0 && len(v.Subtitles) > 0 {
		raw := make([]string, 0, len(v.Subtitles))
		for _, s := range v.Subtitles {
			if l := strings.TrimSpace(s.Lang); l != "" {
				raw = append(raw, l)
			}
		}
		langs = formatLangCodes(raw)
	}
	n := len(langs)
	if n == 0 {
		return ""
	}
	if n == 1 {
		return fmt.Sprintf("1 Sub (%s)", langs[0])
	}
	if n <= 3 {
		return fmt.Sprintf("%d Subs (%s)", n, strings.Join(langs, "/"))
	}
	return fmt.Sprintf("%d Subs", n)
}

func formatDurationSec(sec int) string {
	if sec < 60 {
		return fmt.Sprintf("%ds", sec)
	}
	mins := sec / 60
	if mins < 60 {
		return fmt.Sprintf("%dm", mins)
	}
	hours := mins / 60
	rem := mins % 60
	if rem == 0 {
		return fmt.Sprintf("%dh", hours)
	}
	return fmt.Sprintf("%dh %02dm", hours, rem)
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
	switch info.Status {
	case debrid.StatusReady:
		return true
	case debrid.StatusDownloading, debrid.StatusError:
		return false
	default:
		if info.Progress < 1 {
			return false
		}
		return readyStates[strings.ToLower(strings.TrimSpace(info.DownloadState))]
	}
}

// validateDownloadURL ensures the upstream redirect targets an HTTP(S) host
// and does not bounce back to the TorBox /requestdl API endpoint.
func validateDownloadURL(dlURL string) error {
	if err := debrid.ValidateDownloadURL(dlURL); err != nil {
		return fmt.Errorf("addon: refused %w", err)
	}
	u, err := url.Parse(strings.TrimSpace(dlURL))
	if err != nil {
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

func scrubConfigSecrets(s string, cfg security.UserConfig) string {
	for _, p := range cfg.EffectiveProviders() {
		s = debrid.ScrubSecret(s, p.APIKey)
	}
	if cfg.TorBoxKey != "" {
		s = debrid.ScrubSecret(s, cfg.TorBoxKey)
	}
	return logging.RedactAuth(s)
}
