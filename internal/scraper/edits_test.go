package scraper

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/vasujain275/onepace-debrid/internal/catalog"
)

func TestLoadRepoEditsAndSpecialsConfigs(t *testing.T) {
	editsCfg, err := LoadEditsConfig(filepath.Join("..", "..", "config", "edits.json"))
	if err != nil {
		t.Fatalf("LoadEditsConfig(repo) error = %v", err)
	}
	if len(editsCfg.Edits) < 4 {
		t.Fatalf("expected at least 4 edits, got %d", len(editsCfg.Edits))
	}
	var ids []string
	for _, ed := range editsCfg.Edits {
		ids = append(ids, ed.ID)
		if !ed.Enabled {
			t.Fatalf("expected edit %q enabled", ed.ID)
		}
	}
	for _, want := range []string{"onepace", "muhnpace", "onigashima", "kumashaved"} {
		if !slices.Contains(ids, want) {
			t.Fatalf("missing edit %q in config/edits.json: %v", want, ids)
		}
	}

	specialsCfg, err := LoadSpecialsConfig(filepath.Join("..", "..", "config", "specials.json"))
	if err != nil {
		t.Fatalf("LoadSpecialsConfig(repo) error = %v", err)
	}
	if len(specialsCfg.Specials) == 0 || len(specialsCfg.CoverStories) == 0 {
		t.Fatalf("expected specials and coverStories in config/specials.json")
	}
	for _, sp := range specialsCfg.Specials {
		if len(sp.Variants) > 0 {
			t.Fatalf("config/specials.json should not contain hardcoded variants/hashes on %q", sp.ID)
		}
	}
	for _, cs := range specialsCfg.CoverStories {
		if len(cs.Variants) > 0 {
			t.Fatalf("config/specials.json should not contain hardcoded variants/hashes on %q", cs.ID)
		}
	}
}

func TestApplySpecialsAndCoverStories(t *testing.T) {
	videos := []catalog.Video{
		{Season: 1, Episode: 1, ID: "RO_1", Title: "Romance Dawn 01"},
		{Season: 1, Episode: 2, ID: "RO_2", Title: "Romance Dawn 02"},
		{Season: 7, Episode: 1, ID: "BUGGYS_CREW_1", Title: "Buggy's Crew"},
		{Season: 37, Episode: 1, ID: "SP_1", Title: "Episode 0"},
	}
	episodes := map[string]catalog.EpisodeEntry{
		"RO_1": {ID: "RO_1", Season: 1, Episode: 1, Arc: "Romance Dawn", Title: "Romance Dawn 01"},
		"RO_2": {ID: "RO_2", Season: 1, Episode: 2, Arc: "Romance Dawn", Title: "Romance Dawn 02"},
		"BUGGYS_CREW_1": {
			ID: "BUGGYS_CREW_1", Season: 7, Episode: 1, Arc: "The Adventures of Buggy's Crew", Title: "Buggy's Crew",
			Variants: []catalog.StreamVariant{{Variant: "regular", Source: "onepace", InfoHash: "1111111111111111111111111111111111111111"}},
		},
		"SP_1": {
			ID: "SP_1", Season: 37, Episode: 1, Arc: "Specials", Title: "Episode 0",
			Variants: []catalog.StreamVariant{{Variant: "regular", Source: "onepace", InfoHash: "2222222222222222222222222222222222222222"}},
		},
	}

	cfg := &SpecialsConfig{
		Specials: []SpecialEntry{
			{ID: "SPEC_1", Episode: 1, MatchArc: "Specials", MatchEpisode: 1, Overview: "Matched special"},
			{
				ID: "SPEC_2", Episode: 2, Title: "Standalone Special", Overview: "Has variant",
				Variants: []catalog.StreamVariant{{InfoHash: "3333333333333333333333333333333333333333"}},
			},
			{ID: "SPEC_GHOST", Episode: 3, Title: "Ghost Special", ShowWithoutStreams: false},
			{ID: "SPEC_UNREL", Episode: 4, Title: "Unreleased Special", ShowWithoutStreams: true},
		},
		CoverStories: []CoverStoryEntry{
			{ID: "COV_BUGGY", MatchArc: "The Adventures of Buggy's Crew", MatchEpisode: 1, Overview: "Matched cover story"},
			{
				ID: "COV_1", Season: 1, Title: "Koby-Meppo Diary", Overview: "Interleaved in season 1",
				Variants: []catalog.StreamVariant{{InfoHash: "4444444444444444444444444444444444444444"}},
			},
			{ID: "COV_GHOST", Season: 2, Title: "Ghost Cover Story", ShowWithoutStreams: false},
		},
	}

	got := ApplySpecialsAndCoverStories(videos, episodes, cfg)

	// Expect SP_1 (Season 0 Ep 1), SPEC_2 (Season 0 Ep 2), SPEC_UNREL (Season 0 Ep 4),
	// RO_1 (S1E1), RO_2 (S1E2), COV_1 (S1E3), BUGGYS_CREW_1 (S7E1).
	// Ghost entries must be absent.
	wantOrder := []string{"SP_1", "SPEC_2", "SPEC_UNREL", "RO_1", "RO_2", "COV_1", "BUGGYS_CREW_1"}
	if len(got) != len(wantOrder) {
		t.Fatalf("len(videos) = %d, want %d: %+v", len(got), len(wantOrder), got)
	}
	for i, wantID := range wantOrder {
		if got[i].ID != wantID {
			t.Fatalf("videos[%d].ID = %q, want %q (all=%+v)", i, got[i].ID, wantID, got)
		}
	}

	if !got[0].IsSpecial || got[0].Season != 0 || got[0].Overview != "Matched special" {
		t.Fatalf("matched special SP_1 = %+v", got[0])
	}
	if !got[1].IsSpecial || got[1].Season != 0 || got[1].Unreleased {
		t.Fatalf("standalone special SPEC_2 = %+v", got[1])
	}
	if !got[2].IsSpecial || !got[2].Unreleased {
		t.Fatalf("unreleased special SPEC_UNREL = %+v", got[2])
	}
	if got[5].Season != 1 || got[5].Episode != 3 || !got[5].IsCoverStory || got[5].Title != "[Cover Story] Koby-Meppo Diary" {
		t.Fatalf("interleaved cover story COV_1 = %+v", got[5])
	}
	if !got[6].IsCoverStory || got[6].Title != "[Cover Story] Buggy's Crew" || got[6].Overview != "Matched cover story" {
		t.Fatalf("matched cover story BUGGYS_CREW_1 = %+v", got[6])
	}
	if _, ok := episodes["SPEC_2"]; !ok {
		t.Fatalf("expected SPEC_2 added to episodes map")
	}
	if _, ok := episodes["COV_1"]; !ok {
		t.Fatalf("expected COV_1 added to episodes map")
	}
}

