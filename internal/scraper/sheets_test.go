package scraper

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestFetchEpisodes_HappyPath(t *testing.T) {
	const testKey = "super-secret-sheets-key"

	var (
		mu             sync.Mutex
		capturedRanges []string
		sawFields      bool
		sawGridData    bool
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("key") != testKey {
			t.Errorf("expected key query param, got %q", q.Get("key"))
		}
		if q.Get("includeGridData") != "true" {
			t.Errorf("expected includeGridData=true, got %q", q.Get("includeGridData"))
		}
		if q.Get("fields") != sheetsGridFields {
			t.Errorf("expected fields=%q, got %q", sheetsGridFields, q.Get("fields"))
		}

		mu.Lock()
		sawFields = q.Get("fields") == sheetsGridFields
		sawGridData = q.Get("includeGridData") == "true"
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/" + EpisodesSpreadsheetID:
			ranges := q["ranges"]
			if len(ranges) == 1 && ranges[0] == "B2:B" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"sheets": []any{
						map[string]any{
							"data": []any{
								map[string]any{
									"rowData": []any{
										map[string]any{"values": []any{map[string]any{"formattedValue": "Romance Dawn (WIP)", "hyperlink": "https://docs.google.com/spreadsheets/d/x#gid=1"}}},
										map[string]any{"values": []any{map[string]any{"formattedValue": "Upcoming Arc"}}},
										map[string]any{"values": []any{map[string]any{"formattedValue": "O'Brien's Arc (TBR)", "hyperlink": "https://docs.google.com/spreadsheets/d/x#gid=2"}}},
									},
								},
							},
						},
					},
				})
				return
			}

			mu.Lock()
			capturedRanges = append([]string(nil), ranges...)
			mu.Unlock()

			_ = json.NewEncoder(w).Encode(map[string]any{
				"sheets": []any{
					map[string]any{
						"data": []any{
							map[string]any{
								"rowData": []any{
									// Row 0 -> Episode 1 (regular, has description override)
									map[string]any{"values": []any{
										map[string]any{"formattedValue": "Sheet Ep 1"},
										map[string]any{},
										map[string]any{"formattedValue": "1"},
										map[string]any{"formattedValue": "2024-01-15"},
										map[string]any{},
										map[string]any{"formattedValue": "AABBCCDD", "hyperlink": "https://nyaa.si/view/1001"},
									}},
									// Row 1 -> Episode 2 (plain-text CRC32 only, no hyperlink -> kept!)
									map[string]any{"values": []any{
										map[string]any{"formattedValue": "Plain Text CRC"},
										map[string]any{},
										map[string]any{"formattedValue": "2"},
										map[string]any{"formattedValue": "2024-01-16"},
										map[string]any{},
										map[string]any{"formattedValue": "11223344"},
									}},
									// Row 2 -> Episode 3 ((G8) -> skipped, preserving row index)
									map[string]any{"values": []any{
										map[string]any{"formattedValue": "Filler (G8)"},
										map[string]any{},
										map[string]any{"formattedValue": "3"},
										map[string]any{"formattedValue": "2024-01-17"},
										map[string]any{},
										map[string]any{"formattedValue": "55667788", "hyperlink": "https://nyaa.si/view/1003"},
									}},
									// Row 3 -> Episode 4 (no description -> fallback to sheet title)
									map[string]any{"values": []any{
										map[string]any{"formattedValue": "Ep 4 Sheet Title"},
										map[string]any{},
										map[string]any{"formattedValue": "4-5"},
										map[string]any{"formattedValue": "January 20, 2024"},
										map[string]any{},
										map[string]any{"formattedValue": "DEADBEEF", "hyperlink": "https://nyaa.si/view/1004"},
									}},
									// Row 4 -> Episode 5 (both CRC32 and hyperlink empty -> skipped)
									map[string]any{"values": []any{
										map[string]any{"formattedValue": "Empty Torrent Cell"},
										map[string]any{},
										map[string]any{"formattedValue": "6"},
										map[string]any{"formattedValue": "2024-01-21"},
										map[string]any{},
										map[string]any{},
									}},
								},
							},
						},
					},
					map[string]any{
						"data": []any{
							map[string]any{
								"rowData": []any{
									map[string]any{"values": []any{
										map[string]any{"formattedValue": "Special Ep 1"},
										map[string]any{},
										map[string]any{"formattedValue": "10"},
										map[string]any{"formattedValue": "not-a-date"},
										map[string]any{},
										map[string]any{"formattedValue": "CAFEBABE", "hyperlink": "https://nyaa.si/view/2001"},
									}},
								},
							},
						},
					},
				},
			})

		case "/" + DescriptionsSpreadsheetID:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"sheets": []any{
					map[string]any{
						"data": []any{
							map[string]any{
								"rowData": []any{
									map[string]any{"values": []any{
										map[string]any{"formattedValue": ""},
										map[string]any{"formattedValue": "1"},
										map[string]any{"formattedValue": "Ignored"},
										map[string]any{"formattedValue": "Ignored"},
									}},
									map[string]any{"values": []any{
										map[string]any{"formattedValue": "Romance Dawn"},
										map[string]any{"formattedValue": "bad"},
										map[string]any{"formattedValue": "Ignored"},
										map[string]any{"formattedValue": "Ignored"},
									}},
									map[string]any{"values": []any{
										map[string]any{"formattedValue": "Romance Dawn"},
										map[string]any{"formattedValue": "1"},
										map[string]any{"formattedValue": "The Dawn of Adventure"},
										map[string]any{"formattedValue": "Luffy sets sail."},
									}},
								},
							},
						},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := NewSheetsClient(testKey)
	client.BaseURL = srv.URL

	episodes, err := client.FetchEpisodes(context.Background())
	if err != nil {
		t.Fatalf("FetchEpisodes returned unexpected error: %v", err)
	}
	if !sawFields || !sawGridData {
		t.Fatalf("expected includeGridData and fields query params on all requests")
	}

	wantRanges := []string{"'Romance Dawn'!B2:G", "'O''Brien''s Arc'!B2:G"}
	if len(capturedRanges) != len(wantRanges) {
		t.Fatalf("capturedRanges = %v, want %v", capturedRanges, wantRanges)
	}
	for i := range wantRanges {
		if capturedRanges[i] != wantRanges[i] {
			t.Fatalf("capturedRanges[%d] = %q, want %q", i, capturedRanges[i], wantRanges[i])
		}
	}

	if len(episodes) != 4 {
		t.Fatalf("got %d episodes, want 4: %+v", len(episodes), episodes)
	}

	ep1 := episodes[0]
	if ep1.Arc != "Romance Dawn" || ep1.Number != 1 || ep1.Title != "The Dawn of Adventure" ||
		ep1.Overview != "Luffy sets sail." || ep1.AnimeEpisodes != "1" ||
		!ep1.ReleaseDate.Equal(time.Date(2024, 1, 15, 0, 0, 0, 0, time.UTC)) ||
		ep1.Download.CRC32 != "AABBCCDD" || ep1.Download.NyaaURL != "https://nyaa.si/view/1001" {
		t.Errorf("unexpected ep1: %+v", ep1)
	}

	ep2 := episodes[1]
	if ep2.Arc != "Romance Dawn" || ep2.Number != 2 || ep2.Title != "Plain Text CRC" ||
		ep2.Download.CRC32 != "11223344" || ep2.Download.NyaaURL != "" {
		t.Errorf("unexpected ep2 (plain-text CRC32): %+v", ep2)
	}

	ep4 := episodes[2]
	if ep4.Arc != "Romance Dawn" || ep4.Number != 4 || ep4.Title != "Ep 4 Sheet Title" ||
		ep4.Overview != "" || ep4.AnimeEpisodes != "4-5" ||
		!ep4.ReleaseDate.Equal(time.Date(2024, 1, 20, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("unexpected ep4: %+v", ep4)
	}

	epSpec := episodes[3]
	if epSpec.Arc != "O'Brien's Arc" || epSpec.Number != 1 || !epSpec.ReleaseDate.IsZero() {
		t.Errorf("unexpected special arc episode: %+v", epSpec)
	}
}

func TestParseArcEpisodes_PlainTextCRC32Normalization(t *testing.T) {
	resp := &sheetsResponse{
		Sheets: []sheetData{
			{
				Properties: sheetProperties{Title: "Alabasta"},
				Data: []gridData{
					{
						RowData: []rowData{
							{Values: []cellData{
								{FormattedValue: "Ep 1"},
								{},
								{FormattedValue: "92-93"},
								{FormattedValue: "2024-05-01"},
								{},
								{FormattedValue: "  deadbeef  "},
							}},
							{Values: []cellData{
								{FormattedValue: "Ep 2 empty"},
								{},
								{FormattedValue: "94"},
								{FormattedValue: "2024-05-02"},
								{},
								{FormattedValue: "   ", Hyperlink: ""},
							}},
							{Values: []cellData{
								{FormattedValue: "Ep 3 link only"},
								{},
								{FormattedValue: "95"},
								{FormattedValue: "2024-05-03"},
								{},
								{FormattedValue: "", Hyperlink: "https://nyaa.si/view/3003"},
							}},
						},
					},
				},
			},
		},
	}

	eps := parseArcEpisodes([]string{"Alabasta"}, resp, nil)
	if len(eps) != 2 {
		t.Fatalf("got %d episodes, want 2: %+v", len(eps), eps)
	}
	if eps[0].Number != 1 || eps[0].Download.CRC32 != "DEADBEEF" || eps[0].Download.NyaaURL != "" {
		t.Errorf("unexpected eps[0]: %+v", eps[0])
	}
	if eps[1].Number != 3 || eps[1].Download.CRC32 != "" || eps[1].Download.NyaaURL != "https://nyaa.si/view/3003" {
		t.Errorf("unexpected eps[1]: %+v", eps[1])
	}
}

func TestParseArcEpisodes_AlabastaMergesArabastaMeta(t *testing.T) {
	resp := &sheetsResponse{
		Sheets: []sheetData{
			{
				Properties: sheetProperties{Title: "Alabasta"},
				Data: []gridData{
					{
						RowData: []rowData{
							{Values: []cellData{
								{FormattedValue: "Sheet Fallback Title"},
								{},
								{FormattedValue: "92-93"},
								{FormattedValue: "2024-05-01"},
								{},
								{FormattedValue: "DEADBEEF"},
							}},
						},
					},
				},
			},
		},
	}
	meta := map[string]map[int]EpisodeMetadata{
		"Arabasta": {
			1: {
				Arc:      "Arabasta",
				Episode:  1,
				Title:    "The Straw Hats Arrive",
				Overview: "Luffy lands in Nanohana.",
			},
		},
	}

	eps := parseArcEpisodes([]string{"Alabasta"}, resp, meta)
	if len(eps) != 1 {
		t.Fatalf("got %d episodes, want 1", len(eps))
	}
	if eps[0].Title != "The Straw Hats Arrive" || eps[0].Overview != "Luffy lands in Nanohana." {
		t.Errorf("expected Arabasta meta merged, got title=%q overview=%q", eps[0].Title, eps[0].Overview)
	}
}

func TestFetchEpisodes_OutOfOrderSheetsUsePropertiesTitle(t *testing.T) {
	const testKey = "test-key"
	var sawPropertiesTitle atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fields := r.URL.Query().Get("fields")
		if strings.Contains(fields, "properties.title") {
			sawPropertiesTitle.Store(true)
		} else {
			t.Errorf("expected fields to contain properties.title, got %q", fields)
		}

		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/" + EpisodesSpreadsheetID:
			ranges := r.URL.Query()["ranges"]
			if len(ranges) == 1 && ranges[0] == "B2:B" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"sheets": []any{
						map[string]any{"data": []any{map[string]any{"rowData": []any{
							map[string]any{"values": []any{map[string]any{"formattedValue": "Arc Alpha (WIP)", "hyperlink": "https://docs.google.com/x#gid=1"}}},
							map[string]any{"values": []any{map[string]any{"formattedValue": "Arc Beta", "hyperlink": "https://docs.google.com/x#gid=2"}}},
						}}}},
					},
				})
				return
			}
			// Return sheets reversed relative to requested ranges order.
			_ = json.NewEncoder(w).Encode(map[string]any{
				"sheets": []any{
					map[string]any{
						"properties": map[string]any{"title": "Arc Beta"},
						"data": []any{map[string]any{"rowData": []any{
							map[string]any{"values": []any{
								map[string]any{"formattedValue": "Beta Sheet 1"},
								map[string]any{},
								map[string]any{"formattedValue": "10"},
								map[string]any{"formattedValue": "2024-02-01"},
								map[string]any{},
								map[string]any{"formattedValue": "BBBB1111", "hyperlink": "https://nyaa.si/view/2"},
							}},
						}}},
					},
					map[string]any{
						"properties": map[string]any{"title": "Arc Alpha (WIP)"},
						"data": []any{map[string]any{"rowData": []any{
							map[string]any{"values": []any{
								map[string]any{"formattedValue": "Alpha Sheet 1"},
								map[string]any{},
								map[string]any{"formattedValue": "1"},
								map[string]any{"formattedValue": "2024-01-01"},
								map[string]any{},
								map[string]any{"formattedValue": "AAAA1111", "hyperlink": "https://nyaa.si/view/1"},
							}},
						}}},
					},
				},
			})
		case "/" + DescriptionsSpreadsheetID:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"sheets": []any{map[string]any{"data": []any{map[string]any{"rowData": []any{
					map[string]any{"values": []any{
						map[string]any{"formattedValue": "Arc Alpha"},
						map[string]any{"formattedValue": "1"},
						map[string]any{"formattedValue": "Alpha Meta Title"},
						map[string]any{"formattedValue": "Alpha overview"},
					}},
					map[string]any{"values": []any{
						map[string]any{"formattedValue": "Arc Beta"},
						map[string]any{"formattedValue": "1"},
						map[string]any{"formattedValue": "Beta Meta Title"},
						map[string]any{"formattedValue": "Beta overview"},
					}},
				}}}}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := NewSheetsClient(testKey)
	client.BaseURL = srv.URL

	episodes, err := client.FetchEpisodes(context.Background())
	if err != nil {
		t.Fatalf("FetchEpisodes failed: %v", err)
	}
	if !sawPropertiesTitle.Load() {
		t.Fatal("expected request fields to include properties.title")
	}
	if len(episodes) != 2 {
		t.Fatalf("got %d episodes, want 2: %+v", len(episodes), episodes)
	}
	if episodes[0].Arc != "Arc Beta" || episodes[0].Title != "Beta Meta Title" || episodes[0].Overview != "Beta overview" {
		t.Errorf("unexpected episodes[0]: %+v", episodes[0])
	}
	if episodes[1].Arc != "Arc Alpha" || episodes[1].Title != "Alpha Meta Title" || episodes[1].Overview != "Alpha overview" {
		t.Errorf("unexpected episodes[1]: %+v", episodes[1])
	}
}

