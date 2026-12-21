package scraper

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// KaiEpisode describes one episode entry in config/kai.json.
// Some entries (e.g. "Natural Born King") are title-only placeholders; callers
// preserve the slice index as fileIdx.
type KaiEpisode struct {
	Arc           string `json:"arc"`
	Title         string `json:"title"`
	Thumbnail     string `json:"thumbnail,omitempty"`
	AnimeEpisodes string `json:"anime_episodes,omitempty"`
	Released      string `json:"released,omitempty"`
}

// KaiDataset represents the root schema of config/kai.json.
type KaiDataset struct {
	InfoHash string       `json:"infoHash"`
	Episodes []KaiEpisode `json:"episodes"`
}

var (
	nbspReplacer = strings.NewReplacer("\u00a0", " ", "\u202f", " ")
	epPreStripRe = regexp.MustCompile(`Ep\.\s*| \(Intro\)|\n`)
	epSplitRe    = regexp.MustCompile(`, ?`)
	epSingleRe   = regexp.MustCompile(`^[1-9]\d*$`)
	epRangeRe    = regexp.MustCompile(`^[1-9]\d*-[1-9]\d*$`)
	epSpecialRe  = regexp.MustCompile(`^Episode of (Nami|Luffy|Merry|Sabo|East Blue|Sky Island)$`)
	epMovieRe    = regexp.MustCompile(`^.+ \(movie \d+\)$`)
)

// LoadKaiDataset reads and parses a kai.json dataset file.
func LoadKaiDataset(path string) (*KaiDataset, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read kai dataset %s: %w", path, err)
	}
	var ds KaiDataset
	if err := json.Unmarshal(data, &ds); err != nil {
		return nil, fmt.Errorf("parse kai dataset %s: %w", path, err)
	}
	return &ds, nil
}

// LoadArcPrefixes reads and parses an arcs.json arc-title-to-prefix map.
func LoadArcPrefixes(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read arc prefixes %s: %w", path, err)
	}
	var prefixes map[string]string
	if err := json.Unmarshal(data, &prefixes); err != nil {
		return nil, fmt.Errorf("parse arc prefixes %s: %w", path, err)
	}
	return prefixes, nil
}

// GetCoveredAnimeEpisodes parses an anime episode specification string into a
// deduplicated slice of covered anime episode numbers, matching legacy
// scripts/utils.ts verbatim.
func GetCoveredAnimeEpisodes(raw string) ([]int, error) {
	cleaned := epPreStripRe.ReplaceAllString(nbspReplacer.Replace(raw), "")
	tokens := epSplitRe.Split(cleaned, -1)

	seen := make(map[int]bool)
	var episodes []int
	add := func(ep int) {
		if !seen[ep] {
			seen[ep] = true
			episodes = append(episodes, ep)
		}
	}

	for _, tok := range tokens {
		if tok == "" {
			continue
		}
		switch {
		case epSingleRe.MatchString(tok):
			ep, err := strconv.Atoi(tok)
			if err != nil {
				return nil, fmt.Errorf("unknown anime episode range: %s", tok)
			}
			add(ep)
		case epRangeRe.MatchString(tok):
			var minEp, maxEp int
			_, err := fmt.Sscanf(tok, "%d-%d", &minEp, &maxEp)
			if err != nil || minEp > maxEp {
				return nil, fmt.Errorf("unknown anime episode range: %s", tok)
			}
			for ep := minEp; ep <= maxEp; ep++ {
				add(ep)
			}
		case epSpecialRe.MatchString(tok):
			// Skip known specials.
		case epMovieRe.MatchString(tok):
			// Skip known movies.
		default:
			return nil, fmt.Errorf("unknown anime episode range: %s", tok)
		}
	}

	return episodes, nil
}
