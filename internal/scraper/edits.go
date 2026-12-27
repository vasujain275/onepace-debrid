package scraper

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/vasujain275/onepace-debrid/internal/catalog"
)

// EditDefinition declaratively configures a catalog series entry in config/edits.json.
type EditDefinition struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Genre       string   `json:"genre,omitempty"`
	Description string   `json:"description,omitempty"`
	IDPrefix    string   `json:"idPrefix,omitempty"`
	Poster      string   `json:"poster,omitempty"`
	Background  string   `json:"background,omitempty"`
	Logo        string   `json:"logo,omitempty"`
	Genres      []string `json:"genres,omitempty"`
	Enabled     bool     `json:"enabled"`
	Optional    bool     `json:"optional,omitempty"`
	InputFile   string   `json:"inputFile,omitempty"`
}

// EditsConfig is the root schema of config/edits.json.
type EditsConfig struct {
	Edits []EditDefinition `json:"edits"`
}

// SpecialEntry describes a Season 0 special entry or matching rule in config/specials.json.
type SpecialEntry struct {
	ID                 string                  `json:"id"`
	Episode            int                     `json:"episode,omitempty"`
	Title              string                  `json:"title"`
	Overview           string                  `json:"overview,omitempty"`
	AnimeEpisodes      string                  `json:"animeEpisodes,omitempty"`
	Released           string                  `json:"released,omitempty"`
	Thumbnail          string                  `json:"thumbnail,omitempty"`
	MatchArc           string                  `json:"matchArc,omitempty"`
	MatchEpisode       int                     `json:"matchEpisode,omitempty"`
	ShowWithoutStreams bool                    `json:"showWithoutStreams,omitempty"`
	Variants           []catalog.StreamVariant `json:"variants,omitempty"`
}

// CoverStoryEntry describes a chronological arc-integrated cover story in config/specials.json.
type CoverStoryEntry struct {
	ID                 string                  `json:"id"`
	Season             int                     `json:"season,omitempty"`
	Title              string                  `json:"title"`
	Overview           string                  `json:"overview,omitempty"`
	AnimeEpisodes      string                  `json:"animeEpisodes,omitempty"`
	Released           string                  `json:"released,omitempty"`
	Thumbnail          string                  `json:"thumbnail,omitempty"`
	MatchArc           string                  `json:"matchArc,omitempty"`
	MatchEpisode       int                     `json:"matchEpisode,omitempty"`
	ShowWithoutStreams bool                    `json:"showWithoutStreams,omitempty"`
	Variants           []catalog.StreamVariant `json:"variants,omitempty"`
}

// SpecialsConfig is the root schema of config/specials.json.
type SpecialsConfig struct {
	Specials     []SpecialEntry    `json:"specials"`
	CoverStories []CoverStoryEntry `json:"coverStories"`
}

// OptionalEditEpisode represents one episode entry inside an optional edit dataset file.
type OptionalEditEpisode struct {
	ID            string                  `json:"id"`
	Season        int                     `json:"season"`
	Episode       int                     `json:"episode"`
	Arc           string                  `json:"arc,omitempty"`
	Title         string                  `json:"title"`
	Overview      string                  `json:"overview,omitempty"`
	Released      string                  `json:"released,omitempty"`
	Thumbnail     string                  `json:"thumbnail,omitempty"`
	AnimeEpisodes string                  `json:"animeEpisodes,omitempty"`
	MangaChapters string                  `json:"mangaChapters,omitempty"`
	Variants      []catalog.StreamVariant `json:"variants"`
}

// OptionalEditDataset is the schema of an optional edit input file under DATA_DIR.
type OptionalEditDataset struct {
	Meta     catalog.Meta          `json:"meta,omitempty"`
	Videos   []catalog.Video       `json:"videos,omitempty"`
	Episodes []OptionalEditEpisode `json:"episodes"`
}

func defaultEditsConfig() *EditsConfig {
	return &EditsConfig{
		Edits: []EditDefinition{defaultOnePaceEditDefinition()},
	}
}

