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
)

type snapshot struct {
	catalog    CatalogResponse
	meta       MetaResponse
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

// Load reads catalog, meta, and index JSON files from dataDir, validates the
// index is non-empty, and atomically swaps the in-memory snapshot. If any step
// fails, the previous snapshot remains untouched.
func (s *Store) Load(dataDir string) error {
	catPath := filepath.Join(dataDir, "catalog", "series", "seriesCatalog.json")
	catBytes, err := os.ReadFile(catPath)
	if err != nil {
		return fmt.Errorf("catalog: read %s: %w", catPath, err)
	}
	metaPath := filepath.Join(dataDir, "meta", "series", "onepace.json")
	metaBytes, err := os.ReadFile(metaPath)
	if err != nil {
		return fmt.Errorf("catalog: read %s: %w", metaPath, err)
	}
	idxPath := filepath.Join(dataDir, "data", "index.json")
	idxBytes, err := os.ReadFile(idxPath)
	if err != nil {
		return fmt.Errorf("catalog: read %s: %w", idxPath, err)
	}
	return s.LoadBytes(catBytes, metaBytes, idxBytes)
}

// LoadBytes decodes catalog, meta, and index JSON payloads, validates the index
// is non-empty, and atomically swaps the in-memory snapshot. If any step fails,
// the previous snapshot remains untouched.
func (s *Store) LoadBytes(catalogJSON, metaJSON, indexJSON []byte) error {
	var cat CatalogResponse
	if err := json.Unmarshal(catalogJSON, &cat); err != nil {
		return fmt.Errorf("catalog: decode catalog: %w", err)
	}
	if cat.Metas == nil {
		cat.Metas = []CatalogItem{}
	}

	var meta MetaResponse
	if err := json.Unmarshal(metaJSON, &meta); err != nil {
		return fmt.Errorf("catalog: decode meta: %w", err)
	}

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
		meta:       meta,
		episodes:   episodes,
		episodeIDs: episodeIDs,
		loadedAt:   time.Now().UTC(),
	})
	return nil
}

// Catalog returns a fresh, non-nil Metas slice. When search is non-empty, it
// performs a case-insensitive substring match against ID, Name, and Genres.
func (s *Store) Catalog(search string) CatalogResponse {
	snap := s.snap.Load()
	if snap == nil {
		return CatalogResponse{Metas: []CatalogItem{}}
	}
	if search == "" {
		out := make([]CatalogItem, len(snap.catalog.Metas))
		copy(out, snap.catalog.Metas)
		return CatalogResponse{Metas: out}
	}

	needle := strings.ToLower(search)
	out := []CatalogItem{}
	for _, item := range snap.catalog.Metas {
		if matchesCatalogItem(item, needle) {
			out = append(out, item)
		}
	}
	return CatalogResponse{Metas: out}
}

// Meta returns the loaded series metadata. Returned slices are backed by the
// immutable snapshot and must be treated as read-only.
func (s *Store) Meta() MetaResponse {
	snap := s.snap.Load()
	if snap == nil {
		return MetaResponse{}
	}
	return snap.meta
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
		strings.Contains(strings.ToLower(item.ID), needle) {
		return true
	}
	for _, g := range item.Genres {
		if strings.Contains(strings.ToLower(g), needle) {
			return true
		}
	}
	return false
}
