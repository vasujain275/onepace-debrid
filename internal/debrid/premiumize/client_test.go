package premiumize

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
	const testKey = "pm+secret/key=123"
	c := NewClient("")
	if c.Name() != debrid.ProviderPremiumize || c.Code() != "PM" {
		t.Fatalf("Name/Code = %q/%q", c.Name(), c.Code())
	}

	tests := []struct {
		name    string
		apiKey  string
		status  int
		body    string
		wantErr error
	}{
		{name: "ok", apiKey: testKey, status: http.StatusOK, body: `{"status":"success","customer_id":1}`},
		{name: "not logged in message", apiKey: testKey, status: http.StatusOK, body: `{"status":"error","message":"Not logged in"}`, wantErr: debrid.ErrUnauthorized},
		{name: "401", apiKey: testKey, status: http.StatusUnauthorized, wantErr: debrid.ErrUnauthorized},
		{name: "429", apiKey: testKey, status: http.StatusTooManyRequests, wantErr: debrid.ErrRateLimited},
		{name: "fair use quota", apiKey: testKey, status: http.StatusOK, body: `{"status":"error","message":"Fair use limit reached"}`, wantErr: debrid.ErrQuotaExceeded},
		{name: "empty key", apiKey: " ", wantErr: debrid.ErrUnauthorized},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/account/info" {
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

func TestCheckCachedAndLifecycleAndDirectDL(t *testing.T) {
	const testKey = "pm_key_lifecycle"
	const hashA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/cache/check":
			_, _ = w.Write([]byte(`{"status":"success","response":[true,false]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/transfer/list":
			_, _ = w.Write([]byte(`{"status":"success","transfers":[{"id":"tr-1","name":"One Pace","status":"finished","progress":1,"folder_id":"fld-1","src":"magnet:?xt=urn:btih:` + hashA + `"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/folder/list":
			if r.URL.Query().Get("id") != "fld-1" {
				t.Errorf("folder id = %q", r.URL.Query().Get("id"))
			}
			_, _ = w.Write([]byte(`{"status":"success","content":[{"id":"item-1","name":"ep1.mkv","type":"file","size":1024,"link":"https://cdn.premiumize.me/dl/ep1.mkv"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/transfer/create":
			if err := r.ParseForm(); err != nil {
				t.Fatalf("ParseForm: %v", err)
			}
			_, _ = w.Write([]byte(`{"status":"success","id":"tr-1","name":"One Pace"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/transfer/directdl":
			if err := r.ParseForm(); err != nil {
				t.Fatalf("ParseForm: %v", err)
			}
			if !strings.Contains(r.FormValue("src"), hashA) {
				t.Errorf("directdl src = %q", r.FormValue("src"))
			}
			_, _ = w.Write([]byte(`{"status":"success","content":[{"path":"/One Pace/ep1.mkv","size":1024,"link":"https://cdn.premiumize.me/direct/ep1.mkv"}]}`))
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
	if len(list) != 1 || list[0].ID != "tr-1" || list[0].Hash != hashA || list[0].Status != debrid.StatusReady {
		t.Fatalf("unexpected list: %+v", list)
	}

	created, err := c.CreateTorrent(context.Background(), testKey, "magnet:?xt=urn:btih:"+hashA, debrid.CreateOptions{})
	if err != nil {
		t.Fatalf("CreateTorrent err: %v", err)
	}
	if created.ID != "tr-1" {
		t.Fatalf("created = %+v", created)
	}

	if err := c.SelectFiles(context.Background(), testKey, "tr-1", nil); err != nil {
		t.Fatalf("SelectFiles err: %v", err)
	}

	info, err := c.GetTorrent(context.Background(), testKey, "tr-1")
	if err != nil {
		t.Fatalf("GetTorrent err: %v", err)
	}
	if len(info.Files) != 1 || info.Files[0].Name != "ep1.mkv" {
		t.Fatalf("files = %+v", info.Files)
	}

	dl, err := c.RequestDownloadLink(context.Background(), testKey, "tr-1", info.Files[0].ID, "")
	if err != nil {
		t.Fatalf("RequestDownloadLink err: %v", err)
	}
	if dl != "https://cdn.premiumize.me/dl/ep1.mkv" {
		t.Fatalf("dl = %q", dl)
	}

	// DirectDL by hash also works.
	dlDirect, err := c.RequestDownloadLink(context.Background(), testKey, hashA, "One Pace/ep1.mkv", "")
	if err != nil {
		t.Fatalf("directdl RequestDownloadLink err: %v", err)
	}
	if dlDirect != "https://cdn.premiumize.me/direct/ep1.mkv" {
		t.Fatalf("dlDirect = %q", dlDirect)
	}
}

func TestDirectDLNoRedirectAndNoLeak(t *testing.T) {
	const testKey = "pm+secret/leak=111"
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

	_, err := NewClient(srv.URL).RequestDownloadLink(context.Background(), testKey, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "ep1.mkv", "")
	assertNoSecretLeak(t, err, testKey)
	if hits.Load() != 0 {
		t.Fatalf("redirect followed %d times", hits.Load())
	}
}

func TestFolderEmptyLinkFallsThroughToItemDetails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/transfer/list":
			_, _ = w.Write([]byte(`{"status":"success","transfers":[{"id":"tr-2","name":"Pack","status":"finished","progress":1,"folder_id":"fld-2"}]}`))
		case "/folder/list":
			_, _ = w.Write([]byte(`{"status":"success","content":[{"id":"item-2","name":"ep2.mkv","type":"file","size":500,"link":""}]}`))
		case "/item/details":
			if r.URL.Query().Get("id") != "item-2" {
				t.Errorf("unexpected item id %q", r.URL.Query().Get("id"))
			}
			_, _ = w.Write([]byte(`{"status":"success","id":"item-2","name":"ep2.mkv","link":"https://cdn.premiumize.me/item/ep2.mkv"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	dl, err := NewClient(srv.URL).RequestDownloadLink(context.Background(), "pm_key", "tr-2", "item-2", "")
	if err != nil {
		t.Fatalf("RequestDownloadLink err: %v", err)
	}
	if dl != "https://cdn.premiumize.me/item/ep2.mkv" {
		t.Fatalf("dl = %q, want https://cdn.premiumize.me/item/ep2.mkv", dl)
	}
}