func defaultOnePaceEditDefinition() EditDefinition {
	return EditDefinition{
		ID:          "onepace",
		Name:        "One Pace",
		Genre:       "One Pace",
		Description: "One Pace is a fan project that recuts the One Piece anime in an endeavor to bring it more in line with the pacing of the original manga by Eiichiro Oda. The team accomplishes this by removing filler scenes not present in the source material. This process requires meticulous editing and quality control to ensure seamless music and transitions.",
		Poster:      "https://image.tmdb.org/t/p/original/kuOOvNZWcUWmkftvmoiWEHk0Fsk.jpg",
		Background:  "https://wallpaperaccess.com/full/1188345.png",
		Logo:        "https://onepace-data.191227.xyz/assets/one-pace-logo.svg",
		Genres:      []string{"One Pace", "Animation", "Fantasy", "Comedy", "Adventure", "Action"},
		Enabled:     true,
		Optional:    false,
	}
}

// LoadEditsConfig reads and parses config/edits.json.
func LoadEditsConfig(path string) (*EditsConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read edits config %s: %w", path, err)
	}
	var cfg EditsConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse edits config %s: %w", path, err)
	}
	seen := make(map[string]bool, len(cfg.Edits))
	for i, ed := range cfg.Edits {
		if !catalog.IsValidSeriesID(ed.ID) {
			return nil, fmt.Errorf("parse edits config %s: invalid series id %q at index %d", path, ed.ID, i)
		}
		if seen[ed.ID] {
			return nil, fmt.Errorf("parse edits config %s: duplicate series id %q at index %d", path, ed.ID, i)
		}
		seen[ed.ID] = true
	}
	return &cfg, nil
}

// LoadSpecialsConfig reads and parses config/specials.json.
func LoadSpecialsConfig(path string) (*SpecialsConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read specials config %s: %w", path, err)
	}
	var cfg SpecialsConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse specials config %s: %w", path, err)
	}
	return &cfg, nil
}

