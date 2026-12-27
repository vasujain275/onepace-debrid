package catalog

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type remoteFixture struct {
	mu           sync.Mutex
	etag         string
	manifestBody []byte
	files        map[string][]byte
	manifestHits atomic.Int32
	fileHits     atomic.Int32
	statusCode   int
	lastINM      string
}

func newRemoteFixture(title string, etag string) *remoteFixture {
	catBytes, _ := json.Marshal(CatalogResponse{
		Metas: []CatalogItem{{Type: "series", ID: "onepace", Name: "One Pace"}},
	})
	metaBytes, _ := json.Marshal(MetaResponse{
		Meta: Meta{
			ID:     "onepace",
			Type:   "series",
			Name:   "One Pace",
			Videos: []Video{{Season: 1, Episode: 1, ID: "onepace:1:1", Title: title}},
		},
	})
	idxBytes, _ := json.Marshal(Index{
		SchemaVersion: 1,
		GeneratedAt:   "2026-01-01T00:00:00Z",
		Episodes: map[string]EpisodeEntry{
			"onepace:1:1": {ID: "onepace:1:1", Season: 1, Episode: 1, Title: title},
		},
	})
	files := map[string][]byte{
		remoteCatalogPath: catBytes,
		remoteMetaPath:    metaBytes,
		remoteIndexPath:   idxBytes,
	}
	rf := &remoteFixture{
		etag:       etag,
		files:      files,
		statusCode: http.StatusOK,
	}
	rf.rebuildManifest(1)
	return rf
}

func (rf *remoteFixture) rebuildManifest(episodes int) {
	manifestFiles := make(map[string]RemoteManifestFile, len(rf.files))
	for k, b := range rf.files {
		manifestFiles[k] = RemoteManifestFile{
			Path:   k,
			SHA256: fmt.Sprintf("%x", sha256.Sum256(b)),
			Size:   int64(len(b)),
		}
	}
	rf.manifestBody, _ = json.Marshal(RemoteManifest{
		SchemaVersion: 1,
		GeneratedAt:   "2026-01-01T00:00:00Z",
		Episodes:      episodes,
		Files:         manifestFiles,
	})
}

