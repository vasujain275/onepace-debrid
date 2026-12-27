package catalog

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func writeFixtureFile(t *testing.T, path string, payload any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal %s: %v", path, err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func writeValidFixture(t *testing.T, dir string) {
	t.Helper()
	writeFixtureFile(t, filepath.Join(dir, "catalog", "series", "seriesCatalog.json"), CatalogResponse{
		Metas: []CatalogItem{
			{Type: "series", ID: "onepace", Name: "One Pace", Genres: []string{"Action", "Adventure"}},
			{Type: "series", ID: "other-id", Name: "Special Cut", Genres: []string{"Comedy"}},
		},
	})
	writeFixtureFile(t, filepath.Join(dir, "meta", "series", "onepace.json"), MetaResponse{
		Meta: Meta{
			ID:   "onepace",
			Type: "series",
			Name: "One Pace",
			Videos: []Video{
				{Season: 1, Episode: 1, ID: "onepace:1:1", Title: "Romance Dawn 01"},
				{Season: 1, Episode: 2, ID: "onepace:1:2", Title: "Romance Dawn 02"},
			},
		},
	})
	writeFixtureFile(t, filepath.Join(dir, "data", "index.json"), Index{
		SchemaVersion: 1,
		GeneratedAt:   "2026-01-01T00:00:00Z",
		Episodes: map[string]EpisodeEntry{
			"onepace:1:1": {
				ID:      "onepace:1:1",
				Season:  1,
				Episode: 1,
				Arc:     "Romance Dawn",
				Title:   "Romance Dawn 01",
				Variants: []StreamVariant{
					{Variant: "extended", InfoHash: "ext1", Resolution: "1080p"},
					{Variant: "regular", InfoHash: "reg1", Resolution: "1080p"},
				},
			},
			"onepace:1:2": {
				ID:      "onepace:1:2",
				Season:  1,
				Episode: 2,
				Arc:     "Romance Dawn",
				Title:   "Romance Dawn 02",
				Variants: []StreamVariant{
					{Variant: "extended", InfoHash: "ext2", Resolution: "1080p"},
				},
			},
			"onepace:1:3": {
				ID:      "onepace:1:3",
				Season:  1,
				Episode: 3,
				Arc:     "Romance Dawn",
				Title:   "No Variants",
			},
		},
	})
}

func TestStoreBeforeLoad(t *testing.T) {
	s := NewStore()

	if s.Loaded() {
		t.Fatal("Loaded() = true before Load")
	}
	if count, loadedAt := s.Stats(); count != 0 || !loadedAt.IsZero() {
		t.Fatalf("Stats() = (%d, %v), want (0, zero)", count, loadedAt)
	}
	if cat := s.Catalog(""); cat.Metas == nil || len(cat.Metas) != 0 {
		t.Fatalf("Catalog(\"\") = %#v, want non-nil empty slice", cat.Metas)
	}
	if cat := s.Catalog("pace"); cat.Metas == nil || len(cat.Metas) != 0 {
		t.Fatalf("Catalog(\"pace\") = %#v, want non-nil empty slice", cat.Metas)
	}
	if meta := s.Meta(); meta.Meta.ID != "" || len(meta.Meta.Videos) != 0 {
		t.Fatalf("Meta() = %#v, want zero value", meta)
	}
	if _, ok := s.Episode("onepace:1:1"); ok {
		t.Fatal("Episode() ok = true before Load")
	}
	if _, ok := s.Variant("onepace:1:1", ""); ok {
		t.Fatal("Variant() ok = true before Load")
	}
}

