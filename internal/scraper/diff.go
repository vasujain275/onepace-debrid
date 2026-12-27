package scraper

import (
	"fmt"
	"strings"

	"github.com/vasujain275/onepace-debrid/internal/catalog"
)

// DiffExtra provides supplemental scrape counts for ComputeDiff.
type DiffExtra struct {
	Unreleased        int
	KaiCount          int
	PixeldrainCovered int
	SubtitlesCount    int
}

// ScrapeDiff summarizes catalog changes and coverage metrics for a scrape run.
type ScrapeDiff struct {
	Added             int `json:"added"`
	Replaced          int `json:"replaced"`
	Removed           int `json:"removed"`
	ExtendedAdded     int `json:"extendedAdded"`
	Unreleased        int `json:"unreleased"`
	KaiCount          int `json:"kaiCount"`
	PixeldrainCovered int `json:"pixeldrainCovered"`
	SubtitlesCount    int `json:"subtitlesCount"`
}

// String formats a human-readable single-line summary of the scrape diff.
func (d ScrapeDiff) String() string {
	return fmt.Sprintf(
		"added=%d replaced=%d removed=%d extendedAdded=%d unreleased=%d kai=%d pixeldrain=%d subtitles=%d",
		d.Added, d.Replaced, d.Removed, d.ExtendedAdded, d.Unreleased, d.KaiCount, d.PixeldrainCovered, d.SubtitlesCount,
	)
}

// ComputeDiff compares prev and curr episode maps along with catalog videos
// and extraStats to produce a semantic ScrapeDiff.
func ComputeDiff(prev, curr map[string]catalog.EpisodeEntry, videos []catalog.Video, extraStats DiffExtra) ScrapeDiff {
	var diff ScrapeDiff

	for id, curEp := range curr {
		prevEp, existed := prev[id]
		if !existed {
			diff.Added++
			if hasExtendedVariant(curEp) {
				diff.ExtendedAdded++
			}
			continue
		}
		if variantsHashChanged(prevEp.Variants, curEp.Variants) {
			diff.Replaced++
		}
		if hasExtendedVariant(curEp) && !hasExtendedVariant(prevEp) {
			diff.ExtendedAdded++
		}
	}

	for id := range prev {
		if _, exists := curr[id]; !exists {
			diff.Removed++
		}
	}

	unreleasedFromVideos := 0
	for _, v := range videos {
		if v.Unreleased {
			unreleasedFromVideos++
		}
	}
	diff.Unreleased = max(unreleasedFromVideos, extraStats.Unreleased)

	kaiFromCurr := 0
	pdFromCurr := 0
	subPaths := make(map[string]struct{})
	for _, ep := range curr {
		isKai := false
		for _, v := range ep.Variants {
			if strings.EqualFold(strings.TrimSpace(v.Source), "kai") {
				isKai = true
			}
			if strings.TrimSpace(v.PixeldrainID) != "" {
				pdFromCurr++
			}
			for _, sub := range v.Subtitles {
				if p := strings.TrimSpace(sub.Path); p != "" {
					subPaths[p] = struct{}{}
				}
			}
		}
		if isKai {
			kaiFromCurr++
		}
	}

	diff.KaiCount = max(kaiFromCurr, extraStats.KaiCount)
	diff.PixeldrainCovered = max(pdFromCurr, extraStats.PixeldrainCovered)
	diff.SubtitlesCount = max(len(subPaths), extraStats.SubtitlesCount)

	return diff
}

func hasExtendedVariant(ep catalog.EpisodeEntry) bool {
	for _, v := range ep.Variants {
		if strings.EqualFold(strings.TrimSpace(v.Variant), "extended") {
			return true
		}
	}
	return false
}

// variantsHashChanged reports whether any shared variant between prev and curr
// changed its InfoHash (or the primary regular InfoHash changed).
func variantsHashChanged(prev, curr []catalog.StreamVariant) bool {
	prevByVar := make(map[string]string, len(prev))
	for _, v := range prev {
		key := strings.ToLower(strings.TrimSpace(v.Variant))
		if key == "" {
			key = "regular"
		}
		if _, exists := prevByVar[key]; !exists {
			prevByVar[key] = strings.ToLower(strings.TrimSpace(v.InfoHash))
		}
	}

	currByVar := make(map[string]string, len(curr))
	for _, v := range curr {
		key := strings.ToLower(strings.TrimSpace(v.Variant))
		if key == "" {
			key = "regular"
		}
		if _, exists := currByVar[key]; !exists {
			currByVar[key] = strings.ToLower(strings.TrimSpace(v.InfoHash))
		}
	}

	for k, prevHash := range prevByVar {
		if curHash, ok := currByVar[k]; ok {
			if curHash != prevHash {
				return true
			}
		} else if k == "regular" && len(currByVar) > 0 {
			// Regular variant removed/replaced by another variant key.
			return true
		}
	}
	return false
}