func TestFetchEpisodes_EmptyAPIKey(t *testing.T) {
	client := NewSheetsClient("")
	if _, err := client.FetchEpisodes(context.Background()); err == nil {
		t.Fatal("expected error for empty APIKey, got nil")
	}
}

func TestFetchEpisodes_ErrorsRedactAPIKey(t *testing.T) {
	const testKey = "LEAK_CHECK_SECRET_KEY_12345"

	cases := []struct {
		name   string
		client func() (*SheetsClient, func())
	}{
		{
			name: "http 500 with echoed key",
			client: func() (*SheetsClient, func()) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.WriteHeader(http.StatusInternalServerError)
					_, _ = w.Write([]byte("boom key=" + testKey + " raw=" + testKey))
				}))
				c := NewSheetsClient(testKey)
				c.BaseURL = srv.URL
				return c, srv.Close
			},
		},
		{
			name: "malformed json",
			client: func() (*SheetsClient, func()) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte("{invalid json"))
				}))
				c := NewSheetsClient(testKey)
				c.BaseURL = srv.URL
				return c, srv.Close
			},
		},
		{
			name: "http client error containing full URL with key",
			client: func() (*SheetsClient, func()) {
				c := NewSheetsClient(testKey)
				c.BaseURL = "https://example.invalid"
				c.HTTPClient = &http.Client{
					CheckRedirect: func(req *http.Request, via []*http.Request) error {
						return errors.New("redirect failed for " + req.URL.String())
					},
					Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
						return nil, errors.New("dial failed for " + req.URL.String())
					}),
				}
				return c, func() {}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client, cleanup := tc.client()
			defer cleanup()

			_, err := client.FetchEpisodes(context.Background())
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if strings.Contains(err.Error(), testKey) {
				t.Fatalf("error leaked API key: %q", err.Error())
			}
		})
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestParseReleaseDate(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want time.Time
	}{
		{name: "empty", raw: "", want: time.Time{}},
		{name: "whitespace", raw: "   ", want: time.Time{}},
		{name: "invalid", raw: "TBD", want: time.Time{}},
		{name: "rfc3339", raw: "2024-03-04T12:30:00Z", want: time.Date(2024, 3, 4, 12, 30, 0, 0, time.UTC)},
		{name: "iso date", raw: "2024-03-04", want: time.Date(2024, 3, 4, 0, 0, 0, 0, time.UTC)},
		{name: "slash iso", raw: "2024/03/04", want: time.Date(2024, 3, 4, 0, 0, 0, 0, time.UTC)},
		{name: "long month", raw: "March 4, 2024", want: time.Date(2024, 3, 4, 0, 0, 0, 0, time.UTC)},
		{name: "short month", raw: "Mar 4, 2024", want: time.Date(2024, 3, 4, 0, 0, 0, 0, time.UTC)},
		{name: "day short month", raw: "4 Mar 2024", want: time.Date(2024, 3, 4, 0, 0, 0, 0, time.UTC)},
		{name: "us padded", raw: "03/04/2024", want: time.Date(2024, 3, 4, 0, 0, 0, 0, time.UTC)},
		{name: "us unpadded", raw: "3/4/2024", want: time.Date(2024, 3, 4, 0, 0, 0, 0, time.UTC)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseReleaseDate(tc.raw)
			if !got.Equal(tc.want) {
				t.Errorf("ParseReleaseDate(%q) = %v, want %v", tc.raw, got, tc.want)
			}
		})
	}
}