func TestStoreLoadAndReads(t *testing.T) {
	dir := t.TempDir()
	writeValidFixture(t, dir)

	s := NewStore()
	before := time.Now().UTC()
	if err := s.Load(dir); err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if !s.Loaded() {
		t.Fatal("Loaded() = false after Load")
	}
	count, loadedAt := s.Stats()
	if count != 3 {
		t.Fatalf("Stats() episodes = %d, want 3", count)
	}
	if loadedAt.IsZero() || loadedAt.Before(before) {
		t.Fatalf("Stats() loadedAt = %v, want >= %v", loadedAt, before)
	}

	// Catalog returns a fresh slice copy when search is empty.
	all := s.Catalog("")
	if len(all.Metas) != 2 {
		t.Fatalf("Catalog(\"\") len = %d, want 2", len(all.Metas))
	}
	all.Metas[0].Name = "mutated"
	if got := s.Catalog("").Metas[0].Name; got != "One Pace" {
		t.Fatalf("Catalog(\"\") mutated stored name to %q", got)
	}

	// Catalog search matching.
	searchTests := []struct {
		name   string
		query  string
		wantID []string
	}{
		{name: "name case-insensitive", query: "pace", wantID: []string{"onepace"}},
		{name: "id match", query: "OTHER-ID", wantID: []string{"other-id"}},
		{name: "genre match", query: "comedy", wantID: []string{"other-id"}},
		{name: "no match", query: "no-match", wantID: []string{}},
	}
	for _, tc := range searchTests {
		t.Run(tc.name, func(t *testing.T) {
			got := s.Catalog(tc.query)
			if got.Metas == nil {
				t.Fatal("Metas slice is nil, want non-nil")
			}
			if len(got.Metas) != len(tc.wantID) {
				t.Fatalf("got %d items (%#v), want %d", len(got.Metas), got.Metas, len(tc.wantID))
			}
			for i, want := range tc.wantID {
				if got.Metas[i].ID != want {
					t.Fatalf("got[%d].ID = %q, want %q", i, got.Metas[i].ID, want)
				}
			}
		})
	}

	// Meta.
	meta := s.Meta()
	if meta.Meta.ID != "onepace" || len(meta.Meta.Videos) != 2 {
		t.Fatalf("Meta() = %#v, want id=onepace with 2 videos", meta)
	}

	// Episode hit and miss.
	ep, ok := s.Episode("onepace:1:1")
	if !ok || ep.Title != "Romance Dawn 01" {
		t.Fatalf("Episode(hit) = (%#v, %v)", ep, ok)
	}
	if _, ok := s.Episode("missing:1:1"); ok {
		t.Fatal("Episode(miss) ok = true, want false")
	}
	epIDs := s.EpisodeIDs()
	if len(epIDs) != 3 || epIDs[0] != "onepace:1:1" || epIDs[1] != "onepace:1:2" || epIDs[2] != "onepace:1:3" {
		t.Fatalf("EpisodeIDs() = %v", epIDs)
	}

	// Variant lookups.
	variantTests := []struct {
		name     string
		epID     string
		variant  string
		wantHash string
		wantOK   bool
	}{
		{name: "explicit regular", epID: "onepace:1:1", variant: "regular", wantHash: "reg1", wantOK: true},
		{name: "explicit extended", epID: "onepace:1:1", variant: "extended", wantHash: "ext1", wantOK: true},
		{name: "case insensitive", epID: "onepace:1:1", variant: "EXTENDED", wantHash: "ext1", wantOK: true},
		{name: "empty defaults to regular", epID: "onepace:1:1", variant: "", wantHash: "reg1", wantOK: true},
		{name: "empty falls back to first", epID: "onepace:1:2", variant: "", wantHash: "ext2", wantOK: true},
		{name: "missing non-empty variant", epID: "onepace:1:2", variant: "regular", wantOK: false},
		{name: "episode with no variants", epID: "onepace:1:3", variant: "", wantOK: false},
		{name: "missing episode", epID: "missing:1:1", variant: "regular", wantOK: false},
	}
	for _, tc := range variantTests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := s.Variant(tc.epID, tc.variant)
			if ok != tc.wantOK {
				t.Fatalf("Variant(%q, %q) ok = %v, want %v", tc.epID, tc.variant, ok, tc.wantOK)
			}
			if got.InfoHash != tc.wantHash {
				t.Fatalf("Variant(%q, %q) InfoHash = %q, want %q", tc.epID, tc.variant, got.InfoHash, tc.wantHash)
			}
		})
	}
}

