package catalog

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

var (
	// ErrNotLoaded indicates the catalog store has not been loaded yet.
	ErrNotLoaded = errors.New("catalog: store not loaded")
	// ErrEmptyIndex indicates index.json contained no episodes.
	ErrEmptyIndex = errors.New("catalog: index contains no episodes")
	// ErrMissingOnePaceMeta indicates the required onepace series metadata was missing.
	ErrMissingOnePaceMeta = errors.New("catalog: missing required onepace meta")
)

type snapshot struct {
	catalog    CatalogResponse
	metas      map[string]*MetaResponse
	seriesIDs  []string
	episodes   map[string]EpisodeEntry
	episodeIDs []string
	loadedAt   time.Time
}

// Store holds an immutable catalog snapshot swapped atomically on Load.
// All read methods are lock-free and safe before Load returns.
type Store struct {
	snap atomic.Pointer[snapshot]
}

// NewStore returns an unloaded Store.
func NewStore() *Store {
	return &Store{}
}

// IsValidSeriesID reports whether id is a safe series identifier without path traversal.
func IsValidSeriesID(id string) bool {
	if id == "" {
		return false
	}
	for i := range len(id) {
		c := id[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

// Load reads catalog, all meta/series/*.json files, and index JSON files from
// dataDir, validates the index is non-empty and onepace meta is present, and
// atomically swaps the in-memory snapshot. If any step fails, the previous
// snapshot remains untouched.
func (s *Store) Load(dataDir string) error {
	catPath := filepath.Join(dataDir, "catalog", "series", "seriesCatalog.json")
	catBytes, err := os.ReadFile(catPath)
	if err != nil {
		return fmt.Errorf("catalog: read %s: %w", catPath, err)
	}

	metaDir := filepath.Join(dataDir, "meta", "series")
	entries, err := os.ReadDir(metaDir)
	if err != nil {
		return fmt.Errorf("catalog: read %s: %w", metaDir, err)
	}

	metaBytes := make(map[string][]byte)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		seriesID := strings.TrimSuffix(name, ".json")
		if !IsValidSeriesID(seriesID) {
			return fmt.Errorf("catalog: invalid series meta filename %q", name)
		}
		fullPath := filepath.Join(metaDir, name)
		raw, err := os.ReadFile(fullPath)
		if err != nil {
			return fmt.Errorf("catalog: read %s: %w", fullPath, err)
		}
		metaBytes[seriesID] = raw
	}
	if _, ok := metaBytes["onepace"]; !ok {
		metaPath := filepath.Join(metaDir, "onepace.json")
		return fmt.Errorf("catalog: read %s: %w", metaPath, os.ErrNotExist)
	}

	idxPath := filepath.Join(dataDir, "data", "index.json")
	idxBytes, err := os.ReadFile(idxPath)
	if err != nil {
		return fmt.Errorf("catalog: read %s: %w", idxPath, err)
	}
	return s.LoadBytesMulti(catBytes, metaBytes, idxBytes)
}

// LoadBytes decodes catalog, single onepace meta, and index JSON payloads,
// validates the index is non-empty, and atomically swaps the in-memory snapshot.
// If any step fails, the previous snapshot remains untouched.
func (s *Store) LoadBytes(catalogJSON, metaJSON, indexJSON []byte) error {
	return s.LoadBytesMulti(catalogJSON, map[string][]byte{"onepace": metaJSON}, indexJSON)
}

// LoadBytesMulti decodes catalog, multi-series meta payloads, and index JSON,
// validates the index is non-empty and "onepace" meta is present, and
// atomically swaps the in-memory snapshot.
func (s *Store) LoadBytesMulti(catalogJSON []byte, metas map[string][]byte, indexJSON []byte) error {
	var cat CatalogResponse
	if err := json.Unmarshal(catalogJSON, &cat); err != nil {
		return fmt.Errorf("catalog: decode catalog: %w", err)
	}
	if cat.Metas == nil {
		cat.Metas = []CatalogItem{}
	}

	if _, ok := metas["onepace"]; !ok {
		return ErrMissingOnePaceMeta
	}

	parsedMetas := make(map[string]*MetaResponse, len(metas))
	seriesIDs := make([]string, 0, len(metas))
	for id, raw := range metas {
		if !IsValidSeriesID(id) {
			return fmt.Errorf("catalog: invalid series id %q", id)
		}
		var meta MetaResponse
		if err := json.Unmarshal(raw, &meta); err != nil {
			return fmt.Errorf("catalog: decode meta %q: %w", id, err)
		}
		parsedMetas[id] = &meta
		seriesIDs = append(seriesIDs, id)
	}
	slices.Sort(seriesIDs)

	var idx Index
	if err := json.Unmarshal(indexJSON, &idx); err != nil {
		return fmt.Errorf("catalog: decode index: %w", err)
	}
	if len(idx.Episodes) == 0 {
		return ErrEmptyIndex
	}

	episodes := make(map[string]EpisodeEntry, len(idx.Episodes))
	episodeIDs := make([]string, 0, len(idx.Episodes))
	for id, ep := range idx.Episodes {
		episodes[id] = ep
		episodeIDs = append(episodeIDs, id)
	}
	slices.Sort(episodeIDs)

	s.snap.Store(&snapshot{
		catalog:    cat,
		metas:      parsedMetas,
		seriesIDs:  seriesIDs,
		episodes:   episodes,
		episodeIDs: episodeIDs,
		loadedAt:   time.Now().UTC(),
	})
	return nil
}

// Catalog returns a fresh, non-nil Metas slice. When search is non-empty, it
// performs a case-insensitive substring match against ID, Name, Genres, and Description.
func (s *Store) Catalog(search string) CatalogResponse {
	return *s.CatalogFiltered(search, "")
}

// CatalogFiltered returns a fresh, non-nil Metas slice filtered by optional
// case-insensitive substring search and optional exact case-insensitive genre match.
func (s *Store) CatalogFiltered(search, genre string) *CatalogResponse {
	snap := s.snap.Load()
	if snap == nil {
		return &CatalogResponse{Metas: []CatalogItem{}}
	}
	if search == "" && genre == "" {
		out := make([]CatalogItem, len(snap.catalog.Metas))
		copy(out, snap.catalog.Metas)
		return &CatalogResponse{Metas: out}
	}

	needle := strings.ToLower(search)
	targetGenre := strings.TrimSpace(genre)
	out := []CatalogItem{}
	for _, item := range snap.catalog.Metas {
		if needle != "" && !matchesCatalogItem(item, needle) {
			continue
		}
		if targetGenre != "" && !hasExactGenre(item, targetGenre) {
			continue
		}
		out = append(out, item)
	}
	return &CatalogResponse{Metas: out}
}

// Meta returns the loaded "onepace" series metadata. Returned slices are backed by
// the immutable snapshot and must be treated as read-only.
func (s *Store) Meta() MetaResponse {
	snap := s.snap.Load()
	if snap == nil {
		return MetaResponse{}
	}
	if m, ok := snap.metas["onepace"]; ok && m != nil {
		return *m
	}
	return MetaResponse{}
}

// MetaByID returns the loaded series metadata for id. Returned slices are backed
// by the immutable snapshot and must be treated as read-only.
func (s *Store) MetaByID(id string) (*MetaResponse, bool) {
	if !IsValidSeriesID(id) {
		return nil, false
	}
	snap := s.snap.Load()
	if snap == nil {
		return nil, false
	}
	m, ok := snap.metas[id]
	if !ok || m == nil {
		return nil, false
	}
	cp := *m
	return &cp, true
}

// SeriesIDs returns a sorted slice of all loaded series IDs.
func (s *Store) SeriesIDs() []string {
	snap := s.snap.Load()
	if snap == nil {
		return nil
	}
	return slices.Clone(snap.seriesIDs)
}

// Episode returns the episode entry for id. Returned slices are backed by the
// immutable snapshot and must be treated as read-only.
func (s *Store) Episode(id string) (EpisodeEntry, bool) {
	snap := s.snap.Load()
	if snap == nil {
		return EpisodeEntry{}, false
	}
	ep, ok := snap.episodes[id]
	return ep, ok
}

// EpisodeIDs returns a sorted slice of all loaded episode IDs.
func (s *Store) EpisodeIDs() []string {
	snap := s.snap.Load()
	if snap == nil {
		return nil
	}
	return slices.Clone(snap.episodeIDs)
}

// Variant looks up a stream variant for episodeID using case-insensitive
// matching. An empty variant defaults to "regular", falling back to the first
// available variant. Returned slices must be treated as read-only.
func (s *Store) Variant(episodeID, variant string) (StreamVariant, bool) {
	ep, ok := s.Episode(episodeID)
	if !ok || len(ep.Variants) == 0 {
		return StreamVariant{}, false
	}
	if variant == "" {
		for _, v := range ep.Variants {
			if strings.EqualFold(v.Variant, "regular") {
				return v, true
			}
		}
		return ep.Variants[0], true
	}
	for _, v := range ep.Variants {
		if strings.EqualFold(v.Variant, variant) {
			return v, true
		}
	}
	return StreamVariant{}, false
}

// Stats returns the loaded episode count and snapshot load timestamp.
func (s *Store) Stats() (episodes int, loadedAt time.Time) {
	snap := s.snap.Load()
	if snap == nil {
		return 0, time.Time{}
	}
	return len(snap.episodes), snap.loadedAt
}

// Loaded reports whether a catalog snapshot has been loaded.
func (s *Store) Loaded() bool {
	return s.snap.Load() != nil
}

func matchesCatalogItem(item CatalogItem, needle string) bool {
	if strings.Contains(strings.ToLower(item.Name), needle) ||
		strings.Contains(strings.ToLower(item.ID), needle) ||
		strings.Contains(strings.ToLower(item.Description), needle) {
		return true
	}
	for _, g := range item.Genres {
		if strings.Contains(strings.ToLower(g), needle) {
			return true
		}
	}
	return false
}

func hasExactGenre(item CatalogItem, genre string) bool {
	for _, g := range item.Genres {
		if strings.EqualFold(strings.TrimSpace(g), genre) {
			return true
		}
	}
	return false
}