func TestLoadOptionalEditAndBuildSeriesCatalog(t *testing.T) {
	dataDir := t.TempDir()
	def := EditDefinition{
		ID:          "muhnpace",
		Name:        "Muhn Pace",
		Genre:       "Alternative Edits",
		Description: "English dub cut",
		IDPrefix:    "MUHN",
		Poster:      "https://example.invalid/poster.jpg",
		Genres:      []string{"Alternative Edits", "Action"},
		Enabled:     true,
		Optional:    true,
		InputFile:   "edits/muhnpace.json",
	}

	// Absent file -> found=false, err=nil.
	if meta, eps, found, err := LoadOptionalEdit(dataDir, def); err != nil || found || meta != nil || eps != nil {
		t.Fatalf("absent LoadOptionalEdit = (%v, %v, %v, %v), want (nil, nil, false, nil)", meta, eps, found, err)
	}

	// Unsafe traversal path rejected.
	badDef := def
	badDef.InputFile = "../escape.json"
	if _, _, _, err := LoadOptionalEdit(dataDir, badDef); err == nil {
		t.Fatal("expected error for unsafe inputFile")
	}

	// Present dataset loads and stamps SeriesID + builds SeriesCatalog.
	editPath := filepath.Join(dataDir, "edits", "muhnpace.json")
	if err := os.MkdirAll(filepath.Dir(editPath), 0o755); err != nil {
		t.Fatal(err)
	}
	dataset := `{
  "episodes": [
    {
      "id": "MUHN_1",
      "season": 1,
      "episode": 1,
      "arc": "Romance Dawn",
      "title": "Muhn Romance Dawn 01",
      "variants": [
        {
          "infoHash": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
          "fileIdx": 0,
          "fileName": "[Muhn Pace] 01.mkv",
          "resolution": "1080p"
        }
      ]
    }
  ]
}`
	if err := os.WriteFile(editPath, []byte(dataset), 0o644); err != nil {
		t.Fatal(err)
	}

	meta, eps, found, err := LoadOptionalEdit(dataDir, def)
	if err != nil || !found {
		t.Fatalf("LoadOptionalEdit = (found=%v, err=%v), want (true, nil)", found, err)
	}
	if meta.Meta.ID != "muhnpace" || meta.Meta.Name != "Muhn Pace" || len(meta.Meta.Videos) != 1 {
		t.Fatalf("unexpected edit meta: %+v", meta.Meta)
	}
	ep, ok := eps["MUHN_1"]
	if !ok || ep.SeriesID != "muhnpace" || ep.Variants[0].Source != "muhnpace" || ep.Variants[0].Variant != "regular" {
		t.Fatalf("unexpected episode entry: %+v", ep)
	}

	onePaceMeta := buildSeriesMeta(nil)
	cat := BuildSeriesCatalog([]EditDefinition{defaultOnePaceEditDefinition(), def}, map[string]*catalog.MetaResponse{
		"onepace":  &onePaceMeta,
		"muhnpace": meta,
	})
	if len(cat.Metas) != 2 || cat.Metas[0].ID != "onepace" || cat.Metas[1].ID != "muhnpace" {
		t.Fatalf("BuildSeriesCatalog = %+v", cat.Metas)
	}
	if cat.Metas[1].Description != "English dub cut" {
		t.Fatalf("expected catalog item description, got %q", cat.Metas[1].Description)
	}
}

func TestLoadEditsConfigRejectsDuplicateIDAndMetaIDMismatch(t *testing.T) {
	dir := t.TempDir()
	editsPath := filepath.Join(dir, "edits.json")
	if err := os.WriteFile(editsPath, []byte(`{
  "edits": [
    {"id": "onepace", "name": "One Pace", "enabled": true},
    {"id": "onepace", "name": "Duplicate", "enabled": true}
  ]
}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadEditsConfig(editsPath); err == nil {
		t.Fatal("expected duplicate series id error from LoadEditsConfig")
	}

	editInput := filepath.Join(dir, "edits", "muhnpace.json")
	if err := os.MkdirAll(filepath.Dir(editInput), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(editInput, []byte(`{
  "meta": {"id": "wrong-id", "name": "Wrong"},
  "episodes": []
}`), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, _, err := LoadOptionalEdit(dir, EditDefinition{
		ID:        "muhnpace",
		Name:      "Muhn Pace",
		Enabled:   true,
		InputFile: "edits/muhnpace.json",
	})
	if err == nil {
		t.Fatal("expected meta.id mismatch error from LoadOptionalEdit")
	}
}