// ApplySpecialsAndCoverStories tags/moves matched specials into Season 0,
// tags or interleaves configured cover stories chronologically inside their
// target season with a "[Cover Story] " title prefix, and returns videos sorted
// by (Season, Episode).
func ApplySpecialsAndCoverStories(videos []catalog.Video, episodes map[string]catalog.EpisodeEntry, cfg *SpecialsConfig) []catalog.Video {
	out := slices.Clone(videos)
	if cfg == nil {
		sortVideos(out)
		return out
	}

	videoIdxByID := make(map[string]int, len(out))
	maxEpBySeason := make(map[int]int)
	usedSeason0Eps := make(map[int]bool)
	for i, v := range out {
		videoIdxByID[v.ID] = i
		if v.Episode > maxEpBySeason[v.Season] {
			maxEpBySeason[v.Season] = v.Episode
		}
		if v.Season == 0 && v.Episode > 0 {
			usedSeason0Eps[v.Episode] = true
		}
	}

	nextSeason0Ep := func(preferred int) int {
		if preferred > 0 && !usedSeason0Eps[preferred] {
			usedSeason0Eps[preferred] = true
			return preferred
		}
		n := 1
		for usedSeason0Eps[n] {
			n++
		}
		usedSeason0Eps[n] = true
		return n
	}

	findMatchedEpisode := func(matchArc string, matchEp int) (string, bool) {
		arc := strings.TrimSpace(matchArc)
		if arc == "" || matchEp <= 0 || len(episodes) == 0 {
			return "", false
		}
		var matched []string
		for id, ep := range episodes {
			if ep.EffectiveSeriesID() != "onepace" {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(ep.Arc), arc) && ep.Episode == matchEp {
				matched = append(matched, id)
			}
		}
		if len(matched) == 0 {
			return "", false
		}
		slices.Sort(matched)
		return matched[0], true
	}

	for _, sp := range cfg.Specials {
		if matchedID, ok := findMatchedEpisode(sp.MatchArc, sp.MatchEpisode); ok {
			if idx, hasVid := videoIdxByID[matchedID]; hasVid {
				out[idx].IsSpecial = true
				out[idx].Season = 0
				out[idx].Episode = nextSeason0Ep(sp.Episode)
				if out[idx].Title == "" && sp.Title != "" {
					out[idx].Title = sp.Title
				}
				if out[idx].Overview == "" && sp.Overview != "" {
					out[idx].Overview = sp.Overview
				}
				if out[idx].Thumbnail == "" && sp.Thumbnail != "" {
					out[idx].Thumbnail = sp.Thumbnail
				}
				if out[idx].Released == "" && sp.Released != "" {
					out[idx].Released = sp.Released
				}
				continue
			}
		}

		if len(sp.Variants) == 0 && !sp.ShowWithoutStreams {
			continue
		}

		epNum := nextSeason0Ep(sp.Episode)
		id := strings.TrimSpace(sp.ID)
		if id == "" {
			id = fmt.Sprintf("SPEC_%d", epNum)
		}
		if _, exists := videoIdxByID[id]; exists {
			continue
		}

		if len(sp.Variants) > 0 && episodes != nil {
			if _, exists := episodes[id]; exists {
				continue
			}
			variants := normalizeEditVariants(sp.Variants, "onepace")
			episodes[id] = catalog.EpisodeEntry{
				ID:            id,
				SeriesID:      "onepace",
				Season:        0,
				Episode:       epNum,
				Arc:           "Specials",
				Title:         sp.Title,
				AnimeEpisodes: sp.AnimeEpisodes,
				Variants:      variants,
			}
		}

		videoIdxByID[id] = len(out)
		out = append(out, catalog.Video{
			Season:     0,
			Episode:    epNum,
			ID:         id,
			Title:      sp.Title,
			Overview:   sp.Overview,
			Released:   sp.Released,
			Thumbnail:  sp.Thumbnail,
			IsSpecial:  true,
			Unreleased: len(sp.Variants) == 0,
		})
	}

	for _, cs := range cfg.CoverStories {
		if matchedID, ok := findMatchedEpisode(cs.MatchArc, cs.MatchEpisode); ok {
			if idx, hasVid := videoIdxByID[matchedID]; hasVid {
				out[idx].IsCoverStory = true
				baseTitle := out[idx].Title
				if strings.TrimSpace(baseTitle) == "" {
					baseTitle = cs.Title
				}
				out[idx].Title = prefixCoverStoryTitle(baseTitle)
				if out[idx].Overview == "" && cs.Overview != "" {
					out[idx].Overview = cs.Overview
				}
				if out[idx].Thumbnail == "" && cs.Thumbnail != "" {
					out[idx].Thumbnail = cs.Thumbnail
				}
				if out[idx].Released == "" && cs.Released != "" {
					out[idx].Released = cs.Released
				}
				if cs.Season > 0 && cs.Season != out[idx].Season {
					maxEpBySeason[cs.Season]++
					out[idx].Season = cs.Season
					out[idx].Episode = maxEpBySeason[cs.Season]
				}
				continue
			}
		}

		if len(cs.Variants) == 0 && !cs.ShowWithoutStreams {
			continue
		}
		if cs.Season <= 0 {
			continue
		}

		maxEpBySeason[cs.Season]++
		epNum := maxEpBySeason[cs.Season]
		id := strings.TrimSpace(cs.ID)
		if id == "" {
			id = fmt.Sprintf("COV_%d_%d", cs.Season, epNum)
		}
		if _, exists := videoIdxByID[id]; exists {
			continue
		}

		title := prefixCoverStoryTitle(cs.Title)
		if len(cs.Variants) > 0 && episodes != nil {
			if _, exists := episodes[id]; exists {
				continue
			}
			variants := normalizeEditVariants(cs.Variants, "onepace")
			arcName := strings.TrimSpace(cs.MatchArc)
			if arcName == "" {
				arcName = "Cover Stories"
			}
			episodes[id] = catalog.EpisodeEntry{
				ID:            id,
				SeriesID:      "onepace",
				Season:        cs.Season,
				Episode:       epNum,
				Arc:           arcName,
				Title:         title,
				AnimeEpisodes: cs.AnimeEpisodes,
				Variants:      variants,
			}
		}

		videoIdxByID[id] = len(out)
		out = append(out, catalog.Video{
			Season:       cs.Season,
			Episode:      epNum,
			ID:           id,
			Title:        title,
			Overview:     cs.Overview,
			Released:     cs.Released,
			Thumbnail:    cs.Thumbnail,
			IsCoverStory: true,
			Unreleased:   len(cs.Variants) == 0,
		})
	}

	sortVideos(out)
	return out
}

