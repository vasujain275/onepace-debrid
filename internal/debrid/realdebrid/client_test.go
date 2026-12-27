package realdebrid

import (
	"context"
	"errors"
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
		t.Fatalf("error leaked escaped API key: %q", msg)
	}
}

func TestClientMetadataAndVerifyKey(t *testing.T) {
	const testKey = "rd+secret/key=123"
	c := NewClient("")
	if c.Name() != debrid.ProviderRealDebrid || c.Code() != "RD" {
		t.Fatalf("Name/Code = %q/%q", c.Name(), c.Code())
	}

	tests := []struct {
		name    string
		apiKey  string
		status  int
		body    string
		wantErr error
	}{
		{name: "ok", apiKey: testKey, status: http.StatusOK, body: `{"id":1,"username":"luffy"}`},
		{name: "401", apiKey: testKey, status: http.StatusUnauthorized, wantErr: debrid.ErrUnauthorized},
		{name: "403", apiKey: testKey, status: http.StatusForbidden, wantErr: debrid.ErrUnauthorized},
		{name: "429", apiKey: testKey, status: http.StatusTooManyRequests, wantErr: debrid.ErrRateLimited},
		{name: "509", apiKey: testKey, status: 509, wantErr: debrid.ErrQuotaExceeded},
		{name: "empty key", apiKey: "  ", wantErr: debrid.ErrUnauthorized},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/user" {
					t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
				}
				if r.Header.Get("Authorization") != "Bearer "+testKey {
					t.Errorf("missing Bearer auth")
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
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
		})
	}
}

