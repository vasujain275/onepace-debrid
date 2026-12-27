package torbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/vasujain275/onepace-debrid/internal/debrid"
)

func assertNoSecretLeak(t *testing.T, err error, apiKey string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error, got nil")
	}
	msg := err.Error()
	if strings.Contains(msg, apiKey) {
		t.Fatalf("error leaked raw API key: %q", msg)
	}
	if esc := url.QueryEscape(apiKey); esc != apiKey && strings.Contains(msg, esc) {
		t.Fatalf("error leaked URL-escaped API key: %q", msg)
	}
	if esc := url.PathEscape(apiKey); esc != apiKey && strings.Contains(msg, esc) {
		t.Fatalf("error leaked path-escaped API key: %q", msg)
	}
}

func TestNewClient(t *testing.T) {
	c := NewClient("")
	if c.BaseURL != DefaultBaseURL {
		t.Fatalf("BaseURL = %q, want %q", c.BaseURL, DefaultBaseURL)
	}
	if c.Name() != "torbox" {
		t.Fatalf("Name() = %q, want %q", c.Name(), "torbox")
	}
	if c.Code() != "TB" {
		t.Fatalf("Code() = %q, want %q", c.Code(), "TB")
	}
	if c.HTTPClient == nil || c.HTTPClient.Timeout != defaultTimeout {
		t.Fatalf("unexpected default HTTPClient: %+v", c.HTTPClient)
	}

	c2 := NewClient("https://example.test/api///")
	if c2.BaseURL != "https://example.test/api" {
		t.Fatalf("BaseURL = %q, want %q", c2.BaseURL, "https://example.test/api")
	}
}