// LoadOptionalEdit loads an optional additional edit dataset from
// <dataDir>/<def.InputFile>. If the file does not exist (or the edit is disabled
// or has no InputFile), it returns (nil, nil, false, nil) without failing the scrape.
func LoadOptionalEdit(dataDir string, def EditDefinition) (*catalog.MetaResponse, map[string]catalog.EpisodeEntry, bool, error) {
	if !def.Enabled || strings.TrimSpace(def.InputFile) == "" {
		return nil, nil, false, nil
	}
	if !catalog.IsValidSeriesID(def.ID) {
		return nil, nil, false, fmt.Errorf("invalid edit series id %q", def.ID)
	}

	cleanInput := filepath.Clean(filepath.FromSlash(strings.TrimSpace(def.InputFile)))
	if filepath.IsAbs(cleanInput) || cleanInput == ".." || strings.HasPrefix(cleanInput, ".."+string(filepath.Separator)) {
		return nil, nil, false, fmt.Errorf("unsafe inputFile %q for edit %q", def.InputFile, def.ID)
	}

	fullPath := filepath.Join(dataDir, cleanInput)
	raw, err := os.ReadFile(fullPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil, false, nil
		}
		return nil, nil, false, fmt.Errorf("read optional edit %s (%s): %w", def.ID, fullPath, err)
	}

	var ds OptionalEditDataset
	if err := json.Unmarshal(raw, &ds); err != nil {
		return nil, nil, false, fmt.Errorf("parse optional edit %s (%s): %w", def.ID, fullPath, err)
	}

	eps := make(map[string]catalog.EpisodeEntry, len(ds.Episodes))
	derivedVideos := make([]catalog.Video, 0, len(ds.Episodes))
	for _, ep := range ds.Episodes {
		epID := strings.TrimSpace(ep.ID)
		if epID == "" {
			return nil, nil, false, fmt.Errorf("optional edit %s has episode with empty id", def.ID)
		}
		if _, dup := eps[epID]; dup {
			return nil, nil, false, fmt.Errorf("duplicate episode id %q in edit %q", epID, def.ID)
		}
		variants := normalizeEditVariants(ep.Variants, def.ID)
		eps[epID] = catalog.EpisodeEntry{
			ID:            epID,
			SeriesID:      def.ID,
			Season:        ep.Season,
			Episode:       ep.Episode,
			Arc:           ep.Arc,
			Title:         ep.Title,
			AnimeEpisodes: ep.AnimeEpisodes,
			MangaChapters: ep.MangaChapters,
			Variants:      variants,
		}
		derivedVideos = append(derivedVideos, catalog.Video{
			Season:     ep.Season,
			Episode:    ep.Episode,
			ID:         epID,
			Title:      ep.Title,
			Overview:   ep.Overview,
			Released:   ep.Released,
			Thumbnail:  ep.Thumbnail,
			Unreleased: len(variants) == 0,
		})
	}

	meta := ds.Meta
	if meta.ID == "" {
		meta.ID = def.ID
	} else if meta.ID != def.ID {
		return nil, nil, false, fmt.Errorf("optional edit %s meta.id %q does not match definition id %q", def.ID, meta.ID, def.ID)
	}
	if meta.Type == "" {
		meta.Type = "series"
	}
	if meta.Name == "" {
		meta.Name = def.Name
	}
	if meta.Description == "" {
		meta.Description = def.Description
	}
	if meta.Poster == "" {
		meta.Poster = def.Poster
	}
	if meta.Background == "" {
		meta.Background = def.Background
	}
	if meta.Logo == "" {
		meta.Logo = def.Logo
	}
	if len(meta.Genres) == 0 {
		meta.Genres = effectiveEditGenres(def, nil)
	}
	if len(meta.Videos) == 0 {
		if len(ds.Videos) > 0 {
			meta.Videos = slices.Clone(ds.Videos)
		} else {
			sortVideos(derivedVideos)
			meta.Videos = derivedVideos
		}
	}
	if meta.Videos == nil {
		meta.Videos = []catalog.Video{}
	}

	return &catalog.MetaResponse{Meta: meta}, eps, true, nil
}

