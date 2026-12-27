package debridlink

import (
	"context"
	"encoding/json"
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
	const testKey = "dl+secret/key=123"
	c := NewClient("")
	if c.Name() != debrid.ProviderDebridLink || c.Code() != "DL" {
		t.Fatalf("Name/Code = %q/%q", c.Name(), c.Code())
	}

	tests := []struct {
		name    string
		apiKey  string
		status  int
		body    string
		wantErr error
	}{
		{name: "ok", apiKey: testKey, status: http.StatusOK, body: `{"success":true,"value":{"username":"nami"}}`},
		{name: "badToken", apiKey: testKey, status: http.StatusOK, body: `{"success":false,"error":"badToken"}`, wantErr: debrid.ErrUnauthorized},
		{name: "401", apiKey: testKey, status: http.StatusUnauthorized, wantErr: debrid.ErrUnauthorized},
		{name: "429", apiKey: testKey, status: http.StatusTooManyRequests, wantErr: debrid.ErrRateLimited},
		{name: "maxTorrent quota", apiKey: testKey, status: http.StatusOK, body: `{"success":false,"error":"maxTorrent"}`, wantErr: debrid.ErrQuotaExceeded},
		{name: "empty key", apiKey: " ", wantErr: debrid.ErrUnauthorized},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/account/infos" {
					t.Errorf("unexpected path %q", r.URL.Path)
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

func TestCheckCachedAndLifecycle(t *testing.T) {
	const testKey = "dl_key_lifecycle"
	const hashA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/seedbox/cached":
			_, _ = w.Write([]byte(`{"success":true,"value":{"` + hashA + `":{"name":"One Pace"}}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/seedbox/list" && r.URL.Query().Get("ids") == "":
			_, _ = w.Write([]byte(`{"success":true,"value":[{"id":"dl-1","name":"One Pace","hashString":"AAAA","totalSize":1000,"downloadPercent":100,"status":100,"files":[{"id":"f1","name":"ep1.mkv","size":1000,"downloadUrl":"https://cdn.debrid-link.com/dl/ep1.mkv"}]}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/seedbox/list" && r.URL.Query().Get("ids") == "dl-1":
			_, _ = w.Write([]byte(`{"success":true,"value":[{"id":"dl-1","name":"One Pace","hashString":"AAAA","totalSize":1000,"downloadPercent":100,"status":100,"files":[{"id":"f1","name":"ep1.mkv","size":1000,"downloadUrl":"https://cdn.debrid-link.com/dl/ep1.mkv"},{"id":"f2","name":"ep2.mkv","size":1000,"downloadUrl":""}]}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/seedbox/add":
			var req struct {
				URL   string `json:"url"`
				Async bool   `json:"async"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatalf("decode add: %v", err)
			}
			if !strings.Contains(req.URL, hashA) || !req.Async {
				t.Errorf("unexpected add body: %+v", req)
			}
			_, _ = w.Write([]byte(`{"success":true,"value":{"id":"dl-1","name":"One Pace","hashString":"` + hashA + `","downloadPercent":0,"status":4}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/downloader/add":
			_, _ = w.Write([]byte(`{"success":true,"value":[{"downloadUrl":"https://cdn.debrid-link.com/dl/ep2.mkv"}]}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.String())
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL)

	cached, err := c.CheckCached(context.Background(), testKey, []string{strings.ToUpper(hashA), "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"})
	if err != nil {
		t.Fatalf("CheckCached err: %v", err)
	}
	if !cached[hashA].Cached || cached["bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"].Cached {
		t.Fatalf("unexpected cached: %+v", cached)
	}

	list, err := c.ListTorrents(context.Background(), testKey)
	if err != nil {
		t.Fatalf("ListTorrents err: %v", err)
	}
	if len(list) != 1 || list[0].ID != "dl-1" || list[0].Status != debrid.StatusReady {
		t.Fatalf("unexpected list: %+v", list)
	}

	created, err := c.CreateTorrent(context.Background(), testKey, "magnet:?xt=urn:btih:"+hashA, debrid.CreateOptions{})
	if err != nil {
		t.Fatalf("CreateTorrent err: %v", err)
	}
	if created.ID != "dl-1" || created.Status != debrid.StatusDownloading {
		t.Fatalf("created = %+v", created)
	}

	if err := c.SelectFiles(context.Background(), testKey, "dl-1", nil); err != nil {
		t.Fatalf("SelectFiles err: %v", err)
	}

	info, err := c.GetTorrent(context.Background(), testKey, "dl-1")
	if err != nil {
		t.Fatalf("GetTorrent err: %v", err)
	}
	if info.Status != debrid.StatusReady || len(info.Files) != 2 {
		t.Fatalf("info = %+v", info)
	}

	dl1, err := c.RequestDownloadLink(context.Background(), testKey, "dl-1", "f1", "")
	if err != nil || dl1 != "https://cdn.debrid-link.com/dl/ep1.mkv" {
		t.Fatalf("RequestDownloadLink f1 = (%q, %v)", dl1, err)
	}

	dl2, err := c.RequestDownloadLink(context.Background(), testKey, "dl-1", "f2", "")
	if err != nil || dl2 != "https://cdn.debrid-link.com/dl/ep2.mkv" {
		t.Fatalf("RequestDownloadLink f2 = (%q, %v)", dl2, err)
	}
}

func TestDownloaderNoRedirectAndNoLeak(t *testing.T) {
	const testKey = "dl+secret/leak=222"
	var hits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/seedbox/list" {
			_, _ = w.Write([]byte(`{"success":true,"value":[{"id":"dl-1","files":[{"id":"f2","name":"ep2.mkv","downloadUrl":""}]}]}`))
			return
		}
		http.Redirect(w, r, target.URL+"/?token="+url.QueryEscape(testKey), http.StatusFound)
	}))
	defer srv.Close()

	_, err := NewClient(srv.URL).RequestDownloadLink(context.Background(), testKey, "dl-1", "f2", "")
	assertNoSecretLeak(t, err, testKey)
	if hits.Load() != 0 {
		t.Fatalf("redirect followed %d times", hits.Load())
	}
}