func TestStoreFailedReloadPreservesPreviousSnapshot(t *testing.T) {
	goodDir := t.TempDir()
	writeValidFixture(t, goodDir)

	s := NewStore()
	if err := s.Load(goodDir); err != nil {
		t.Fatalf("initial Load() error = %v", err)
	}
	origCount, origLoadedAt := s.Stats()

	cases := []struct {
		name      string
		setup     func(t *testing.T, dir string)
		wantErrIs error
	}{
		{
			name: "missing catalog",
			setup: func(t *testing.T, dir string) {
				writeValidFixture(t, dir)
				if err := os.Remove(filepath.Join(dir, "catalog", "series", "seriesCatalog.json")); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "missing meta",
			setup: func(t *testing.T, dir string) {
				writeValidFixture(t, dir)
				if err := os.Remove(filepath.Join(dir, "meta", "series", "onepace.json")); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "missing index",
			setup: func(t *testing.T, dir string) {
				writeValidFixture(t, dir)
				if err := os.Remove(filepath.Join(dir, "data", "index.json")); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "malformed json",
			setup: func(t *testing.T, dir string) {
				writeValidFixture(t, dir)
				if err := os.WriteFile(filepath.Join(dir, "data", "index.json"), []byte("{bad"), 0o644); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "empty episodes",
			setup: func(t *testing.T, dir string) {
				writeValidFixture(t, dir)
				writeFixtureFile(t, filepath.Join(dir, "data", "index.json"), Index{
					SchemaVersion: 1,
					Episodes:      map[string]EpisodeEntry{},
				})
			},
			wantErrIs: ErrEmptyIndex,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			badDir := t.TempDir()
			tc.setup(t, badDir)

			err := s.Load(badDir)
			if err == nil {
				t.Fatal("Load() error = nil, want error")
			}
			if tc.wantErrIs != nil && !errors.Is(err, tc.wantErrIs) {
				t.Fatalf("Load() error = %v, want errors.Is(%v)", err, tc.wantErrIs)
			}

			gotCount, gotLoadedAt := s.Stats()
			if gotCount != origCount || !gotLoadedAt.Equal(origLoadedAt) {
				t.Fatalf("Stats() changed after failed reload: got (%d, %v), want (%d, %v)", gotCount, gotLoadedAt, origCount, origLoadedAt)
			}
			if ep, ok := s.Episode("onepace:1:1"); !ok || ep.Title != "Romance Dawn 01" {
				t.Fatalf("previous Episode lost after failed reload: (%#v, %v)", ep, ok)
			}
			if len(s.Catalog("").Metas) != 2 {
				t.Fatalf("previous Catalog lost after failed reload: %#v", s.Catalog(""))
			}
			if s.Meta().Meta.ID != "onepace" {
				t.Fatalf("previous Meta lost after failed reload: %#v", s.Meta())
			}
		})
	}
}

func TestStoreConcurrentReadsAndReloads(t *testing.T) {
	dir := t.TempDir()
	writeValidFixture(t, dir)

	s := NewStore()
	if err := s.Load(dir); err != nil {
		t.Fatalf("initial Load() error = %v", err)
	}

	var wg sync.WaitGroup
	done := make(chan struct{})

	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-done:
					return
				default:
					_ = s.Loaded()
					_, _ = s.Stats()
					_ = s.Catalog("pace")
					_ = s.Meta()
					_, _ = s.Episode("onepace:1:1")
					_, _ = s.Variant("onepace:1:1", "")
				}
			}
		}()
	}

	for range 20 {
		if err := s.Load(dir); err != nil {
			t.Errorf("concurrent Load() error = %v", err)
		}
	}
	close(done)
	wg.Wait()
}