func TestParseArcEpisodes_UnreleasedForwardTBAWIP(t *testing.T) {
	resp := &sheetsResponse{
		Sheets: []sheetData{
			{
				Properties: sheetProperties{Title: "Egghead"},
				Data: []gridData{
					{
						RowData: []rowData{
							// Row 0 -> Released episode
							{Values: []cellData{
								{FormattedValue: "Egghead 01"},
								{FormattedValue: "1058-1059"},
								{FormattedValue: "1086-1087"},
								{FormattedValue: "2024-06-01"},
								{},
								{FormattedValue: "AABB1122"},
							}},
							// Row 1 -> Forward with manga + anime -> Unreleased stub
							{Values: []cellData{
								{FormattedValue: "Forward"},
								{FormattedValue: "1060\u20131061"},
								{FormattedValue: "1088-1090"},
								{FormattedValue: "TBA"},
								{},
								{},
							}},
							// Row 2 -> WIP in title and torrent cell -> Unreleased stub
							{Values: []cellData{
								{FormattedValue: "Egghead 03 (WIP)"},
								{FormattedValue: "1062"},
								{},
								{},
								{},
								{FormattedValue: "WIP"},
							}},
							// Row 3 -> Empty download without Forward/TBA/WIP -> still skipped!
							{Values: []cellData{
								{FormattedValue: "Empty Row"},
								{FormattedValue: "1063"},
								{FormattedValue: "1091"},
								{},
								{},
								{},
							}},
							// Row 4 -> (G8) even with TBA -> still skipped!
							{Values: []cellData{
								{FormattedValue: "Filler (G8)"},
								{FormattedValue: "1064"},
								{FormattedValue: "1092"},
								{FormattedValue: "TBA"},
								{},
								{},
							}},
						},
					},
				},
			},
		},
	}

	eps := parseArcEpisodes([]string{"Egghead"}, resp, nil)
	if len(eps) != 3 {
		t.Fatalf("got %d episodes, want 3: %+v", len(eps), eps)
	}
	if eps[0].Unreleased || eps[0].MangaChapters != "1058-1059" {
		t.Fatalf("unexpected eps[0]: %+v", eps[0])
	}
	if !eps[1].Unreleased || eps[1].Number != 2 || eps[1].MangaChapters != "1060-1061" || eps[1].AnimeEpisodes != "1088-1090" {
		t.Fatalf("unexpected eps[1] Forward stub: %+v", eps[1])
	}
	if !eps[2].Unreleased || eps[2].Number != 3 || eps[2].MangaChapters != "1062" || eps[2].AnimeEpisodes != "" {
		t.Fatalf("unexpected eps[2] WIP stub: %+v", eps[2])
	}
}