func TestVerifyKey(t *testing.T) {
	const testKey = "tb+secret/key=123"

	tests := []struct {
		name       string
		apiKey     string
		status     int
		body       string
		wantErr    error
		wantAnyErr bool
	}{
		{
			name:   "200 OK",
			apiKey: testKey,
			status: http.StatusOK,
			body:   `{"success":true,"data":{"id":42}}`,
		},
		{
			name:    "401 unauthorized",
			apiKey:  testKey,
			status:  http.StatusUnauthorized,
			body:    `{"success":false,"error":"AUTH_ERROR"}`,
			wantErr: debrid.ErrUnauthorized,
		},
		{
			name:    "403 forbidden",
			apiKey:  testKey,
			status:  http.StatusForbidden,
			body:    `{"success":false,"error":"FORBIDDEN"}`,
			wantErr: debrid.ErrUnauthorized,
		},
		{
			name:    "429 rate limited",
			apiKey:  testKey,
			status:  http.StatusTooManyRequests,
			body:    `{"success":false,"error":"RATE_LIMIT"}`,
			wantErr: debrid.ErrRateLimited,
		},
		{
			name:    "509 quota exceeded",
			apiKey:  testKey,
			status:  509,
			body:    `{"success":false,"error":"QUOTA"}`,
			wantErr: debrid.ErrQuotaExceeded,
		},
		{
			name:    "empty key",
			apiKey:  "   ",
			wantErr: debrid.ErrUnauthorized,
		},
		{
			name:       "200 success false",
			apiKey:     testKey,
			status:     http.StatusOK,
			body:       `{"success":false,"error":"INVALID","detail":"bad key ` + testKey + `"}`,
			wantAnyErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var called bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
				if r.Method != http.MethodGet || r.URL.Path != "/user/me" {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
				if got := r.Header.Get("Authorization"); got != "Bearer "+testKey {
					t.Errorf("Authorization = %q, want %q", got, "Bearer "+testKey)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			err := NewClient(srv.URL).VerifyKey(context.Background(), tc.apiKey)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
				assertNoSecretLeak(t, err, testKey)
				if strings.TrimSpace(tc.apiKey) == "" && called {
					t.Fatalf("server should not be called for empty apiKey")
				}
				return
			}
			if tc.wantAnyErr {
				assertNoSecretLeak(t, err, testKey)
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if !called {
				t.Fatalf("expected server call")
			}
		})
	}
}

func TestVerifyKeyRetriesTransient503(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"success":true,"data":{"id":1}}`))
	}))
	defer srv.Close()

	if err := NewClient(srv.URL).VerifyKey(context.Background(), "tb_key"); err != nil {
		t.Fatalf("VerifyKey err: %v", err)
	}
	if attempts.Load() != 2 {
		t.Fatalf("attempts = %d, want 2", attempts.Load())
	}
}

func TestCheckCachedBatchingAndNormalization(t *testing.T) {
	const testKey = "tb_key_batch"
	var batches []int
	var reqCount atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := reqCount.Add(1)
		if r.URL.Path != "/torrents/checkcached" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		if r.URL.Query().Get("format") != "object" {
			t.Errorf("format = %q, want object", r.URL.Query().Get("format"))
		}
		if r.URL.Query().Get("list_files") != "true" {
			t.Errorf("list_files = %q, want true", r.URL.Query().Get("list_files"))
		}
		rawHashes := strings.Split(r.URL.Query().Get("hash"), ",")
		batches = append(batches, len(rawHashes))
		if n == 1 {
			data := map[string]any{
				strings.ToUpper(rawHashes[0]): map[string]any{"name": "cached"},
				rawHashes[1]:                  nil,
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": data})
			return
		}
		_, _ = w.Write([]byte(`{"success":true,"data":null}`))
	}))
	defer srv.Close()

	hashes := make([]string, 0, 208)
	for i := range 205 {
		h := fmt.Sprintf("%040x", i+1)
		if i%2 == 0 {
			h = strings.ToUpper(h)
		}
		hashes = append(hashes, h)
	}
	// Duplicates and blank entries should be ignored.
	hashes = append(hashes, hashes[0], "  ", strings.ToUpper(hashes[10]))

	got, err := NewClient(srv.URL).CheckCached(context.Background(), testKey, hashes)
	if err != nil {
		t.Fatalf("CheckCached error: %v", err)
	}
	if len(batches) != 3 || batches[0] != 100 || batches[1] != 100 || batches[2] != 5 {
		t.Fatalf("batches = %v, want [100 100 5]", batches)
	}
	if len(got) != 205 {
		t.Fatalf("len(got) = %d, want 205", len(got))
	}
	h0 := fmt.Sprintf("%040x", 1)
	h1 := fmt.Sprintf("%040x", 2)
	h205 := fmt.Sprintf("%040x", 205)
	if !got[h0].Cached || got[h0].InfoHash != h0 {
		t.Fatalf("got[%s] = %+v, want cached true", h0, got[h0])
	}
	if got[h1].Cached {
		t.Fatalf("got[%s] = %+v, want cached false", h1, got[h1])
	}
	if got[h205].Cached {
		t.Fatalf("got[%s] = %+v, want cached false", h205, got[h205])
	}
}

func TestCheckCachedEmptyArrayAndMixedObject(t *testing.T) {
	tests := []struct {
		name       string
		data       string
		wantCached map[string]bool
	}{
		{
			name:       "empty array",
			data:       `[]`,
			wantCached: map[string]bool{"aaa": false, "bbb": false},
		},
		{
			name:       "null data",
			data:       `null`,
			wantCached: map[string]bool{"aaa": false, "bbb": false},
		},
		{
			name:       "mixed object",
			data:       `{"AAA":{"files":[]},"bbb":null}`,
			wantCached: map[string]bool{"aaa": true, "bbb": false},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`{"success":true,"data":` + tc.data + `}`))
			}))
			defer srv.Close()

			got, err := NewClient(srv.URL).CheckCached(context.Background(), "key", []string{"AAA", "bbb"})
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			for h, want := range tc.wantCached {
				if got[h].Cached != want {
					t.Errorf("hash %s cached = %v, want %v", h, got[h].Cached, want)
				}
			}
		})
	}
}

func TestListTorrents(t *testing.T) {
	t.Run("array with files and short_name fallback", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/torrents/mylist" || r.URL.RawQuery != "" {
				t.Errorf("unexpected request: %s", r.URL.String())
			}
			_, _ = w.Write([]byte(`{
				"success": true,
				"data": [
					{
						"id": 101,
						"hash": "ABCDEF",
						"name": "One Pace",
						"size": 1234,
						"progress": 1.0,
						"download_state": "completed",
						"cached": true,
						"files": [
							{"id": 1, "name": "ep1.mkv", "short_name": "short1.mkv", "size": 700, "mimetype": "video/x-matroska"},
							{"id": 2, "name": "", "short_name": "ep2.mkv", "size": 534, "mimetype": "video/x-matroska"}
						]
					}
				]
			}`))
		}))
		defer srv.Close()

		got, err := NewClient(srv.URL).ListTorrents(context.Background(), "key")
		if err != nil {
			t.Fatalf("ListTorrents error: %v", err)
		}
		if len(got) != 1 || got[0].ID != "101" || got[0].Hash != "abcdef" || !got[0].Cached || got[0].Status != debrid.StatusReady {
			t.Fatalf("unexpected result: %+v", got)
		}
		if len(got[0].Files) != 2 || got[0].Files[0].ID != "1" || got[0].Files[0].Name != "ep1.mkv" || got[0].Files[1].Name != "ep2.mkv" {
			t.Fatalf("unexpected files: %+v", got[0].Files)
		}
	})

	t.Run("null data returns empty slice", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"success":true,"data":null}`))
		}))
		defer srv.Close()

		got, err := NewClient(srv.URL).ListTorrents(context.Background(), "key")
		if err != nil {
			t.Fatalf("ListTorrents error: %v", err)
		}
		if got == nil || len(got) != 0 {
			t.Fatalf("got = %#v, want empty non-nil slice", got)
		}
	})
}