// BuildSeriesCatalog constructs catalog/series/seriesCatalog.json dynamically
// from enabled edit definitions that have built metadata (always including onepace
// when present in availableMeta).
func BuildSeriesCatalog(edits []EditDefinition, availableMeta map[string]*catalog.MetaResponse) *catalog.CatalogResponse {
	metas := make([]catalog.CatalogItem, 0, len(availableMeta))
	seen := make(map[string]bool, len(availableMeta))

	for _, def := range edits {
		if !def.Enabled {
			continue
		}
		m, ok := availableMeta[def.ID]
		if !ok || m == nil {
			continue
		}
		metas = append(metas, catalogItemFromEdit(def, m))
		seen[def.ID] = true
	}

	if !seen["onepace"] {
		if m, ok := availableMeta["onepace"]; ok && m != nil {
			metas = append([]catalog.CatalogItem{catalogItemFromEdit(defaultOnePaceEditDefinition(), m)}, metas...)
			seen["onepace"] = true
		}
	}

	var extraIDs []string
	for id, m := range availableMeta {
		if !seen[id] && m != nil {
			extraIDs = append(extraIDs, id)
		}
	}
	slices.Sort(extraIDs)
	for _, id := range extraIDs {
		m := availableMeta[id]
		metas = append(metas, catalogItemFromEdit(EditDefinition{ID: id, Name: m.Meta.Name}, m))
	}

	return &catalog.CatalogResponse{Metas: metas}
}

func catalogItemFromEdit(def EditDefinition, m *catalog.MetaResponse) catalog.CatalogItem {
	typ := strings.TrimSpace(m.Meta.Type)
	if typ == "" {
		typ = "series"
	}
	name := strings.TrimSpace(def.Name)
	if name == "" {
		name = m.Meta.Name
	}
	poster := strings.TrimSpace(def.Poster)
	if poster == "" {
		poster = m.Meta.Poster
	}
	desc := strings.TrimSpace(def.Description)
	if desc == "" {
		desc = m.Meta.Description
	}
	return catalog.CatalogItem{
		Type:        typ,
		ID:          def.ID,
		Name:        name,
		Poster:      poster,
		Description: desc,
		Genres:      effectiveEditGenres(def, m.Meta.Genres),
	}
}

func effectiveEditGenres(def EditDefinition, fallback []string) []string {
	seen := make(map[string]struct{})
	var out []string
	add := func(g string) {
		g = strings.TrimSpace(g)
		if g == "" {
			return
		}
		key := strings.ToLower(g)
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, g)
	}
	add(def.Genre)
	for _, g := range def.Genres {
		add(g)
	}
	if len(def.Genres) == 0 {
		for _, g := range fallback {
			add(g)
		}
	}
	return out
}

func normalizeEditVariants(in []catalog.StreamVariant, defaultSource string) []catalog.StreamVariant {
	if len(in) == 0 {
		return nil
	}
	out := make([]catalog.StreamVariant, len(in))
	copy(out, in)
	for i := range out {
		if strings.TrimSpace(out[i].Variant) == "" {
			out[i].Variant = "regular"
		}
		if strings.TrimSpace(out[i].Source) == "" {
			out[i].Source = defaultSource
		}
	}
	return out
}

func prefixCoverStoryTitle(title string) string {
	t := strings.TrimSpace(title)
	if t == "" {
		return "[Cover Story]"
	}
	if strings.HasPrefix(t, "[Cover Story] ") || t == "[Cover Story]" {
		return t
	}
	return "[Cover Story] " + t
}

func sortVideos(videos []catalog.Video) {
	sort.SliceStable(videos, func(i, j int) bool {
		if videos[i].Season != videos[j].Season {
			return videos[i].Season < videos[j].Season
		}
		return videos[i].Episode < videos[j].Episode
	})
}