func TestCheckCached(t *testing.T) {
	t.Run("normal response and empty variants", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasPrefix(r.URL.Path, "/torrents/instantAvailability/") {
				t.Errorf("unexpected path %q", r.URL.Path)
			}
			_, _ = w.Write([]byte(`{
				"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa": {"rd": [{"1": {"filename": "ep1.mkv", "filesize": 100}}]},
				"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb": {"rd": []},
				"cccccccccccccccccccccccccccccccccccccccc": {}
			}`))
		}))
		defer srv.Close()

		got, err := NewClient(srv.URL).CheckCached(context.Background(), "rd_key", []string{
			"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
			"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			"cccccccccccccccccccccccccccccccccccccccc",
			"dddddddddddddddddddddddddddddddddddddddd",
		})
		if err != nil {
			t.Fatalf("CheckCached err: %v", err)
		}
		if !got["aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"].Cached {
			t.Fatal("expected aaa cached")
		}
		for _, h := range []string{
			"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			"cccccccccccccccccccccccccccccccccccccccc",
			"dddddddddddddddddddddddddddddddddddddddd",
		} {
			if got[h].Cached {
				t.Fatalf("expected %s uncached", h)
			}
		}
	})

	t.Run("disabled endpoint handled gracefully", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"disabled_endpoint","error_code":37}`))
		}))
		defer srv.Close()

		got, err := NewClient(srv.URL).CheckCached(context.Background(), "rd_key", []string{"aaaa"})
		if err != nil {
			t.Fatalf("expected nil error on disabled endpoint, got %v", err)
		}
		if got["aaaa"].Cached {
			t.Fatal("expected uncached fallback")
		}
	})
}

func TestTorrentLifecycleAndRequestDownloadLink(t *testing.T) {
	const testKey = "rd_secret_token_99"
	var selectCalled atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/torrents":
			_, _ = w.Write([]byte(`[
				{"id":"RD1","filename":"One Pace","hash":"AAAA","bytes":1000,"progress":100,"status":"downloaded"},
				{"id":"RD2","filename":"Broken","hash":"BBBB","bytes":500,"progress":10,"status":"error"}
			]`))
		case r.Method == http.MethodPost && r.URL.Path == "/torrents/addMagnet":
			if err := r.ParseForm(); err != nil {
				t.Fatalf("ParseForm: %v", err)
			}
			if !strings.Contains(r.FormValue("magnet"), "urn:btih:aaaa") {
				t.Errorf("magnet = %q", r.FormValue("magnet"))
			}
			_, _ = w.Write([]byte(`{"id":"RD1","uri":"https://api.real-debrid.com/rest/1.0/torrents/info/RD1"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/torrents/selectFiles/RD1":
			selectCalled.Store(true)
			if err := r.ParseForm(); err != nil {
				t.Fatalf("ParseForm: %v", err)
			}
			if r.FormValue("files") != "1,3" {
				t.Errorf("files = %q, want 1,3", r.FormValue("files"))
			}
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/torrents/info/RD1":
			_, _ = w.Write([]byte(`{
				"id":"RD1",
				"filename":"One Pace",
				"hash":"AAAA",
				"bytes":1000,
				"progress":100,
				"status":"downloaded",
				"files":[
					{"id":1,"path":"/ep1.mkv","bytes":400,"selected":1},
					{"id":2,"path":"/ep2.mkv","bytes":300,"selected":0},
					{"id":3,"path":"/ep3.mkv","bytes":300,"selected":1}
				],
				"links":[
					"https://real-debrid.com/d/FILE1",
					"https://real-debrid.com/d/FILE3"
				]
			}`))
		case r.Method == http.MethodPost && r.URL.Path == "/unrestrict/link":
			if err := r.ParseForm(); err != nil {
				t.Fatalf("ParseForm: %v", err)
			}
			if r.FormValue("link") != "https://real-debrid.com/d/FILE3" {
				t.Errorf("link = %q, want FILE3", r.FormValue("link"))
			}
			_, _ = w.Write([]byte(`{"download":"https://cdn.real-debrid.com/d/xyz/ep3.mkv"}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL)

	list, err := c.ListTorrents(context.Background(), testKey)
	if err != nil {
		t.Fatalf("ListTorrents err: %v", err)
	}
	if len(list) != 2 || list[0].Status != debrid.StatusReady || list[1].Status != debrid.StatusError {
		t.Fatalf("unexpected list: %+v", list)
	}

	created, err := c.CreateTorrent(context.Background(), testKey, "magnet:?xt=urn:btih:aaaa", debrid.CreateOptions{})
	if err != nil {
		t.Fatalf("CreateTorrent err: %v", err)
	}
	if created.ID != "RD1" || created.Hash != "aaaa" {
		t.Fatalf("created = %+v", created)
	}

	if err := c.SelectFiles(context.Background(), testKey, "RD1", []string{"1", "3"}); err != nil {
		t.Fatalf("SelectFiles err: %v", err)
	}
	if !selectCalled.Load() {
		t.Fatal("expected selectFiles call")
	}

	info, err := c.GetTorrent(context.Background(), testKey, "RD1")
	if err != nil {
		t.Fatalf("GetTorrent err: %v", err)
	}
	if info.Status != debrid.StatusReady || len(info.Files) != 3 || info.Files[2].Name != "ep3.mkv" {
		t.Fatalf("info = %+v", info)
	}

	dl, err := c.RequestDownloadLink(context.Background(), testKey, "RD1", "3", "203.0.113.1")
	if err != nil {
		t.Fatalf("RequestDownloadLink err: %v", err)
	}
	if dl != "https://cdn.real-debrid.com/d/xyz/ep3.mkv" {
		t.Fatalf("dl = %q", dl)
	}
}

func TestRequestDownloadLinkNoRedirectAndNoLeak(t *testing.T) {
	const testKey = "rd+secret/key=leak"
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/torrents/info/RD1" {
			_, _ = w.Write([]byte(`{"id":"RD1","status":"downloaded","files":[{"id":1,"path":"/a.mkv","selected":1}],"links":["https://rd.test/l1"]}`))
			return
		}
		http.Redirect(w, r, target.URL+"/?token="+url.QueryEscape(testKey), http.StatusFound)
	}))
	defer srv.Close()

	_, err := NewClient(srv.URL).RequestDownloadLink(context.Background(), testKey, "RD1", "1", "")
	assertNoSecretLeak(t, err, testKey)
	if targetHits.Load() != 0 {
		t.Fatalf("redirect followed %d times", targetHits.Load())
	}
}