func TestGetTorrent(t *testing.T) {
	tests := []struct {
		name       string
		data       string
		wantID     string
		wantStatus debrid.TorrentStatus
		wantErr    bool
	}{
		{
			name:       "single object",
			data:       `{"id":77,"hash":"AABB","name":"Arc","progress":1,"download_state":"completed"}`,
			wantID:     "77",
			wantStatus: debrid.StatusReady,
		},
		{
			name:       "single element array fallback",
			data:       `[{"id":88,"hash":"CCDD","name":"Arc 2","progress":0.5,"download_state":"downloading"}]`,
			wantID:     "88",
			wantStatus: debrid.StatusDownloading,
		},
		{
			name:       "error state",
			data:       `{"id":89,"hash":"EEFF","name":"Arc 3","download_state":"error"}`,
			wantID:     "89",
			wantStatus: debrid.StatusError,
		},
		{
			name:    "null data",
			data:    `null`,
			wantErr: true,
		},
		{
			name:    "empty array",
			data:    `[]`,
			wantErr: true,
		},
		{
			name:    "empty object",
			data:    `{}`,
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/torrents/mylist" || r.URL.Query().Get("id") != "77" {
					t.Errorf("unexpected request: %s", r.URL.String())
				}
				_, _ = w.Write([]byte(`{"success":true,"data":` + tc.data + `}`))
			}))
			defer srv.Close()

			got, err := NewClient(srv.URL).GetTorrent(context.Background(), "key", "77")
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %+v", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if got.ID != tc.wantID || got.Status != tc.wantStatus {
				t.Fatalf("got = %+v, want ID=%q Status=%v", got, tc.wantID, tc.wantStatus)
			}
		})
	}
}

