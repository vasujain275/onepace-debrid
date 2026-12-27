package alldebrid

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
	const testKey = "ad+secret/key=123"
	c := NewClient("")
	if c.Name() != debrid.ProviderAllDebrid || c.Code() != "AD" {
		t.Fatalf("Name/Code = %q/%q", c.Name(), c.Code())
	}

	tests := []struct {
		name    string
		apiKey  string
		status  int
		body    string
		wantErr error
	}{
		{name: "ok", apiKey: testKey, status: http.StatusOK, body: `{"status":"success","data":{"user":{"username":"zoro"}}}`},
		{name: "bad api key envelope", apiKey: testKey, status: http.StatusOK, body: `{"status":"error","error":{"code":"AUTH_BAD_APIKEY","message":"bad key"}}`, wantErr: debrid.ErrUnauthorized},
		{name: "401", apiKey: testKey, status: http.StatusUnauthorized, wantErr: debrid.ErrUnauthorized},
		{name: "429", apiKey: testKey, status: http.StatusTooManyRequests, wantErr: debrid.ErrRateLimited},
		{name: "quota", apiKey: testKey, status: http.StatusOK, body: `{"status":"error","error":{"code":"MAGNET_TOO_MANY","message":"limit"}}`, wantErr: debrid.ErrQuotaExceeded},
		{name: "empty key", apiKey: " ", wantErr: debrid.ErrUnauthorized},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/user" || r.URL.Query().Get("agent") != agentName {
					t.Errorf("unexpected request %s", r.URL.String())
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
	const testKey = "ad_key_lifecycle"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("agent") != agentName {
			t.Errorf("missing agent=onepace-debrid on %s", r.URL.String())
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/magnet/instant":
			_, _ = w.Write([]byte(`{"status":"success","data":{"magnets":[{"hash":"aaaa","instant":true},{"hash":"bbbb","instant":false}]}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/magnet/status" && r.URL.Query().Get("id") == "":
			_, _ = w.Write([]byte(`{"status":"success","data":{"magnets":[{"id":12,"filename":"One Pace","size":1000,"hash":"AAAA","status":"Ready","statusCode":4,"downloaded":1000,"links":[{"link":"https://alldebrid.com/f/ep1","filename":"ep1.mkv","size":1000}]}]}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/magnet/status" && r.URL.Query().Get("id") == "12":
			_, _ = w.Write([]byte(`{"status":"success","data":{"magnets":{"id":12,"filename":"One Pace","size":1000,"hash":"AAAA","status":"Ready","statusCode":4,"downloaded":1000,"links":[{"link":"https://alldebrid.com/f/ep1","filename":"ep1.mkv","size":1000}]}}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/magnet/upload":
			if err := r.ParseForm(); err != nil {
				t.Fatalf("ParseForm: %v", err)
			}
			if len(r.Form["magnets[]"]) != 1 {
				t.Errorf("expected magnets[]")
			}
			_, _ = w.Write([]byte(`{"status":"success","data":{"magnets":[{"id":12,"hash":"aaaa","name":"One Pace","ready":true}]}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/link/unlock":
			if r.URL.Query().Get("link") != "https://alldebrid.com/f/ep1" {
				t.Errorf("unexpected link=%q", r.URL.Query().Get("link"))
			}
			_, _ = w.Write([]byte(`{"status":"success","data":{"link":"https://cdn.alldebrid.com/dl/ep1.mkv"}}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.String())
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL)

	cached, err := c.CheckCached(context.Background(), testKey, []string{"AAAA", "bbbb"})
	if err != nil {
		t.Fatalf("CheckCached err: %v", err)
	}
	if !cached["aaaa"].Cached || cached["bbbb"].Cached {
		t.Fatalf("unexpected cached map: %+v", cached)
	}

	list, err := c.ListTorrents(context.Background(), testKey)
	if err != nil {
		t.Fatalf("ListTorrents err: %v", err)
	}
	if len(list) != 1 || list[0].ID != "12" || list[0].Status != debrid.StatusReady {
		t.Fatalf("unexpected list: %+v", list)
	}

	created, err := c.CreateTorrent(context.Background(), testKey, "magnet:?xt=urn:btih:aaaa", debrid.CreateOptions{})
	if err != nil {
		t.Fatalf("CreateTorrent err: %v", err)
	}
	if created.ID != "12" || created.Status != debrid.StatusReady {
		t.Fatalf("created = %+v", created)
	}

	if err := c.SelectFiles(context.Background(), testKey, "12", nil); err != nil {
		t.Fatalf("SelectFiles err: %v", err)
	}

	info, err := c.GetTorrent(context.Background(), testKey, "12")
	if err != nil {
		t.Fatalf("GetTorrent err: %v", err)
	}
	if len(info.Files) != 1 || info.Files[0].Name != "ep1.mkv" {
		t.Fatalf("files = %+v", info.Files)
	}

	dl, err := c.RequestDownloadLink(context.Background(), testKey, "12", info.Files[0].ID, "")
	if err != nil {
		t.Fatalf("RequestDownloadLink err: %v", err)
	}
	if dl != "https://cdn.alldebrid.com/dl/ep1.mkv" {
		t.Fatalf("dl = %q", dl)
	}

	// Also supports index-based fileID fallback.
	dl2, err := c.RequestDownloadLink(context.Background(), testKey, "12", "0", "")
	if err != nil || dl2 != dl {
		t.Fatalf("index fallback RequestDownloadLink = (%q, %v)", dl2, err)
	}
}

func TestRequestDownloadLinkNoRedirectAndSecretScrub(t *testing.T) {
	const testKey = "ad+secret/leak=999"
	var hits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/?token="+url.QueryEscape(testKey), http.StatusFound)
	}))
	defer srv.Close()

	_, err := NewClient(srv.URL).RequestDownloadLink(context.Background(), testKey, "12", "https://alldebrid.com/f/ep1", "")
	assertNoSecretLeak(t, err, testKey)
	if hits.Load() != 0 {
		t.Fatalf("redirect followed %d times", hits.Load())
	}
}

func TestCreateTorrentPerMagnetError(t *testing.T) {
	t.Run("surfaces magnet error message", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"status":"success","data":{"magnets":[{"magnet":"bad","error":{"code":"MAGNET_INVALID_URI","message":"Invalid magnet URI"}}]}}`))
		}))
		defer srv.Close()

		_, err := NewClient(srv.URL).CreateTorrent(context.Background(), "ad_key", "magnet:?bad", debrid.CreateOptions{})
		if err == nil || !strings.Contains(err.Error(), "Invalid magnet URI") {
			t.Fatalf("err = %v, want Invalid magnet URI", err)
		}
	})

	t.Run("maps quota error code", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"status":"success","data":{"magnets":[{"magnet":"x","error":{"code":"MAGNET_TOO_MANY","message":"Too many active magnets"}}]}}`))
		}))
		defer srv.Close()

		_, err := NewClient(srv.URL).CreateTorrent(context.Background(), "ad_key", "magnet:?x", debrid.CreateOptions{})
		if !errors.Is(err, debrid.ErrQuotaExceeded) {
			t.Fatalf("err = %v, want ErrQuotaExceeded", err)
		}
	})
}
