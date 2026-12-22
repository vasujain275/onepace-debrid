package scraper

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestTVMazeClientFetchThumbnails(t *testing.T) {
	if DefaultTVMazeEpisodesURL != "https://api.tvmaze.com/shows/1505/episodes" {
		t.Fatalf("DefaultTVMazeEpisodesURL = %q, want anime show 1505 URL", DefaultTVMazeEpisodesURL)
	}

	tests := []struct {
		name     string
		status   int
		body     string
		want     map[int]string
		wantWarn bool
	}{
		{
			name:   "happy path prefers original falls back to medium skips null and empty",
			status: http.StatusOK,
			body: `[
				{"image":{"medium":"https://static.tvmaze.com/m/1.jpg","original":"https://static.tvmaze.com/o/1.jpg"}},
				{"image":{"medium":"https://static.tvmaze.com/m/2.jpg","original":""}},
				{"image":null},
				{"image":{"medium":"  ","original":"  "}},
				{"image":{"original":"https://static.tvmaze.com/o/5.jpg"}}
			]`,
			want: map[int]string{
				1: "https://static.tvmaze.com/o/1.jpg",
				2: "https://static.tvmaze.com/m/2.jpg",
				5: "https://static.tvmaze.com/o/5.jpg",
			},
		},
		{
			name:     "http 500 returns empty non-nil map",
			status:   http.StatusInternalServerError,
			body:     "boom",
			want:     map[int]string{},
			wantWarn: true,
		},
		{
			name:     "malformed json returns empty non-nil map",
			status:   http.StatusOK,
			body:     `[{"image":`,
			want:     map[int]string{},
			wantWarn: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			var logBuf bytes.Buffer
			client := NewTVMazeClient(srv.URL, slog.New(slog.NewTextHandler(&logBuf, nil)))

			got := client.FetchThumbnails(context.Background())
			if got == nil {
				t.Fatal("expected non-nil map")
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("FetchThumbnails() = %v, want %v", got, tc.want)
			}
			if tc.wantWarn && !strings.Contains(logBuf.String(), "tvmaze thumbnails unavailable; continuing without thumbnails") {
				t.Fatalf("expected warning log, got %q", logBuf.String())
			}
			if !tc.wantWarn && logBuf.Len() != 0 {
				t.Fatalf("expected no warnings, got %q", logBuf.String())
			}
		})
	}
}