func TestCreateTorrentAndSelectFiles(t *testing.T) {
	t.Run("multipart fields and torrent_id response", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/torrents/createtorrent" {
				t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			}
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Fatalf("ParseMultipartForm: %v", err)
			}
			if got := r.FormValue("magnet"); got != "magnet:?xt=urn:btih:abc" {
				t.Errorf("magnet = %q", got)
			}
			if got := r.FormValue("seed"); got != "2" {
				t.Errorf("seed = %q, want 2", got)
			}
			if got := r.FormValue("add_only_if_cached"); got != "true" {
				t.Errorf("add_only_if_cached = %q, want true", got)
			}
			_, _ = w.Write([]byte(`{"success":true,"data":{"torrent_id":555,"hash":"ABC123"}}`))
		}))
		defer srv.Close()

		c := NewClient(srv.URL)
		got, err := c.CreateTorrent(context.Background(), "key", "magnet:?xt=urn:btih:abc", debrid.CreateOptions{
			Seed:       debrid.SeedYes,
			CachedOnly: true,
		})
		if err != nil {
			t.Fatalf("CreateTorrent error: %v", err)
		}
		if got.ID != "555" || got.Hash != "abc123" {
			t.Fatalf("got = %+v", got)
		}
		if err := c.SelectFiles(context.Background(), "key", "555", []string{"1"}); err != nil {
			t.Fatalf("SelectFiles error: %v", err)
		}
	})

	t.Run("invalid seed defaults to SeedAuto", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Fatalf("ParseMultipartForm: %v", err)
			}
			if got := r.FormValue("seed"); got != "1" {
				t.Errorf("seed = %q, want 1", got)
			}
			if got := r.FormValue("add_only_if_cached"); got != "false" {
				t.Errorf("add_only_if_cached = %q, want false", got)
			}
			_, _ = w.Write([]byte(`{"success":true,"data":{"id":9,"hash":"def"}}`))
		}))
		defer srv.Close()

		got, err := NewClient(srv.URL).CreateTorrent(context.Background(), "key", "magnet:?xt=urn:btih:def", debrid.CreateOptions{
			Seed:       debrid.SeedMode(99),
			CachedOnly: false,
		})
		if err != nil {
			t.Fatalf("CreateTorrent error: %v", err)
		}
		if got.ID != "9" {
			t.Fatalf("ID = %q, want 9", got.ID)
		}
	})

	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"http 404", http.StatusNotFound, `{"success":false,"error":"NOT_FOUND"}`},
		{"http 400 DOWNLOAD_NOT_CACHED", http.StatusBadRequest, `{"success":false,"error":"DOWNLOAD_NOT_CACHED"}`},
		{"http 200 DOWNLOAD_NOT_CACHED", http.StatusOK, `{"success":false,"error":"DOWNLOAD_NOT_CACHED"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			_, err := NewClient(srv.URL).CreateTorrent(context.Background(), "key", "magnet:?xt=urn:btih:x", debrid.CreateOptions{
				Seed:       debrid.SeedAuto,
				CachedOnly: true,
			})
			if !errors.Is(err, debrid.ErrNotCached) {
				t.Fatalf("err = %v, want ErrNotCached", err)
			}
		})
	}
}

func TestRequestDownloadLink(t *testing.T) {
	const testKey = "tb+secret/key=with&chars"
	const signedURL = "https://cdn.torbox.app/d/abc123?sig=xyz"

	t.Run("success with user_ip and redirect=false", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/torrents/requestdl" {
				t.Errorf("path = %q", r.URL.Path)
			}
			q := r.URL.Query()
			if q.Get("token") != testKey {
				t.Errorf("token mismatch")
			}
			if q.Get("torrent_id") != "12" || q.Get("file_id") != "3" {
				t.Errorf("ids = %s/%s", q.Get("torrent_id"), q.Get("file_id"))
			}
			if q.Get("redirect") != "false" {
				t.Errorf("redirect = %q, want false", q.Get("redirect"))
			}
			if q.Get("user_ip") != "203.0.113.5" {
				t.Errorf("user_ip = %q", q.Get("user_ip"))
			}
			_, _ = w.Write([]byte(`{"success":true,"data":"` + signedURL + `"}`))
		}))
		defer srv.Close()

		got, err := NewClient(srv.URL).RequestDownloadLink(context.Background(), testKey, "12", "3", "203.0.113.5")
		if err != nil {
			t.Fatalf("RequestDownloadLink error: %v", err)
		}
		if got != signedURL {
			t.Fatalf("got = %q, want %q", got, signedURL)
		}
	})

	t.Run("omits empty user_ip", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Has("user_ip") {
				t.Errorf("unexpected user_ip param")
			}
			_, _ = w.Write([]byte(`{"success":true,"data":"` + signedURL + `"}`))
		}))
		defer srv.Close()

		if _, err := NewClient(srv.URL).RequestDownloadLink(context.Background(), testKey, "12", "3", "  "); err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
	})

	t.Run("rejects malformed non-string or empty data without leak", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			data string
		}{
			{"null", `null`},
			{"empty string", `""`},
			{"non-string", `123`},
			{"non-http scheme", `"ftp://example.test/file"`},
			{"relative url", `"/relative/path?token=` + testKey + `"`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					_, _ = w.Write([]byte(`{"success":true,"data":` + tc.data + `}`))
				}))
				defer srv.Close()

				_, err := NewClient(srv.URL).RequestDownloadLink(context.Background(), testKey, "12", "3", "")
				assertNoSecretLeak(t, err, testKey)
			})
		}
	})

	t.Run("never leaks API key on 500 malformed JSON redirect or network error", func(t *testing.T) {
		escapedKey := url.QueryEscape(testKey)

		t.Run("HTTP 500 echoing raw and escaped key", func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"success":false,"error":"ERR","detail":"token=` + escapedKey + ` raw=` + testKey + `"}`))
			}))
			defer srv.Close()

			_, err := NewClient(srv.URL).RequestDownloadLink(context.Background(), testKey, "1", "2", "")
			assertNoSecretLeak(t, err, testKey)
		})

		t.Run("malformed JSON", func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`{not json token=` + escapedKey))
			}))
			defer srv.Close()

			_, err := NewClient(srv.URL).RequestDownloadLink(context.Background(), testKey, "1", "2", "")
			assertNoSecretLeak(t, err, testKey)
		})

		t.Run("redirect not followed and key not leaked", func(t *testing.T) {
			var targetHits atomic.Int32
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				targetHits.Add(1)
				w.WriteHeader(http.StatusOK)
			}))
			defer target.Close()

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, target.URL+"/?token="+escapedKey, http.StatusFound)
			}))
			defer srv.Close()

			_, err := NewClient(srv.URL).RequestDownloadLink(context.Background(), testKey, "1", "2", "")
			assertNoSecretLeak(t, err, testKey)
			if targetHits.Load() != 0 {
				t.Fatalf("redirect target was followed %d times", targetHits.Load())
			}
		})

		t.Run("network failure", func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
			baseURL := srv.URL
			srv.Close()

			_, err := NewClient(baseURL).RequestDownloadLink(context.Background(), testKey, "1", "2", "")
			assertNoSecretLeak(t, err, testKey)
		})
	})
}