func TestStoreLoadBytes(t *testing.T) {
	catJSON := []byte(`{"metas":[{"type":"series","id":"onepace","name":"One Pace"}]}`)
	metaJSON := []byte(`{"meta":{"id":"onepace","type":"series","name":"One Pace","videos":[{"season":1,"episode":1,"id":"onepace:1:1","title":"Ep 1"}]}}`)
	idxJSON := []byte(`{"schemaVersion":1,"generatedAt":"2026-01-01T00:00:00Z","episodes":{"onepace:1:1":{"id":"onepace:1:1","season":1,"episode":1,"title":"Ep 1"}}}`)

	s := NewStore()
	if err := s.LoadBytes(catJSON, metaJSON, idxJSON); err != nil {
		t.Fatalf("LoadBytes() error = %v", err)
	}
	origCount, origLoadedAt := s.Stats()
	if origCount != 1 {
		t.Fatalf("Stats() episodes = %d, want 1", origCount)
	}
	if ep, ok := s.Episode("onepace:1:1"); !ok || ep.Title != "Ep 1" {
		t.Fatalf("Episode() = (%#v, %v), want Ep 1", ep, ok)
	}

	cases := []struct {
		name      string
		cat       []byte
		meta      []byte
		idx       []byte
		wantErrIs error
	}{
		{name: "invalid catalog json", cat: []byte("{bad"), meta: metaJSON, idx: idxJSON},
		{name: "invalid meta json", cat: catJSON, meta: []byte("{bad"), idx: idxJSON},
		{name: "invalid index json", cat: catJSON, meta: metaJSON, idx: []byte("{bad")},
		{
			name:      "empty episodes",
			cat:       catJSON,
			meta:      metaJSON,
			idx:       []byte(`{"schemaVersion":1,"episodes":{}}`),
			wantErrIs: ErrEmptyIndex,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := s.LoadBytes(tc.cat, tc.meta, tc.idx)
			if err == nil {
				t.Fatal("LoadBytes() error = nil, want error")
			}
			if tc.wantErrIs != nil && !errors.Is(err, tc.wantErrIs) {
				t.Fatalf("LoadBytes() error = %v, want errors.Is(%v)", err, tc.wantErrIs)
			}
			gotCount, gotLoadedAt := s.Stats()
			if gotCount != origCount || !gotLoadedAt.Equal(origLoadedAt) {
				t.Fatalf("Stats() changed: got (%d, %v), want (%d, %v)", gotCount, gotLoadedAt, origCount, origLoadedAt)
			}
			if ep, ok := s.Episode("onepace:1:1"); !ok || ep.Title != "Ep 1" {
				t.Fatalf("previous snapshot lost: (%#v, %v)", ep, ok)
			}
		})
	}
}

