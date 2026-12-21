package scraper

import (
	"reflect"
	"strings"
	"testing"
)

func TestGetCoveredAnimeEpisodes(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		want    []int
		wantErr string
	}{
		{name: "empty", raw: "", want: nil},
		{name: "single", raw: "18", want: []int{18}},
		{name: "range", raw: "4-8", want: []int{4, 5, 6, 7, 8}},
		{name: "comma space and no space", raw: "1-3, 19,504", want: []int{1, 2, 3, 19, 504}},
		{name: "dedupes overlap", raw: "1-3, 2-4", want: []int{1, 2, 3, 4}},
		{name: "ep prefix intro and newlines", raw: "Ep. 1-2 (Intro),\nEp. 5\n", want: []int{1, 2, 5}},
		{name: "nbsp and narrow nbsp normalized", raw: "Ep.\u00a092-93,\u00a094\u202f(Intro)", want: []int{92, 93, 94}},
		{
			name: "all six specials skipped",
			raw:  "Episode of Nami, Episode of Luffy, Episode of Merry, Episode of Sabo, Episode of East Blue, Episode of Sky Island, 10",
			want: []int{10},
		},
		{
			name: "movies skipped",
			raw:  "Strong World (movie 10), Film Z (movie 12), 20",
			want: []int{20},
		},
		{
			name:    "inverted range",
			raw:     "10-5",
			wantErr: "unknown anime episode range: 10-5",
		},
		{
			name:    "unknown token",
			raw:     "1-2, OVA 3",
			wantErr: "unknown anime episode range: OVA 3",
		},
		{
			name:    "zero episode rejected",
			raw:     "0",
			wantErr: "unknown anime episode range: 0",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := GetCoveredAnimeEpisodes(tc.raw)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("expected error containing %q, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestLoadKaiDataset(t *testing.T) {
	ds, err := LoadKaiDataset("../../config/kai.json")
	if err != nil {
		t.Fatalf("LoadKaiDataset failed: %v", err)
	}
	if ds.InfoHash == "" {
		t.Fatal("expected non-empty InfoHash")
	}
	if len(ds.Episodes) != 83 {
		t.Fatalf("expected 83 episodes, got %d", len(ds.Episodes))
	}

	foundPlaceholder := false
	for _, ep := range ds.Episodes {
		if ep.Title == "Natural Born King" {
			foundPlaceholder = true
			if ep.AnimeEpisodes != "" {
				t.Fatalf("expected Natural Born King placeholder to have empty AnimeEpisodes, got %q", ep.AnimeEpisodes)
			}
		}
	}
	if !foundPlaceholder {
		t.Fatal("expected placeholder episode 'Natural Born King' in kai.json")
	}
}

func TestLoadArcPrefixes(t *testing.T) {
	prefixes, err := LoadArcPrefixes("../../config/arcs.json")
	if err != nil {
		t.Fatalf("LoadArcPrefixes failed: %v", err)
	}
	if len(prefixes) != 37 {
		t.Fatalf("expected 37 arc prefixes, got %d", len(prefixes))
	}
	if got := prefixes["Romance Dawn"]; got != "RO" {
		t.Fatalf("expected Romance Dawn -> RO, got %q", got)
	}
}