func (rf *remoteFixture) server(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rf.mu.Lock()
		status := rf.statusCode
		etag := rf.etag
		manifestBody := rf.manifestBody
		files := rf.files
		rf.mu.Unlock()

		if status != http.StatusOK {
			w.WriteHeader(status)
			return
		}

		path := r.URL.Path
		if path == "/"+remoteManifestPath {
			rf.manifestHits.Add(1)
			inm := r.Header.Get("If-None-Match")
			rf.mu.Lock()
			rf.lastINM = inm
			rf.mu.Unlock()
			if etag != "" && inm == etag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			if etag != "" {
				w.Header().Set("ETag", etag)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(manifestBody)
			return
		}

		key := path
		if len(key) > 0 && key[0] == '/' {
			key = key[1:]
		}
		data, ok := files[key]
		if !ok {
			http.NotFound(w, r)
			return
		}
		rf.fileHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(data)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestRemoteSyncInitialETagAndShortCircuit(t *testing.T) {
	rf := newRemoteFixture("Romance Dawn 01", `"etag-v1"`)
	srv := rf.server(t)
	cacheDir := t.TempDir()
	store := NewStore()
	rs := NewRemoteSyncer(srv.URL+"/", cacheDir, store, nil)

	// Initial sync downloads manifest + 3 files and writes disk cache.
	updated, err := rs.Sync(context.Background())
	if err != nil {
		t.Fatalf("initial Sync() error = %v", err)
	}
	if !updated {
		t.Fatal("initial Sync() updated = false, want true")
	}
	if got := rf.fileHits.Load(); got != 3 {
		t.Fatalf("initial fileHits = %d, want 3", got)
	}
	if ep, ok := store.Episode("onepace:1:1"); !ok || ep.Title != "Romance Dawn 01" {
		t.Fatalf("Episode() = (%#v, %v), want Romance Dawn 01", ep, ok)
	}
	for _, rel := range append([]string{remoteManifestPath}, requiredRemoteFiles...) {
		if _, err := os.Stat(filepath.Join(cacheDir, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("expected cached file %s: %v", rel, err)
		}
	}

	// Second sync sends If-None-Match and receives 304.
	updated, err = rs.Sync(context.Background())
	if err != nil {
		t.Fatalf("304 Sync() error = %v", err)
	}
	if updated {
		t.Fatal("304 Sync() updated = true, want false")
	}
	rf.mu.Lock()
	gotINM := rf.lastINM
	rf.mu.Unlock()
	if gotINM != `"etag-v1"` {
		t.Fatalf("If-None-Match = %q, want %q", gotINM, `"etag-v1"`)
	}
	if got := rf.fileHits.Load(); got != 3 {
		t.Fatalf("fileHits after 304 = %d, want 3", got)
	}

	// New ETag with identical SHA-256 digests short-circuits with 0 file downloads.
	rf.mu.Lock()
	rf.etag = `"etag-v2"`
	rf.mu.Unlock()
	updated, err = rs.Sync(context.Background())
	if err != nil {
		t.Fatalf("same-hash Sync() error = %v", err)
	}
	if updated {
		t.Fatal("same-hash Sync() updated = true, want false")
	}
	if got := rf.fileHits.Load(); got != 3 {
		t.Fatalf("fileHits after same-hash = %d, want 3", got)
	}
}

func TestRemoteSyncFailuresPreserveSnapshot(t *testing.T) {
	rf := newRemoteFixture("Initial Title", `"etag-v1"`)
	srv := rf.server(t)
	store := NewStore()
	rs := NewRemoteSyncer(srv.URL, t.TempDir(), store, nil)

	if updated, err := rs.Sync(context.Background()); err != nil || !updated {
		t.Fatalf("initial Sync() = (%v, %v), want (true, nil)", updated, err)
	}

	// SHA-256 mismatch rejected and preserves old snapshot.
	rf.mu.Lock()
	rf.etag = `"etag-bad-hash"`
	var badManifest RemoteManifest
	_ = json.Unmarshal(rf.manifestBody, &badManifest)
	entry := badManifest.Files[remoteIndexPath]
	entry.SHA256 = "0000000000000000000000000000000000000000000000000000000000000000"
	badManifest.Files[remoteIndexPath] = entry
	rf.manifestBody, _ = json.Marshal(badManifest)
	rf.mu.Unlock()

	if updated, err := rs.Sync(context.Background()); err == nil || updated {
		t.Fatalf("bad sha256 Sync() = (%v, %v), want (false, err)", updated, err)
	}
	if ep, ok := store.Episode("onepace:1:1"); !ok || ep.Title != "Initial Title" {
		t.Fatalf("snapshot changed after sha256 mismatch: (%#v, %v)", ep, ok)
	}

	// HTTP 500 preserves old snapshot.
	rf.mu.Lock()
	rf.statusCode = http.StatusInternalServerError
	rf.mu.Unlock()

	if updated, err := rs.Sync(context.Background()); err == nil || updated {
		t.Fatalf("HTTP 500 Sync() = (%v, %v), want (false, err)", updated, err)
	}
	if ep, ok := store.Episode("onepace:1:1"); !ok || ep.Title != "Initial Title" {
		t.Fatalf("snapshot changed after HTTP 500: (%#v, %v)", ep, ok)
	}
}

func TestRemoteSyncReadOnlyCacheDirStillUpdatesMemory(t *testing.T) {
	rf := newRemoteFixture("Memory Live", `"etag-ro"`)
	srv := rf.server(t)

	// Regular file as CacheDir forces MkdirAll to fail even if tests run as root.
	cacheFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(cacheFile, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	store := NewStore()
	rs := NewRemoteSyncer(srv.URL, cacheFile, store, nil)
	updated, err := rs.Sync(context.Background())
	if err != nil {
		t.Fatalf("Sync() with unwritable CacheDir error = %v", err)
	}
	if !updated {
		t.Fatal("Sync() updated = false, want true")
	}
	if ep, ok := store.Episode("onepace:1:1"); !ok || ep.Title != "Memory Live" {
		t.Fatalf("Episode() = (%#v, %v), want Memory Live", ep, ok)
	}
}

func TestRemoteSyncConcurrentAndStartCancel(t *testing.T) {
	rf := newRemoteFixture("Concurrent Title", `"etag-c1"`)
	srv := rf.server(t)
	store := NewStore()
	rs := NewRemoteSyncer(srv.URL, t.TempDir(), store, nil)

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 5 {
				_, err := rs.Sync(context.Background())
				if err != nil {
					t.Errorf("concurrent Sync() error = %v", err)
				}
			}
		}()
	}
	wg.Wait()

	if !store.Loaded() {
		t.Fatal("store not loaded after concurrent syncs")
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		rs.Start(ctx, 10*time.Second)
		close(done)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Start() did not exit promptly after context cancel")
	}
}

func TestRemoteSyncMultiSeriesIncrementalAndSeeding(t *testing.T) {
	rf := newRemoteFixture("Romance Dawn 01", `"etag-m1"`)
	muhnBytes, _ := json.Marshal(MetaResponse{
		Meta: Meta{
			ID:     "muhnpace",
			Type:   "series",
			Name:   "Muhn Pace",
			Videos: []Video{{Season: 1, Episode: 1, ID: "MUHN_1", Title: "Muhn 01"}},
		},
	})
	rf.files["meta/series/muhnpace.json"] = muhnBytes
	rf.rebuildManifest(2)

	srv := rf.server(t)
	cacheDir := t.TempDir()
	store := NewStore()
	rs := NewRemoteSyncer(srv.URL, cacheDir, store, nil)

	// 1. Initial sync downloads all 4 files (3 core + meta/series/muhnpace.json).
	updated, err := rs.Sync(context.Background())
	if err != nil || !updated {
		t.Fatalf("initial multi-series Sync() = (%v, %v), want (true, nil)", updated, err)
	}
	if got := rf.fileHits.Load(); got != 4 {
		t.Fatalf("initial fileHits = %d, want 4", got)
	}
	if m, ok := store.MetaByID("muhnpace"); !ok || m.Meta.Name != "Muhn Pace" {
		t.Fatalf("MetaByID(muhnpace) = (%#v, %v)", m, ok)
	}
	if _, err := os.Stat(filepath.Join(cacheDir, "meta", "series", "muhnpace.json")); err != nil {
		t.Fatalf("expected cached muhnpace.json: %v", err)
	}

	// 2. Incremental sync: change ONLY meta/series/muhnpace.json and ETag -> only 1 file fetched!
	rf.mu.Lock()
	muhnV2Bytes, _ := json.Marshal(MetaResponse{
		Meta: Meta{
			ID:     "muhnpace",
			Type:   "series",
			Name:   "Muhn Pace v2",
			Videos: []Video{{Season: 1, Episode: 1, ID: "MUHN_1", Title: "Muhn 01"}},
		},
	})
	rf.files["meta/series/muhnpace.json"] = muhnV2Bytes
	rf.etag = `"etag-m2"`
	rf.rebuildManifest(2)
	rf.mu.Unlock()

	updated, err = rs.Sync(context.Background())
	if err != nil || !updated {
		t.Fatalf("incremental Sync() = (%v, %v), want (true, nil)", updated, err)
	}
	if got := rf.fileHits.Load(); got != 5 {
		t.Fatalf("incremental fileHits = %d, want 5 (4 + 1 changed file)", got)
	}
	if m, ok := store.MetaByID("muhnpace"); !ok || m.Meta.Name != "Muhn Pace v2" {
		t.Fatalf("updated MetaByID(muhnpace) = (%#v, %v)", m, ok)
	}

	// 3. Restart simulation: new Store warm-loaded from cacheDir + new RemoteSyncer seeded from cacheDir/version.json.
	store2 := NewStore()
	if err := store2.Load(cacheDir); err != nil {
		t.Fatalf("warm store2.Load(cacheDir) error = %v", err)
	}
	hitsBeforeRestartSync := rf.fileHits.Load()
	rs2 := NewRemoteSyncer(srv.URL, cacheDir, store2, nil)
	updated, err = rs2.Sync(context.Background())
	if err != nil {
		t.Fatalf("post-restart Sync() error = %v", err)
	}
	if updated {
		t.Fatal("post-restart Sync() with identical hashes should return updated=false")
	}
	if got := rf.fileHits.Load(); got != hitsBeforeRestartSync {
		t.Fatalf("post-restart Sync() downloaded %d files, want 0", got-hitsBeforeRestartSync)
	}
}

func TestRemoteSyncRejectsPathTraversal(t *testing.T) {
	for _, badKey := range []string{
		"meta/series/../secret.json",
		"meta/series/nested/edit.json",
		"meta/series/.hidden.json",
		"meta/series/notjson.txt",
	} {
		t.Run(badKey, func(t *testing.T) {
			rf := newRemoteFixture("Base", `"etag-t1"`)
			srv := rf.server(t)
			store := NewStore()
			rs := NewRemoteSyncer(srv.URL, t.TempDir(), store, nil)

			if _, err := rs.Sync(context.Background()); err != nil {
				t.Fatalf("initial sync error = %v", err)
			}

			rf.mu.Lock()
			rf.etag = `"etag-bad"`
			var m RemoteManifest
			_ = json.Unmarshal(rf.manifestBody, &m)
			m.Files[badKey] = RemoteManifestFile{
				Path:   badKey,
				SHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
				Size:   10,
			}
			rf.manifestBody, _ = json.Marshal(m)
			rf.mu.Unlock()

			if updated, err := rs.Sync(context.Background()); err == nil || updated {
				t.Fatalf("Sync() with unsafe key %q = (%v, %v), want (false, err)", badKey, updated, err)
			}
			if ep, ok := store.Episode("onepace:1:1"); !ok || ep.Title != "Base" {
				t.Fatalf("previous snapshot lost after path traversal rejection: (%#v, %v)", ep, ok)
			}
		})
	}
}