func TestStoreMultiSeriesAndCatalogFiltered(t *testing.T) {
	dir := t.TempDir()
	writeValidFixture(t, dir)

	// Override seriesCatalog.json with multi-genre entries and add muhnpace + onigashima meta files.
	writeFixtureFile(t, filepath.Join(dir, "catalog", "series", "seriesCatalog.json"), CatalogResponse{
		Metas: []CatalogItem{
			{Type: "series", ID: "onepace", Name: "One Pace", Description: "Main manga cut", Genres: []string{"One Pace", "Action"}},
			{Type: "series", ID: "muhnpace", Name: "Muhn Pace", Description: "English dub cut", Genres: []string{"Alternative Edits", "Action"}},
			{Type: "series", ID: "onigashima", Name: "Onigashima Paced", Description: "Focused Wano raid", Genres: []string{"Alternative Edits"}},
		},
	})
	writeFixtureFile(t, filepath.Join(dir, "meta", "series", "muhnpace.json"), MetaResponse{
		Meta: Meta{
			ID:     "muhnpace",
			Type:   "series",
			Name:   "Muhn Pace",
			Videos: []Video{{Season: 1, Episode: 1, ID: "MUHN_1", Title: "Muhn Ep 1"}},
		},
	})
	writeFixtureFile(t, filepath.Join(dir, "meta", "series", "onigashima.json"), MetaResponse{
		Meta: Meta{
			ID:     "onigashima",
			Type:   "series",
			Name:   "Onigashima Paced",
			Videos: []Video{{Season: 1, Episode: 1, ID: "ONIG_1", Title: "Onigashima 1"}},
		},
	})

	s := NewStore()
	if got := s.SeriesIDs(); got != nil {
		t.Fatalf("SeriesIDs() before load = %v, want nil", got)
	}
	if _, ok := s.MetaByID("onepace"); ok {
		t.Fatal("MetaByID() before load = true, want false")
	}

	if err := s.Load(dir); err != nil {
		t.Fatalf("Load() multi-series error = %v", err)
	}

	wantSeries := []string{"muhnpace", "onepace", "onigashima"}
	gotSeries := s.SeriesIDs()
	if len(gotSeries) != len(wantSeries) {
		t.Fatalf("SeriesIDs() = %v, want %v", gotSeries, wantSeries)
	}
	for i := range wantSeries {
		if gotSeries[i] != wantSeries[i] {
			t.Fatalf("SeriesIDs()[%d] = %q, want %q", i, gotSeries[i], wantSeries[i])
		}
	}

	if m, ok := s.MetaByID("muhnpace"); !ok || m.Meta.ID != "muhnpace" || len(m.Meta.Videos) != 1 {
		t.Fatalf("MetaByID(muhnpace) = (%#v, %v)", m, ok)
	}
	if m, ok := s.MetaByID("onepace"); !ok || m.Meta.ID != "onepace" {
		t.Fatalf("MetaByID(onepace) = (%#v, %v)", m, ok)
	}
	if _, ok := s.MetaByID("unknown"); ok {
		t.Fatal("MetaByID(unknown) = true, want false")
	}

	// CatalogFiltered: exact case-insensitive genre match + substring search.
	alt := s.CatalogFiltered("", "alternative edits")
	if len(alt.Metas) != 2 || alt.Metas[0].ID != "muhnpace" || alt.Metas[1].ID != "onigashima" {
		t.Fatalf("CatalogFiltered(\"\", \"alternative edits\") = %+v", alt.Metas)
	}
	combined := s.CatalogFiltered("raid", "Alternative Edits")
	if len(combined.Metas) != 1 || combined.Metas[0].ID != "onigashima" {
		t.Fatalf("CatalogFiltered(\"raid\", \"Alternative Edits\") = %+v", combined.Metas)
	}
	partialGenre := s.CatalogFiltered("", "Alternative")
	if len(partialGenre.Metas) != 0 {
		t.Fatalf("partial genre should not match exact genre filter, got %+v", partialGenre.Metas)
	}

	// Corrupt extra meta JSON must fail Load and preserve previous valid snapshot.
	if err := os.WriteFile(filepath.Join(dir, "meta", "series", "muhnpace.json"), []byte("{bad-json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.Load(dir); err == nil {
		t.Fatal("Load() with invalid extra meta succeeded, want error")
	}
	if m, ok := s.MetaByID("muhnpace"); !ok || m.Meta.Name != "Muhn Pace" {
		t.Fatalf("previous multi-series snapshot lost after failed reload: (%#v, %v)", m, ok)
	}

	// LoadBytesMulti requires onepace meta.
	catJSON := []byte(`{"metas":[{"type":"series","id":"muhnpace","name":"Muhn Pace"}]}`)
	idxJSON := []byte(`{"schemaVersion":1,"episodes":{"MUHN_1":{"id":"MUHN_1","seriesId":"muhnpace","season":1,"episode":1,"title":"Ep 1"}}}`)
	err := s.LoadBytesMulti(catJSON, map[string][]byte{
		"muhnpace": []byte(`{"meta":{"id":"muhnpace","type":"series","name":"Muhn Pace","videos":[]}}`),
	}, idxJSON)
	if !errors.Is(err, ErrMissingOnePaceMeta) {
		t.Fatalf("LoadBytesMulti without onepace error = %v, want ErrMissingOnePaceMeta", err)
	}

	// MetaByID rejects invalid series IDs.
	for _, badID := range []string{"", "../etc", "bad/id", "bad.id"} {
		if _, ok := s.MetaByID(badID); ok {
			t.Fatalf("MetaByID(%q) = true, want false", badID)
		}
	}
}
