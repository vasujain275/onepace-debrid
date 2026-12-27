package addon_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/vasujain275/onepace-debrid/internal/addon"
	"github.com/vasujain275/onepace-debrid/internal/assets"
	"github.com/vasujain275/onepace-debrid/internal/catalog"
	"github.com/vasujain275/onepace-debrid/internal/debrid"
	"github.com/vasujain275/onepace-debrid/internal/debrid/realdebrid"
	"github.com/vasujain275/onepace-debrid/internal/logging"
	"github.com/vasujain275/onepace-debrid/internal/middleware"
	"github.com/vasujain275/onepace-debrid/internal/security"
)

type fakeDebrid struct {
	mu sync.Mutex

	name        string
	code        string
	cachedMap   map[string]debrid.CachedResult
	checkErr    error
	checkCalls  int
	torrents    []debrid.TorrentInfo
	listErr     error
	listCalls   int
	createResp  *debrid.TorrentInfo
	createErr   error
	createCalls int
	createDelay time.Duration
	getResp     *debrid.TorrentInfo
	getQueue    []*debrid.TorrentInfo
	getErr      error
	selectCalls int
	lastSelect  []string
	dlURL       string
	dlErr       error
}

func (f *fakeDebrid) Name() string {
	if f.name != "" {
		return f.name
	}
	return debrid.ProviderTorBox
}

func (f *fakeDebrid) Code() string {
	if f.code != "" {
		return f.code
	}
	return "TB"
}

func (f *fakeDebrid) VerifyKey(context.Context, string) error { return nil }

func (f *fakeDebrid) CheckCached(_ context.Context, _ string, hashes []string) (map[string]debrid.CachedResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.checkCalls++
	if f.checkErr != nil {
		return nil, f.checkErr
	}
	out := make(map[string]debrid.CachedResult, len(hashes))
	for _, h := range hashes {
		if res, ok := f.cachedMap[strings.ToLower(h)]; ok {
			out[strings.ToLower(h)] = res
		} else {
			out[strings.ToLower(h)] = debrid.CachedResult{InfoHash: strings.ToLower(h), Cached: false}
		}
	}
	return out, nil
}

func (f *fakeDebrid) ListTorrents(context.Context, string) ([]debrid.TorrentInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listCalls++
	if f.listErr != nil {
		return nil, f.listErr
	}
	cp := make([]debrid.TorrentInfo, len(f.torrents))
	copy(cp, f.torrents)
	return cp, nil
}

func (f *fakeDebrid) GetTorrent(context.Context, string, string) (*debrid.TorrentInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.getErr != nil {
		return nil, f.getErr
	}
	if len(f.getQueue) > 0 {
		next := f.getQueue[0]
		f.getQueue = f.getQueue[1:]
		if next == nil {
			return nil, errors.New("not found")
		}
		cp := *next
		return &cp, nil
	}
	if f.getResp == nil {
		return nil, errors.New("not found")
	}
	cp := *f.getResp
	return &cp, nil
}

func (f *fakeDebrid) CreateTorrent(_ context.Context, _ string, _ string, _ debrid.CreateOptions) (*debrid.TorrentInfo, error) {
	f.mu.Lock()
	delay := f.createDelay
	f.mu.Unlock()
	if delay > 0 {
		time.Sleep(delay)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.createCalls++
	if f.createErr != nil {
		return nil, f.createErr
	}
	if f.createResp == nil {
		return nil, errors.New("empty create response")
	}
	cp := *f.createResp
	return &cp, nil
}

func (f *fakeDebrid) SelectFiles(_ context.Context, _ string, _ string, fileIDs []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.selectCalls++
	f.lastSelect = slices.Clone(fileIDs)
	return nil
}

func (f *fakeDebrid) RequestDownloadLink(context.Context, string, string, string, string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.dlErr != nil {
		return "", f.dlErr
	}
	return f.dlURL, nil
}

type testEnv struct {
	dataDir string
	store   *catalog.Store
	codec   *security.ConfigCodec
	debrid  *fakeDebrid
	rd      *fakeDebrid
	reg     *debrid.Registry
	cache   *debrid.Cache
	logBuf  *bytes.Buffer
	handler *addon.Handler
	router  chi.Router
	limiter *middleware.RateLimiter
}

func intPtr(v int) *int { return &v }

func writeFixture(t *testing.T, dataDir string, epTitle string) {
	t.Helper()
	mustWrite := func(rel string, v any) {
		p := filepath.Join(dataDir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", p, err)
		}
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("marshal %s: %v", rel, err)
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}

	mustWrite("catalog/series/seriesCatalog.json", catalog.CatalogResponse{
		Metas: []catalog.CatalogItem{
			{Type: "series", ID: "onepace", Name: "One Pace", Genres: []string{"Anime", "Adventure"}},
			{Type: "series", ID: "other", Name: "Other Show", Genres: []string{"Drama"}},
		},
	})
	mustWrite("meta/series/onepace.json", catalog.MetaResponse{
		Meta: catalog.Meta{
			ID:   "onepace",
			Type: "series",
			Name: "One Pace",
			Videos: []catalog.Video{
				{Season: 1, Episode: 1, ID: "onepace:1:1", Title: epTitle},
			},
		},
	})
	mustWrite("data/index.json", catalog.Index{
		SchemaVersion: 1,
		GeneratedAt:   "2026-01-01T00:00:00Z",
		Episodes: map[string]catalog.EpisodeEntry{
			"onepace:1:1": {
				ID:            "onepace:1:1",
				Season:        1,
				Episode:       1,
				Arc:           "Romance Dawn",
				Title:         epTitle,
				MangaChapters: "1-2",
				Variants: []catalog.StreamVariant{
					{
						Variant:     "extended",
						Source:      "onepace",
						InfoHash:    "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB",
						FileIdx:     intPtr(1),
						FileName:    "[One Pace][1-2] Romance Dawn 01 Extended [1080p][DEADBEEF].mkv",
						CRC32:       "DEADBEEF",
						FileSize:    1500 * 1024 * 1024,
						Resolution:  "1080p",
						AudioTracks: []string{"ja"},
						Trackers:    []string{"udp://tracker.example:6969/announce"},
					},
					{
						Variant:     "regular",
						Source:      "onepace",
						InfoHash:    "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
						FileIdx:     intPtr(0),
						FileName:    "[One Pace][1-2] Romance Dawn 01 [1080p][CAFEBABE].mkv",
						CRC32:       "CAFEBABE",
						FileSize:    420 * 1024 * 1024,
						Resolution:  "1080p",
						AudioTracks: []string{"ja", "en"},
						Trackers:    []string{"udp://tracker.example:6969/announce"},
						Subtitles: []catalog.SubtitleRef{
							{ID: "en-1", Lang: "eng", Path: "static/subs/ep1.srt"},
						},
					},
				},
			},
			"onepace:2:1": {
				ID:      "onepace:2:1",
				Season:  2,
				Episode: 1,
				Arc:     "Kai Arc",
				Title:   "Kai Episode 1",
				Variants: []catalog.StreamVariant{
					{
						Variant:    "regular",
						Source:     "kai",
						InfoHash:   "CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC",
						FileIdx:    intPtr(0),
						FileName:   "One Piece Kai 01.mkv",
						FileSize:   900 * 1024 * 1024,
						Resolution: "720p",
					},
				},
			},
		},
	})

	subPath := filepath.Join(dataDir, "static", "subs", "ep1.srt")
	if err := os.MkdirAll(filepath.Dir(subPath), 0o755); err != nil {
		t.Fatalf("mkdir subs: %v", err)
	}
	if err := os.WriteFile(subPath, []byte("1\n00:00:00,000 --> 00:00:02,000\nHello\n"), 0o644); err != nil {
		t.Fatalf("write sub: %v", err)
	}
}

func newTestEnv(t *testing.T, password, publicURL, adminToken string, trustProxy bool, playRPM int) *testEnv {
	t.Helper()
	dataDir := t.TempDir()
	writeFixture(t, dataDir, "Romance Dawn 01")

	store := catalog.NewStore()
	if err := store.Load(dataDir); err != nil {
		t.Fatalf("load store: %v", err)
	}

	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		t.Fatalf("rand secret: %v", err)
	}
	codec, err := security.NewConfigCodec(secret, password)
	if err != nil {
		t.Fatalf("new codec: %v", err)
	}

	logBuf := &bytes.Buffer{}
	logger := logging.New("debug", "json", logBuf)
	fakeTB := &fakeDebrid{name: debrid.ProviderTorBox, code: "TB", cachedMap: map[string]debrid.CachedResult{}}
	fakeRD := &fakeDebrid{name: debrid.ProviderRealDebrid, code: "RD", cachedMap: map[string]debrid.CachedResult{}}
	reg := debrid.NewRegistry(fakeTB, fakeRD)
	cache := debrid.NewCache(5*time.Minute, time.Minute, 128)
	limiter := middleware.NewRateLimiter(playRPM, trustProxy)
	t.Cleanup(limiter.Stop)

	svc := &addon.Service{
		Store:   store,
		Debrid:  reg,
		Cache:   cache,
		Codec:   codec,
		Logger:  logger,
		Version: "dev",
	}
	h := &addon.Handler{
		Service:          svc,
		PublicURL:        publicURL,
		TrustProxy:       trustProxy,
		AdminReloadToken: adminToken,
		DataDir:          dataDir,
		PlayLimiter:      limiter,
	}

	r := chi.NewRouter()
	r.Use(middleware.CORS)
	r.Use(middleware.RequestLogger(logger))
	h.Mount(r)

	return &testEnv{
		dataDir: dataDir,
		store:   store,
		codec:   codec,
		debrid:  fakeTB,
		rd:      fakeRD,
		reg:     reg,
		cache:   cache,
		logBuf:  logBuf,
		handler: h,
		router:  r,
		limiter: limiter,
	}
}

func doReq(r http.Handler, method, target string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	r.ServeHTTP(rr, req)
	return rr
}

func TestManifest(t *testing.T) {
	t.Run("no password fallback prefixes", func(t *testing.T) {
		e := newTestEnv(t, "", "https://addon.example", "", false, 60)
		rr := doReq(e.router, http.MethodGet, "/manifest.json", nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rr.Code)
		}
		var m addon.Manifest
		if err := json.Unmarshal(rr.Body.Bytes(), &m); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if m.ID != addon.ManifestID || m.Version != "1.0.0" {
			t.Fatalf("unexpected manifest id/version: %q / %q", m.ID, m.Version)
		}
		if !m.BehaviorHints.Configurable || m.BehaviorHints.ConfigurationRequired {
			t.Fatalf("unexpected behaviorHints: %+v", m.BehaviorHints)
		}

		var raw map[string]any
		if err := json.Unmarshal(rr.Body.Bytes(), &raw); err != nil {
			t.Fatalf("decode raw manifest: %v", err)
		}
		if _, exists := raw["idPrefixes"]; exists {
			t.Fatalf("top-level idPrefixes must be omitted, got %v", raw["idPrefixes"])
		}

		arcsBytes, err := os.ReadFile(filepath.Join("..", "..", "config", "arcs.json"))
		if err != nil {
			t.Fatalf("read arcs.json: %v", err)
		}
		var arcs map[string]string
		if err := json.Unmarshal(arcsBytes, &arcs); err != nil {
			t.Fatalf("decode arcs.json: %v", err)
		}
		wantStreamPrefixes := make([]string, 0, len(arcs))
		for _, code := range arcs {
			wantStreamPrefixes = append(wantStreamPrefixes, code+"_")
		}
		slices.Sort(wantStreamPrefixes)
		if len(wantStreamPrefixes) != 37 {
			t.Fatalf("expected 37 arc prefixes in arcs.json, got %d", len(wantStreamPrefixes))
		}

		resBytes, err := json.Marshal(m.Resources)
		if err != nil {
			t.Fatalf("marshal resources: %v", err)
		}
		var resources []json.RawMessage
		if err := json.Unmarshal(resBytes, &resources); err != nil {
			t.Fatalf("unmarshal resources: %v", err)
		}
		var gotMeta, gotStream addon.ManifestResource
		for _, rm := range resources {
			var res addon.ManifestResource
			if err := json.Unmarshal(rm, &res); err != nil {
				continue
			}
			switch res.Name {
			case "meta":
				gotMeta = res
			case "stream":
				gotStream = res
			}
		}
		if !slices.Equal(gotMeta.Types, []string{"series"}) || !slices.Equal(gotMeta.IDPrefixes, []string{"onepace"}) {
			t.Fatalf("meta resource = %+v, want types=[series] idPrefixes=[onepace]", gotMeta)
		}
		gotStreamSorted := slices.Clone(gotStream.IDPrefixes)
		slices.Sort(gotStreamSorted)
		if !slices.Equal(gotStream.Types, []string{"series"}) || !slices.Equal(gotStreamSorted, wantStreamPrefixes) {
			t.Fatalf("stream resource mismatch: types=%v len(idPrefixes)=%d want=%d", gotStream.Types, len(gotStream.IDPrefixes), len(wantStreamPrefixes))
		}
	})

	t.Run("dynamic streamIDPrefixes derived from Store", func(t *testing.T) {
		e := newTestEnv(t, "", "https://addon.example", "", false, 60)
		cat := []byte(`{"metas":[{"type":"series","id":"onepace","name":"One Pace"}]}`)
		meta := []byte(`{"meta":{"id":"onepace","type":"series","name":"One Pace","videos":[]}}`)
		idx := []byte(`{"schemaVersion":1,"episodes":{
			"WA_1":{"id":"WA_1","season":1,"episode":1,"title":"Wano 1"},
			"RO_1":{"id":"RO_1","season":1,"episode":1,"title":"Romance 1"},
			"RO_2":{"id":"RO_2","season":1,"episode":2,"title":"Romance 2"},
			"KAI_1":{"id":"KAI_1","season":2,"episode":1,"title":"Kai 1"}
		}}`)
		if err := e.store.LoadBytes(cat, meta, idx); err != nil {
			t.Fatalf("LoadBytes: %v", err)
		}
		m := e.handler.Service.Manifest(nil, false)
		resBytes, _ := json.Marshal(m.Resources)
		var resources []json.RawMessage
		_ = json.Unmarshal(resBytes, &resources)
		var gotStream addon.ManifestResource
		for _, rm := range resources {
			var res addon.ManifestResource
			if json.Unmarshal(rm, &res) == nil && res.Name == "stream" {
				gotStream = res
			}
		}
		want := []string{"KAI_", "RO_", "WA_"}
		if !slices.Equal(gotStream.IDPrefixes, want) {
			t.Fatalf("dynamic idPrefixes = %v, want %v", gotStream.IDPrefixes, want)
		}
	})

	t.Run("with password bare vs signed token", func(t *testing.T) {
		e := newTestEnv(t, "s3cr3t", "https://addon.example", "", false, 60)

		rr := doReq(e.router, http.MethodGet, "/manifest.json", nil)
		var bare addon.Manifest
		if err := json.Unmarshal(rr.Body.Bytes(), &bare); err != nil {
			t.Fatalf("decode bare: %v", err)
		}
		if !bare.BehaviorHints.ConfigurationRequired {
			t.Fatalf("expected configurationRequired=true on bare manifest")
		}

		tok, err := e.codec.Encode(security.DefaultUserConfig())
		if err != nil {
			t.Fatalf("encode: %v", err)
		}
		rr = doReq(e.router, http.MethodGet, "/c/"+tok+"/manifest.json", nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("signed manifest status = %d, want 200", rr.Code)
		}
		var signed addon.Manifest
		if err := json.Unmarshal(rr.Body.Bytes(), &signed); err != nil {
			t.Fatalf("decode signed: %v", err)
		}
		if signed.BehaviorHints.ConfigurationRequired {
			t.Fatalf("expected configurationRequired=false on signed manifest")
		}
	})
}

func TestCatalogAndMeta(t *testing.T) {
	e := newTestEnv(t, "", "", "", false, 60)

	rr := doReq(e.router, http.MethodGet, "/catalog/series/seriesCatalog.json", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("catalog status = %d", rr.Code)
	}
	var cat catalog.CatalogResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &cat); err != nil {
		t.Fatalf("decode catalog: %v", err)
	}
	if len(cat.Metas) != 2 {
		t.Fatalf("len(metas) = %d, want 2", len(cat.Metas))
	}

	rr = doReq(e.router, http.MethodGet, "/catalog/series/seriesCatalog/search=one%20pace.json", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("search status = %d", rr.Code)
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &cat); err != nil {
		t.Fatalf("decode search: %v", err)
	}
	if len(cat.Metas) != 1 || cat.Metas[0].ID != "onepace" {
		t.Fatalf("unexpected search results: %+v", cat.Metas)
	}

	rr = doReq(e.router, http.MethodGet, "/meta/series/onepace.json", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("meta status = %d", rr.Code)
	}
	var meta catalog.MetaResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &meta); err != nil {
		t.Fatalf("decode meta: %v", err)
	}
	if meta.Meta.ID != "onepace" || len(meta.Meta.Videos) != 1 {
		t.Fatalf("unexpected meta: %+v", meta.Meta)
	}
}

func TestStreamsMatrix(t *testing.T) {
	const apiKey = "tb_super_secret_key_12345"
	const rdKey = "rd_super_secret_key_67890"
	e := newTestEnv(t, "", "", "", true, 60)

	t.Run("keyless P2P with derived host", func(t *testing.T) {
		rr := doReq(e.router, http.MethodGet, "/stream/series/onepace:1:1.json", map[string]string{
			"X-Forwarded-Proto": "https",
			"X-Forwarded-Host":  "derived.example.org",
		})
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d", rr.Code)
		}
		var resp addon.StreamResponse
		if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(resp.Streams) != 2 {
			t.Fatalf("len(streams) = %d, want 2", len(resp.Streams))
		}
		if !strings.Contains(resp.Streams[0].Title, "Dual Audio") {
			t.Fatalf("first stream should be regular dual audio, got %q", resp.Streams[0].Title)
		}
		if !strings.Contains(resp.Streams[1].Title, "Extended Cut") {
			t.Fatalf("second stream should be extended cut, got %q", resp.Streams[1].Title)
		}
		if len(resp.Streams[0].Subtitles) != 1 || resp.Streams[0].Subtitles[0].URL != "https://derived.example.org/static/subs/ep1.srt" {
			t.Fatalf("unexpected subtitle URL: %+v", resp.Streams[0].Subtitles)
		}
		if resp.Streams[0].InfoHash == "" || len(resp.Streams[0].Sources) != 1 {
			t.Fatalf("expected P2P infoHash and sources, got %+v", resp.Streams[0])
		}
	})

	t.Run("torbox cached and uncached filtering", func(t *testing.T) {
		e.handler.PublicURL = "https://pub.example"
		e.debrid.cachedMap = map[string]debrid.CachedResult{
			"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa": {InfoHash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Cached: true},
			"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb": {InfoHash: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Cached: false},
		}

		tokNoUncached, _ := e.codec.Encode(security.UserConfig{
			Version:       2,
			Providers:     []security.ProviderConfig{{Provider: debrid.ProviderTorBox, APIKey: apiKey}},
			AllowUncached: false,
			P2PFallback:   false,
			Seed:          security.SeedAuto,
		})
		rr := doReq(e.router, http.MethodGet, "/c/"+tokNoUncached+"/stream/series/onepace:1:1.json", nil)
		var resp addon.StreamResponse
		if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(resp.Streams) != 1 || !strings.HasPrefix(resp.Streams[0].Name, "[TB+]") {
			t.Fatalf("expected single [TB+] stream, got %+v", resp.Streams)
		}
		wantPlay := "https://pub.example/c/" + tokNoUncached + "/play/onepace:1:1?variant=regular&provider=torbox"
		if resp.Streams[0].URL != wantPlay {
			t.Fatalf("play URL = %q, want %q", resp.Streams[0].URL, wantPlay)
		}
		if strings.Contains(rr.Body.String(), apiKey) {
			t.Fatalf("API key leaked in stream response")
		}

		tokAllow, _ := e.codec.Encode(security.UserConfig{
			Version:       2,
			Providers:     []security.ProviderConfig{{Provider: debrid.ProviderTorBox, APIKey: apiKey}},
			AllowUncached: true,
			P2PFallback:   false,
			Seed:          security.SeedAuto,
		})
		rr = doReq(e.router, http.MethodGet, "/c/"+tokAllow+"/stream/series/onepace:1:1.json", nil)
		if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(resp.Streams) != 2 || !strings.HasPrefix(resp.Streams[1].Name, "[TB DL]") {
			t.Fatalf("expected [TB+] and [TB DL], got %+v", resp.Streams)
		}

		e.debrid.cachedMap["cccccccccccccccccccccccccccccccccccccccc"] = debrid.CachedResult{
			InfoHash: "cccccccccccccccccccccccccccccccccccccccc", Cached: true,
		}
		rr = doReq(e.router, http.MethodGet, "/c/"+tokNoUncached+"/stream/series/onepace:2:1.json", nil)
		if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode kai: %v", err)
		}
		if len(resp.Streams) != 1 || !strings.Contains(resp.Streams[0].Title, "One Piece Kai (Hardcoded Sub)") {
			t.Fatalf("expected Kai badge, got %+v", resp.Streams)
		}
	})

	t.Run("multi-provider priority stacking order and isolated cache", func(t *testing.T) {
		e2 := newTestEnv(t, "", "https://pub.example", "", false, 60)
		e2.rd.cachedMap = map[string]debrid.CachedResult{
			"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa": {InfoHash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Cached: true},
		}
		e2.debrid.cachedMap = map[string]debrid.CachedResult{
			"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa": {InfoHash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Cached: false},
			"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb": {InfoHash: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Cached: true},
		}

		tok, _ := e2.codec.Encode(security.UserConfig{
			Version: 2,
			Providers: []security.ProviderConfig{
				{Provider: debrid.ProviderRealDebrid, APIKey: rdKey},
				{Provider: debrid.ProviderTorBox, APIKey: apiKey},
			},
			AllowUncached: false,
			P2PFallback:   false,
			Seed:          security.SeedAuto,
		})
		rr := doReq(e2.router, http.MethodGet, "/c/"+tok+"/stream/series/onepace:1:1.json", nil)
		var resp addon.StreamResponse
		if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(resp.Streams) != 2 {
			t.Fatalf("len(streams) = %d, want 2: %+v", len(resp.Streams), resp.Streams)
		}
		if !strings.HasPrefix(resp.Streams[0].Name, "[RD+]") || !strings.Contains(resp.Streams[0].URL, "provider=realdebrid") {
			t.Fatalf("first stream should be RD+, got %+v", resp.Streams[0])
		}
		if !strings.HasPrefix(resp.Streams[1].Name, "[TB+]") || !strings.Contains(resp.Streams[1].URL, "provider=torbox") {
			t.Fatalf("second stream should be TB+, got %+v", resp.Streams[1])
		}
	})

	t.Run("torbox checkcached error fallback", func(t *testing.T) {
		e2 := newTestEnv(t, "", "https://pub.example", "", false, 60)
		e2.debrid.checkErr = errors.New("upstream boom Bearer " + apiKey)

		tokP2P, _ := e2.codec.Encode(security.UserConfig{
			Version:       2,
			Providers:     []security.ProviderConfig{{Provider: debrid.ProviderTorBox, APIKey: apiKey}},
			AllowUncached: false,
			P2PFallback:   true,
			Seed:          security.SeedAuto,
		})
		rr := doReq(e2.router, http.MethodGet, "/c/"+tokP2P+"/stream/series/onepace:1:1.json", nil)
		var resp addon.StreamResponse
		if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		hasP2P := false
		for _, st := range resp.Streams {
			if st.InfoHash != "" {
				hasP2P = true
			}
		}
		if !hasP2P {
			t.Fatalf("expected P2P fallback stream on checkcached error, got %+v", resp.Streams)
		}

		tokNoP2P, _ := e2.codec.Encode(security.UserConfig{
			Version:       2,
			Providers:     []security.ProviderConfig{{Provider: debrid.ProviderTorBox, APIKey: apiKey}},
			AllowUncached: false,
			P2PFallback:   false,
			Seed:          security.SeedAuto,
		})
		rr = doReq(e2.router, http.MethodGet, "/c/"+tokNoP2P+"/stream/series/onepace:1:1.json", nil)
		if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode no p2p: %v", err)
		}
		if len(resp.Streams) == 0 || !strings.HasPrefix(resp.Streams[0].Name, "[TB?]") {
			t.Fatalf("expected [TB?] stream on error without P2P, got %+v", resp.Streams)
		}

		logs := e2.logBuf.String()
		if strings.Contains(logs, apiKey) || strings.Contains(logs, tokP2P) || strings.Contains(logs, tokNoP2P) {
			t.Fatalf("secret leaked in logs: %s", logs)
		}
	})
}

func TestPlayFlowsAndCoalescingAndSelectFiles(t *testing.T) {
	const apiKey = "tb_play_secret_xyz987"
	const rdKey = "rd_play_secret_abc123"
	e := newTestEnv(t, "pw", "https://addon.example", "", false, 600)

	tokKey, _ := e.codec.Encode(security.UserConfig{
		Version:       2,
		Providers:     []security.ProviderConfig{{Provider: debrid.ProviderTorBox, APIKey: apiKey}},
		AllowUncached: true,
		Seed:          security.SeedAuto,
	})
	tokMulti, _ := e.codec.Encode(security.UserConfig{
		Version: 2,
		Providers: []security.ProviderConfig{
			{Provider: debrid.ProviderRealDebrid, APIKey: rdKey},
			{Provider: debrid.ProviderTorBox, APIKey: apiKey},
		},
		AllowUncached: true,
		Seed:          security.SeedAuto,
	})
	tokKeyless, _ := e.codec.Encode(security.UserConfig{
		Version: 2, AllowUncached: true, P2PFallback: true, Seed: security.SeedAuto,
	})

	t.Run("unprefixed blocked when password set", func(t *testing.T) {
		rr := doReq(e.router, http.MethodGet, "/stream/series/onepace:1:1.json", nil)
		if rr.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rr.Code)
		}
	})

	t.Run("invalid token returns 403", func(t *testing.T) {
		rr := doReq(e.router, http.MethodGet, "/c/bad.token.sig/play/onepace:1:1", nil)
		if rr.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rr.Code)
		}
	})

	t.Run("keyless play returns 400", func(t *testing.T) {
		rr := doReq(e.router, http.MethodGet, "/c/"+tokKeyless+"/play/onepace:1:1", nil)
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rr.Code)
		}
	})

	t.Run("unsupported provider redirects to provider_error and returns 502 with errors=http", func(t *testing.T) {
		rr := doReq(e.router, http.MethodGet, "/c/"+tokKey+"/play/onepace:1:1?provider=bogus", nil)
		if rr.Code != http.StatusFound || rr.Header().Get("Location") != "/assets/provider_error.mp4" {
			t.Fatalf("status=%d loc=%q, want 302 /assets/provider_error.mp4", rr.Code, rr.Header().Get("Location"))
		}
		if rr.Header().Get("X-OnePace-Error") != assets.StatusProviderError {
			t.Fatalf("X-OnePace-Error = %q, want %q", rr.Header().Get("X-OnePace-Error"), assets.StatusProviderError)
		}

		rrHTTP := doReq(e.router, http.MethodGet, "/c/"+tokKey+"/play/onepace:1:1?provider=bogus&errors=http", nil)
		if rrHTTP.Code != http.StatusBadGateway {
			t.Fatalf("errors=http status = %d, want 502", rrHTTP.Code)
		}
	})

	t.Run("missing variant redirects to not_found and returns 404 with errors=http", func(t *testing.T) {
		rr := doReq(e.router, http.MethodGet, "/c/"+tokKey+"/play/onepace:1:1?variant=nope", nil)
		if rr.Code != http.StatusFound || rr.Header().Get("Location") != "/assets/not_found.mp4" {
			t.Fatalf("status=%d loc=%q, want 302 /assets/not_found.mp4", rr.Code, rr.Header().Get("Location"))
		}
		if rr.Header().Get("X-OnePace-Error") != assets.StatusNotFound {
			t.Fatalf("X-OnePace-Error = %q, want %q", rr.Header().Get("X-OnePace-Error"), assets.StatusNotFound)
		}

		rrHTTP := doReq(e.router, http.MethodGet, "/c/"+tokKey+"/play/onepace:1:1?variant=nope&errors=http", nil)
		if rrHTTP.Code != http.StatusNotFound {
			t.Fatalf("errors=http status = %d, want 404", rrHTTP.Code)
		}
	})

	t.Run("existing torrent reused via list cache and redirects to signed CDN URL", func(t *testing.T) {
		e.debrid.createCalls = 0
		e.debrid.listCalls = 0
		e.debrid.torrents = []debrid.TorrentInfo{
			{ID: "42", Hash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
		}
		e.debrid.getResp = &debrid.TorrentInfo{
			ID:            "42",
			Hash:          "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			Progress:      1.0,
			DownloadState: "completed",
			Status:        debrid.StatusReady,
			Files: []debrid.TorrentFile{
				{ID: "7", Name: "[One Pace][1-2] Romance Dawn 01 [1080p][CAFEBABE].mkv", Size: 420 * 1024 * 1024},
			},
		}
		e.debrid.dlURL = "https://cdn.torbox.example/signed/video.mkv?exp=999&sig=abc"

		rr := doReq(e.router, http.MethodGet, "/c/"+tokKey+"/play/onepace:1:1?variant=regular", nil)
		if rr.Code != http.StatusFound {
			t.Fatalf("status = %d, want 302", rr.Code)
		}
		if loc := rr.Header().Get("Location"); loc != e.debrid.dlURL || strings.Contains(loc, apiKey) {
			t.Fatalf("bad Location: %q", loc)
		}
		// Second request within 30s uses per-user ListTorrents cache!
		rr2 := doReq(e.router, http.MethodGet, "/c/"+tokKey+"/play/onepace:1:1?variant=regular", nil)
		if rr2.Code != http.StatusFound {
			t.Fatalf("status2 = %d, want 302", rr2.Code)
		}
		if e.debrid.listCalls != 1 {
			t.Fatalf("expected 30s ListTorrents cache hit (listCalls=%d, want 1)", e.debrid.listCalls)
		}
		if e.debrid.createCalls != 0 {
			t.Fatalf("expected existing torrent reuse, createCalls=%d", e.debrid.createCalls)
		}
	})

	t.Run("routes provider query param and calls SelectFiles on waiting_files_selection", func(t *testing.T) {
		e.rd.torrents = nil
		e.rd.createResp = &debrid.TorrentInfo{ID: "RD99"}
		e.rd.getQueue = []*debrid.TorrentInfo{
			{
				ID:            "RD99",
				Hash:          "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
				DownloadState: "waiting_files_selection",
				Status:        debrid.StatusDownloading,
				Files: []debrid.TorrentFile{
					{ID: "1", Name: "[One Pace][1-2] Romance Dawn 01 [1080p][CAFEBABE].mkv", Size: 420 * 1024 * 1024},
				},
			},
			{
				ID:            "RD99",
				Hash:          "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
				Progress:      1.0,
				DownloadState: "downloaded",
				Status:        debrid.StatusReady,
				Files: []debrid.TorrentFile{
					{ID: "1", Name: "[One Pace][1-2] Romance Dawn 01 [1080p][CAFEBABE].mkv", Size: 420 * 1024 * 1024},
				},
			},
		}
		e.rd.dlURL = "https://cdn.real-debrid.test/dl/ep1.mkv"

		rr := doReq(e.router, http.MethodGet, "/c/"+tokMulti+"/play/onepace:1:1?variant=regular&provider=realdebrid", nil)
		if rr.Code != http.StatusFound || rr.Header().Get("Location") != e.rd.dlURL {
			t.Fatalf("status=%d loc=%q, want 302 %q", rr.Code, rr.Header().Get("Location"), e.rd.dlURL)
		}
		if e.rd.selectCalls != 1 || len(e.rd.lastSelect) != 0 {
			t.Fatalf("selectCalls=%d lastSelect=%v, want 1 and empty (files=all)", e.rd.selectCalls, e.rd.lastSelect)
		}
	})

	t.Run("RD multi-episode pack unlocks all files on Ep 1 and resolves Ep 2 cleanly", func(t *testing.T) {
		const packHash = "dddddddddddddddddddddddddddddddddddddddd"
		var selectedFilesVal string
		var addMagnetCalls int

		rdPackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/torrents":
				if addMagnetCalls == 0 {
					_, _ = w.Write([]byte(`[]`))
					return
				}
				_, _ = w.Write([]byte(`[{"id":"PACK1","hash":"` + packHash + `","status":"downloaded","progress":100}]`))
			case r.Method == http.MethodPost && r.URL.Path == "/torrents/addMagnet":
				addMagnetCalls++
				_, _ = w.Write([]byte(`{"id":"PACK1"}`))
			case r.Method == http.MethodPost && r.URL.Path == "/torrents/selectFiles/PACK1":
				_ = r.ParseForm()
				selectedFilesVal = r.FormValue("files")
				w.WriteHeader(http.StatusNoContent)
			case r.Method == http.MethodGet && r.URL.Path == "/torrents/info/PACK1":
				if selectedFilesVal == "" {
					_, _ = w.Write([]byte(`{
						"id":"PACK1","hash":"` + packHash + `","status":"waiting_files_selection","progress":0,
						"files":[
							{"id":1,"path":"/Pack/Ep01 [11111111].mkv","bytes":100,"selected":0},
							{"id":2,"path":"/Pack/Ep02 [22222222].mkv","bytes":200,"selected":0}
						]
					}`))
					return
				}
				_, _ = w.Write([]byte(`{
					"id":"PACK1","hash":"` + packHash + `","status":"downloaded","progress":100,
					"files":[
						{"id":1,"path":"/Pack/Ep01 [11111111].mkv","bytes":100,"selected":1},
						{"id":2,"path":"/Pack/Ep02 [22222222].mkv","bytes":200,"selected":1}
					],
					"links":["https://real-debrid.com/d/EP1","https://real-debrid.com/d/EP2"]
				}`))
			case r.Method == http.MethodPost && r.URL.Path == "/unrestrict/link":
				_ = r.ParseForm()
				switch r.FormValue("link") {
				case "https://real-debrid.com/d/EP1":
					_, _ = w.Write([]byte(`{"download":"https://cdn.rd.test/ep1.mkv"}`))
				case "https://real-debrid.com/d/EP2":
					_, _ = w.Write([]byte(`{"download":"https://cdn.rd.test/ep2.mkv"}`))
				default:
					w.WriteHeader(http.StatusBadRequest)
				}
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer rdPackSrv.Close()

		ePack := newTestEnv(t, "", "https://addon.example", "", false, 600)
		ePack.reg.Register(realdebrid.NewClient(rdPackSrv.URL))

		cat := []byte(`{"metas":[{"type":"series","id":"onepace","name":"One Pace"}]}`)
		meta := []byte(`{"meta":{"id":"onepace","type":"series","name":"One Pace","videos":[]}}`)
		idx := []byte(`{"schemaVersion":1,"episodes":{
			"RO_1":{"id":"RO_1","season":1,"episode":1,"title":"Ep 1","variants":[{"variant":"regular","source":"onepace","infoHash":"` + packHash + `","fileName":"Ep01 [11111111].mkv","crc32":"11111111"}]},
			"RO_2":{"id":"RO_2","season":1,"episode":2,"title":"Ep 2","variants":[{"variant":"regular","source":"onepace","infoHash":"` + packHash + `","fileName":"Ep02 [22222222].mkv","crc32":"22222222"}]}
		}}`)
		if err := ePack.store.LoadBytes(cat, meta, idx); err != nil {
			t.Fatalf("LoadBytes: %v", err)
		}

		tokPack, _ := ePack.codec.Encode(security.UserConfig{
			Version: 2,
			Providers: []security.ProviderConfig{
				{Provider: debrid.ProviderRealDebrid, APIKey: "rd_pack_key"},
			},
			AllowUncached: true,
			Seed:          security.SeedAuto,
		})

		rr1 := doReq(ePack.router, http.MethodGet, "/c/"+tokPack+"/play/RO_1?variant=regular&provider=realdebrid", nil)
		if rr1.Code != http.StatusFound || rr1.Header().Get("Location") != "https://cdn.rd.test/ep1.mkv" {
			t.Fatalf("ep1 = (%d, %q)", rr1.Code, rr1.Header().Get("Location"))
		}
		if selectedFilesVal != "all" {
			t.Fatalf("selectFiles files = %q, want all", selectedFilesVal)
		}

		rr2 := doReq(ePack.router, http.MethodGet, "/c/"+tokPack+"/play/RO_2?variant=regular&provider=realdebrid", nil)
		if rr2.Code != http.StatusFound || rr2.Header().Get("Location") != "https://cdn.rd.test/ep2.mkv" {
			t.Fatalf("ep2 = (%d, %q)", rr2.Code, rr2.Header().Get("Location"))
		}
		if addMagnetCalls != 1 {
			t.Fatalf("addMagnetCalls = %d, want 1", addMagnetCalls)
		}
	})

	t.Run("skips errored torrent and falls through once on ErrFileNotFound from partial selection", func(t *testing.T) {
		const targetHash = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		var addCalls int
		var selectCalls int

		rdFallSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/torrents":
				_, _ = w.Write([]byte(`[
					{"id":"ERR1","hash":"` + targetHash + `","status":"error","progress":0},
					{"id":"PARTIAL1","hash":"` + targetHash + `","status":"downloaded","progress":100}
				]`))
			case r.Method == http.MethodGet && r.URL.Path == "/torrents/info/PARTIAL1":
				// Only file 99 was selected previously; file 1 (matching RO_1) has selected=0.
				_, _ = w.Write([]byte(`{
					"id":"PARTIAL1","hash":"` + targetHash + `","status":"downloaded","progress":100,
					"files":[
						{"id":1,"path":"/[One Pace][1-2] Romance Dawn 01 [1080p][CAFEBABE].mkv","bytes":440401920,"selected":0},
						{"id":99,"path":"/other.mkv","bytes":100,"selected":1}
					],
					"links":["https://real-debrid.com/d/OTHER"]
				}`))
			case r.Method == http.MethodPost && r.URL.Path == "/torrents/addMagnet":
				addCalls++
				_, _ = w.Write([]byte(`{"id":"FRESH1"}`))
			case r.Method == http.MethodPost && r.URL.Path == "/torrents/selectFiles/FRESH1":
				selectCalls++
				w.WriteHeader(http.StatusNoContent)
			case r.Method == http.MethodGet && r.URL.Path == "/torrents/info/FRESH1":
				if selectCalls == 0 {
					_, _ = w.Write([]byte(`{
						"id":"FRESH1","hash":"` + targetHash + `","status":"waiting_files_selection","progress":0,
						"files":[{"id":1,"path":"/[One Pace][1-2] Romance Dawn 01 [1080p][CAFEBABE].mkv","bytes":440401920,"selected":0}]
					}`))
					return
				}
				_, _ = w.Write([]byte(`{
					"id":"FRESH1","hash":"` + targetHash + `","status":"downloaded","progress":100,
					"files":[{"id":1,"path":"/[One Pace][1-2] Romance Dawn 01 [1080p][CAFEBABE].mkv","bytes":440401920,"selected":1}],
					"links":["https://real-debrid.com/d/FRESH_F1"]
				}`))
			case r.Method == http.MethodPost && r.URL.Path == "/unrestrict/link":
				_, _ = w.Write([]byte(`{"download":"https://cdn.rd.test/fresh_ep1.mkv"}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer rdFallSrv.Close()

		eFall := newTestEnv(t, "", "https://addon.example", "", false, 600)
		eFall.reg.Register(realdebrid.NewClient(rdFallSrv.URL))

		tokFall, _ := eFall.codec.Encode(security.UserConfig{
			Version:       2,
			Providers:     []security.ProviderConfig{{Provider: debrid.ProviderRealDebrid, APIKey: "rd_fall_key"}},
			AllowUncached: true,
			Seed:          security.SeedAuto,
		})

		rr := doReq(eFall.router, http.MethodGet, "/c/"+tokFall+"/play/onepace:1:1?variant=regular&provider=realdebrid", nil)
		if rr.Code != http.StatusFound || rr.Header().Get("Location") != "https://cdn.rd.test/fresh_ep1.mkv" {
			t.Fatalf("fallback play = (%d, %q)", rr.Code, rr.Header().Get("Location"))
		}
		if addCalls != 1 || selectCalls != 1 {
			t.Fatalf("addCalls=%d selectCalls=%d, want 1 and 1", addCalls, selectCalls)
		}
	})

	t.Run("singleflight coalesces concurrent CreateTorrent for same user+hash", func(t *testing.T) {
		eSF := newTestEnv(t, "", "https://addon.example", "", false, 600)
		eSF.debrid.createDelay = 40 * time.Millisecond
		eSF.debrid.createResp = &debrid.TorrentInfo{ID: "SF1"}
		eSF.debrid.getResp = &debrid.TorrentInfo{
			ID:     "SF1",
			Status: debrid.StatusReady,
			Files:  []debrid.TorrentFile{{ID: "1", Name: "[One Pace][1-2] Romance Dawn 01 [1080p][CAFEBABE].mkv"}},
		}
		eSF.debrid.dlURL = "https://cdn.torbox.example/sf.mkv"

		tokSF, _ := eSF.codec.Encode(security.UserConfig{
			Version:       2,
			Providers:     []security.ProviderConfig{{Provider: debrid.ProviderTorBox, APIKey: "tb_sf_key"}},
			AllowUncached: true,
			Seed:          security.SeedAuto,
		})

		const workers = 6
		var wg sync.WaitGroup
		statuses := make(chan int, workers)
		for range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				rr := doReq(eSF.router, http.MethodGet, "/c/"+tokSF+"/play/onepace:1:1?variant=regular", nil)
				statuses <- rr.Code
			}()
		}
		wg.Wait()
		close(statuses)
		for st := range statuses {
			if st != http.StatusFound {
				t.Fatalf("concurrent status = %d, want 302", st)
			}
		}
		if eSF.debrid.createCalls != 1 {
			t.Fatalf("createCalls = %d, want 1 (singleflight)", eSF.debrid.createCalls)
		}
	})

	t.Run("leader context cancellation does not abort coalesced CreateTorrent for second waiter", func(t *testing.T) {
		eCancel := newTestEnv(t, "", "https://addon.example", "", false, 600)
		eCancel.debrid.createDelay = 80 * time.Millisecond
		eCancel.debrid.createResp = &debrid.TorrentInfo{ID: "SF_CANCEL"}
		eCancel.debrid.getResp = &debrid.TorrentInfo{
			ID:     "SF_CANCEL",
			Status: debrid.StatusReady,
			Files:  []debrid.TorrentFile{{ID: "1", Name: "[One Pace][1-2] Romance Dawn 01 [1080p][CAFEBABE].mkv"}},
		}
		eCancel.debrid.dlURL = "https://cdn.torbox.example/sf_cancel.mkv"

		cfgCancel := security.UserConfig{
			Version:       2,
			Providers:     []security.ProviderConfig{{Provider: debrid.ProviderTorBox, APIKey: "tb_cancel_key"}},
			AllowUncached: true,
			Seed:          security.SeedAuto,
		}

		leaderCtx, leaderCancel := context.WithCancel(context.Background())
		leaderErrCh := make(chan error, 1)
		waiterResCh := make(chan struct {
			url string
			err error
		}, 1)

		go func() {
			_, err := eCancel.handler.Service.ResolvePlay(leaderCtx, "onepace:1:1", "regular", debrid.ProviderTorBox, cfgCancel, "")
			leaderErrCh <- err
		}()
		time.Sleep(15 * time.Millisecond)
		go func() {
			u, err := eCancel.handler.Service.ResolvePlay(context.Background(), "onepace:1:1", "regular", debrid.ProviderTorBox, cfgCancel, "")
			waiterResCh <- struct {
				url string
				err error
			}{url: u, err: err}
		}()
		time.Sleep(15 * time.Millisecond)
		leaderCancel()

		if err := <-leaderErrCh; !errors.Is(err, context.Canceled) {
			t.Fatalf("leader err = %v, want context.Canceled", err)
		}
		res := <-waiterResCh
		if res.err != nil || res.url != "https://cdn.torbox.example/sf_cancel.mkv" {
			t.Fatalf("waiter failed after leader cancel: url=%q err=%v", res.url, res.err)
		}
		if eCancel.debrid.createCalls != 1 {
			t.Fatalf("createCalls = %d, want 1", eCancel.debrid.createCalls)
		}
	})

	t.Run("refuses requestdl and malformed download links", func(t *testing.T) {
		badURLs := []string{
			"",
			"not-a-url",
			"ftp://nexus-078.indi.tb-cdn.pw/abc/def",
			"https://api.torbox.app/v1/api/torrents/requestdl?token=" + apiKey,
		}
		for _, bad := range badURLs {
			e.debrid.dlURL = bad
			rr := doReq(e.router, http.MethodGet, "/c/"+tokKey+"/play/onepace:1:1?variant=regular", nil)
			if rr.Code != http.StatusFound || rr.Header().Get("Location") != "/assets/provider_error.mp4" {
				t.Fatalf("url=%q status=%d loc=%q, want 302 /assets/provider_error.mp4", bad, rr.Code, rr.Header().Get("Location"))
			}
			if rr.Header().Get("X-OnePace-Error") != assets.StatusProviderError {
				t.Fatalf("url=%q X-OnePace-Error = %q, want %q", bad, rr.Header().Get("X-OnePace-Error"), assets.StatusProviderError)
			}
			if strings.Contains(rr.Body.String(), apiKey) || strings.Contains(rr.Header().Get("Location"), apiKey) {
				t.Fatalf("url=%q leaked key: loc=%q body=%q", bad, rr.Header().Get("Location"), rr.Body.String())
			}

			rrHTTP := doReq(e.router, http.MethodGet, "/c/"+tokKey+"/play/onepace:1:1?variant=regular&errors=http", nil)
			if rrHTTP.Code != http.StatusBadGateway {
				t.Fatalf("url=%q errors=http status = %d, want 502", bad, rrHTTP.Code)
			}
			if strings.Contains(rrHTTP.Body.String(), apiKey) || rrHTTP.Header().Get("Location") != "" {
				t.Fatalf("url=%q errors=http leaked key or location: loc=%q body=%q", bad, rrHTTP.Header().Get("Location"), rrHTTP.Body.String())
			}
		}
	})

	t.Run("allows TorBox CDN link with token without logging key", func(t *testing.T) {
		e.debrid.dlURL = "https://nexus-078.indi.tb-cdn.pw/abc/def?token=" + apiKey
		rr := doReq(e.router, http.MethodGet, "/c/"+tokKey+"/play/onepace:1:1?variant=regular", nil)
		if rr.Code != http.StatusFound {
			t.Fatalf("status = %d, want 302", rr.Code)
		}
		if loc := rr.Header().Get("Location"); loc != e.debrid.dlURL {
			t.Fatalf("Location = %q, want %q", loc, e.debrid.dlURL)
		}
	})

	t.Run("new torrent not ready redirects to caching.mp4", func(t *testing.T) {
		eNC := newTestEnv(t, "pw", "https://addon.example", "", false, 600)
		tokNC, _ := eNC.codec.Encode(security.UserConfig{
			Version:       2,
			Providers:     []security.ProviderConfig{{Provider: debrid.ProviderTorBox, APIKey: apiKey}},
			AllowUncached: true,
			Seed:          security.SeedAuto,
		})
		eNC.debrid.torrents = nil
		eNC.debrid.createCalls = 0
		eNC.debrid.createResp = &debrid.TorrentInfo{ID: "99"}
		eNC.debrid.getResp = &debrid.TorrentInfo{
			ID:            "99",
			Progress:      0.4,
			DownloadState: "downloading",
			Status:        debrid.StatusDownloading,
		}
		rr := doReq(eNC.router, http.MethodGet, "/c/"+tokNC+"/play/onepace:1:1?variant=regular", nil)
		if rr.Code != http.StatusFound || rr.Header().Get("Location") != "/assets/caching.mp4" {
			t.Fatalf("status=%d loc=%q, want 302 /assets/caching.mp4", rr.Code, rr.Header().Get("Location"))
		}
		if eNC.debrid.createCalls != 1 {
			t.Fatalf("createCalls = %d, want 1", eNC.debrid.createCalls)
		}
	})

	t.Run("create ErrNotCached redirects to uncached_disabled and returns 404 with errors=http", func(t *testing.T) {
		eNC := newTestEnv(t, "pw", "https://addon.example", "", false, 600)
		tokNC, _ := eNC.codec.Encode(security.UserConfig{
			Version:       2,
			Providers:     []security.ProviderConfig{{Provider: debrid.ProviderTorBox, APIKey: apiKey}},
			AllowUncached: true,
			Seed:          security.SeedAuto,
		})
		eNC.debrid.torrents = nil
		eNC.debrid.createErr = debrid.ErrNotCached
		rr := doReq(eNC.router, http.MethodGet, "/c/"+tokNC+"/play/onepace:1:1?variant=regular", nil)
		if rr.Code != http.StatusFound || rr.Header().Get("Location") != "/assets/uncached_disabled.mp4" {
			t.Fatalf("status=%d loc=%q, want 302 /assets/uncached_disabled.mp4", rr.Code, rr.Header().Get("Location"))
		}
		if rr.Header().Get("X-OnePace-Error") != assets.StatusUncachedDisabled {
			t.Fatalf("X-OnePace-Error = %q, want %q", rr.Header().Get("X-OnePace-Error"), assets.StatusUncachedDisabled)
		}

		rrHTTP := doReq(eNC.router, http.MethodGet, "/c/"+tokNC+"/play/onepace:1:1?variant=regular&errors=http", nil)
		if rrHTTP.Code != http.StatusNotFound {
			t.Fatalf("errors=http status = %d, want 404", rrHTTP.Code)
		}
	})

	logs := e.logBuf.String()
	if strings.Contains(logs, apiKey) || strings.Contains(logs, rdKey) || strings.Contains(logs, tokKey) || strings.Contains(logs, tokKeyless) {
		t.Fatalf("secret leaked in logs: %s", logs)
	}
}

func TestPlayErrorMappingAndNegotiation(t *testing.T) {
	const apiKey = "tb_err_map_secret_98765"

	cases := []struct {
		name         string
		setup        func(*testEnv)
		targetSuffix string
		wantClip     string
		wantHTTPCode int
		wantErrCode  string
		wantMsgSub   string
	}{
		{
			name: "ErrNotReady",
			setup: func(env *testEnv) {
				env.debrid.torrents = []debrid.TorrentInfo{{ID: "1", Hash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}}
				env.debrid.getResp = &debrid.TorrentInfo{ID: "1", Progress: 0.2, DownloadState: "downloading", Status: debrid.StatusDownloading}
			},
			targetSuffix: "/play/onepace:1:1?variant=regular",
			wantClip:     "caching.mp4",
			wantHTTPCode: http.StatusAccepted,
			wantErrCode:  assets.StatusCaching,
			wantMsgSub:   "still caching",
		},
		{
			name: "ErrUnauthorized",
			setup: func(env *testEnv) {
				env.debrid.listErr = debrid.ErrUnauthorized
			},
			targetSuffix: "/play/onepace:1:1?variant=regular",
			wantClip:     "auth_error.mp4",
			wantHTTPCode: http.StatusUnauthorized,
			wantErrCode:  assets.StatusAuthError,
			wantMsgSub:   "API key",
		},
		{
			name: "ErrQuotaExceeded",
			setup: func(env *testEnv) {
				env.debrid.listErr = debrid.ErrQuotaExceeded
			},
			targetSuffix: "/play/onepace:1:1?variant=regular",
			wantClip:     "quota_exceeded.mp4",
			wantHTTPCode: http.StatusPaymentRequired,
			wantErrCode:  assets.StatusQuotaExceeded,
			wantMsgSub:   "quota",
		},
		{
			name: "ErrRateLimited",
			setup: func(env *testEnv) {
				env.debrid.listErr = debrid.ErrRateLimited
			},
			targetSuffix: "/play/onepace:1:1?variant=regular",
			wantClip:     "rate_limited.mp4",
			wantHTTPCode: http.StatusTooManyRequests,
			wantErrCode:  assets.StatusRateLimited,
			wantMsgSub:   "rate limited",
		},
		{
			name: "ErrNotCached",
			setup: func(env *testEnv) {
				env.debrid.createErr = debrid.ErrNotCached
			},
			targetSuffix: "/play/onepace:1:1?variant=regular",
			wantClip:     "uncached_disabled.mp4",
			wantHTTPCode: http.StatusNotFound,
			wantErrCode:  assets.StatusUncachedDisabled,
			wantMsgSub:   "not cached",
		},
		{
			name: "ErrFileNotFound",
			setup: func(env *testEnv) {
				env.debrid.createResp = &debrid.TorrentInfo{ID: "9"}
				env.debrid.getResp = &debrid.TorrentInfo{
					ID:     "9",
					Status: debrid.StatusReady,
					Files:  nil,
				}
			},
			targetSuffix: "/play/onepace:1:1?variant=regular",
			wantClip:     "not_found.mp4",
			wantHTTPCode: http.StatusNotFound,
			wantErrCode:  assets.StatusNotFound,
			wantMsgSub:   "not found",
		},
		{
			name:         "missing episode",
			setup:        func(*testEnv) {},
			targetSuffix: "/play/onepace:99:99?variant=regular",
			wantClip:     "not_found.mp4",
			wantHTTPCode: http.StatusNotFound,
			wantErrCode:  assets.StatusNotFound,
			wantMsgSub:   "not found",
		},
		{
			name:         "ErrUnsupportedProvider",
			setup:        func(*testEnv) {},
			targetSuffix: "/play/onepace:1:1?variant=regular&provider=unknownprov",
			wantClip:     "provider_error.mp4",
			wantHTTPCode: http.StatusBadGateway,
			wantErrCode:  assets.StatusProviderError,
			wantMsgSub:   "unavailable",
		},
		{
			name: "upstream provider error scrubs secret",
			setup: func(env *testEnv) {
				env.debrid.listErr = errors.New("upstream 503 for Bearer " + apiKey)
			},
			targetSuffix: "/play/onepace:1:1?variant=regular",
			wantClip:     "provider_error.mp4",
			wantHTTPCode: http.StatusBadGateway,
			wantErrCode:  assets.StatusProviderError,
			wantMsgSub:   "unavailable",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newTestEnv(t, "pw", "https://addon.example", "", false, 600)
			tok, err := env.codec.Encode(security.UserConfig{
				Version:       2,
				Providers:     []security.ProviderConfig{{Provider: debrid.ProviderTorBox, APIKey: apiKey}},
				AllowUncached: true,
				Seed:          security.SeedAuto,
			})
			if err != nil {
				t.Fatalf("encode: %v", err)
			}
			tc.setup(env)

			baseTarget := "/c/" + tok + tc.targetSuffix

			// 1. Default video-player / browser behavior -> 302 to /assets/<clip>.
			rr := doReq(env.router, http.MethodGet, baseTarget, nil)
			if rr.Code != http.StatusFound {
				t.Fatalf("default status = %d, want 302 (body=%s)", rr.Code, rr.Body.String())
			}
			if gotLoc := rr.Header().Get("Location"); gotLoc != "/assets/"+tc.wantClip {
				t.Fatalf("Location = %q, want %q", gotLoc, "/assets/"+tc.wantClip)
			}
			if gotErr := rr.Header().Get("X-OnePace-Error"); gotErr != tc.wantErrCode {
				t.Fatalf("X-OnePace-Error = %q, want %q", gotErr, tc.wantErrCode)
			}
			if rr.Header().Get("Cache-Control") != "no-store" || rr.Header().Get("Referrer-Policy") != "no-referrer" {
				t.Fatalf("headers cc=%q rp=%q", rr.Header().Get("Cache-Control"), rr.Header().Get("Referrer-Policy"))
			}

			// 2. ?errors=http -> exact HTTP status + JSON body.
			sep := "?"
			if strings.Contains(baseTarget, "?") {
				sep = "&"
			}
			rrQuery := doReq(env.router, http.MethodGet, baseTarget+sep+"errors=http", nil)
			if rrQuery.Code != tc.wantHTTPCode {
				t.Fatalf("?errors=http status = %d, want %d", rrQuery.Code, tc.wantHTTPCode)
			}
			if rrQuery.Header().Get("Cache-Control") != "no-store" || rrQuery.Header().Get("Referrer-Policy") != "no-referrer" {
				t.Fatalf("?errors=http headers cc=%q rp=%q", rrQuery.Header().Get("Cache-Control"), rrQuery.Header().Get("Referrer-Policy"))
			}
			var payload map[string]string
			if err := json.Unmarshal(rrQuery.Body.Bytes(), &payload); err != nil {
				t.Fatalf("decode JSON: %v (%s)", err, rrQuery.Body.String())
			}
			if payload["error"] != tc.wantErrCode || !strings.Contains(payload["message"], tc.wantMsgSub) {
				t.Fatalf("payload = %+v, want error=%q message~=%q", payload, tc.wantErrCode, tc.wantMsgSub)
			}

			// 3. Accept: application/json -> exact HTTP status + JSON body.
			rrAccept := doReq(env.router, http.MethodGet, baseTarget, map[string]string{
				"Accept": "application/json",
			})
			if rrAccept.Code != tc.wantHTTPCode {
				t.Fatalf("Accept: application/json status = %d, want %d", rrAccept.Code, tc.wantHTTPCode)
			}
			var acceptPayload map[string]string
			if err := json.Unmarshal(rrAccept.Body.Bytes(), &acceptPayload); err != nil {
				t.Fatalf("decode Accept JSON: %v", err)
			}
			if acceptPayload["error"] != tc.wantErrCode {
				t.Fatalf("acceptPayload = %+v, want error=%q", acceptPayload, tc.wantErrCode)
			}

			logs := env.logBuf.String()
			if strings.Contains(logs, apiKey) || strings.Contains(logs, tok) {
				t.Fatalf("secret leaked in logs: %s", logs)
			}
		})
	}

	e := newTestEnv(t, "pw", "https://addon.example", "", false, 600)
	tok, err := e.codec.Encode(security.UserConfig{
		Version:       2,
		Providers:     []security.ProviderConfig{{Provider: debrid.ProviderTorBox, APIKey: apiKey}},
		AllowUncached: true,
		Seed:          security.SeedAuto,
	})
	if err != nil {
		t.Fatalf("encode: %v", err)
	}

	t.Run("Accept header non-JSON preferences still redirect", func(t *testing.T) {
		e.debrid.listErr = debrid.ErrUnauthorized
		for _, accept := range []string{
			"",
			"*/*",
			"video/mp4, */*;q=0.5",
			"text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
			"text/html, application/json;q=0.8",
			"text/html,application/json;q=0.5",
			"application/json;q=0",
			"application/json;q=invalid",
			"application/json;q=2.0",
			"application/json;q=-0.5",
			"application/json;q=NaN",
		} {
			rr := doReq(e.router, http.MethodGet, "/c/"+tok+"/play/onepace:1:1?variant=regular", map[string]string{
				"Accept": accept,
			})
			if rr.Code != http.StatusFound || rr.Header().Get("Location") != "/assets/auth_error.mp4" {
				t.Fatalf("Accept=%q -> status=%d loc=%q, want 302 /assets/auth_error.mp4", accept, rr.Code, rr.Header().Get("Location"))
			}
		}

		// Explicit higher JSON q= still returns JSON error.
		rrJSON := doReq(e.router, http.MethodGet, "/c/"+tok+"/play/onepace:1:1?variant=regular", map[string]string{
			"Accept": "text/html;q=0.4, application/json;q=0.5",
		})
		if rrJSON.Code != http.StatusUnauthorized {
			t.Fatalf("Accept higher JSON q status = %d, want 401", rrJSON.Code)
		}
	})

	t.Run("token auth failure stays 403 and never redirects", func(t *testing.T) {
		for _, hdrs := range []map[string]string{
			nil,
			{"Accept": "application/json"},
		} {
			rr := doReq(e.router, http.MethodGet, "/c/bad.token.sig/play/onepace:1:1", hdrs)
			if rr.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403", rr.Code)
			}
			if rr.Header().Get("Location") != "" {
				t.Fatalf("unexpected Location on 403: %q", rr.Header().Get("Location"))
			}
		}
	})
}

func TestPlayRateLimit(t *testing.T) {
	e := newTestEnv(t, "", "", "", false, 1)
	tok, _ := e.codec.Encode(security.UserConfig{
		Version:       2,
		Providers:     []security.ProviderConfig{{Provider: debrid.ProviderTorBox, APIKey: "tb_rl_key_1234"}},
		AllowUncached: true,
		Seed:          security.SeedAuto,
	})
	e.debrid.torrents = []debrid.TorrentInfo{{ID: "1", Hash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}}
	e.debrid.getResp = &debrid.TorrentInfo{ID: "1", Progress: 0.1, DownloadState: "downloading", Status: debrid.StatusDownloading}

	rr1 := doReq(e.router, http.MethodGet, "/c/"+tok+"/play/onepace:1:1", nil)
	if rr1.Code != http.StatusFound {
		t.Fatalf("first request status = %d, want 302", rr1.Code)
	}
	rr2 := doReq(e.router, http.MethodGet, "/c/"+tok+"/play/onepace:1:1", nil)
	if rr2.Code != http.StatusTooManyRequests {
		t.Fatalf("second request status = %d, want 429", rr2.Code)
	}
}

func TestAdminReloadAndAssets(t *testing.T) {
	t.Run("admin reload disabled when token unset", func(t *testing.T) {
		e := newTestEnv(t, "", "", "", false, 60)
		rr := doReq(e.router, http.MethodPost, "/admin/reload", nil)
		if rr.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rr.Code)
		}
	})

	t.Run("admin reload auth and reload", func(t *testing.T) {
		e := newTestEnv(t, "", "", "reload-secret", false, 60)

		rr := doReq(e.router, http.MethodPost, "/admin/reload", map[string]string{
			"Authorization": "Bearer wrong",
		})
		if rr.Code != http.StatusUnauthorized {
			t.Fatalf("bad token status = %d, want 401", rr.Code)
		}

		writeFixture(t, e.dataDir, "Romance Dawn 01 Reloaded")
		rr = doReq(e.router, http.MethodPost, "/admin/reload", map[string]string{
			"Authorization": "Bearer reload-secret",
		})
		if rr.Code != http.StatusOK {
			t.Fatalf("reload status = %d, want 200", rr.Code)
		}
		ep, ok := e.store.Episode("onepace:1:1")
		if !ok || ep.Title != "Romance Dawn 01 Reloaded" {
			t.Fatalf("expected reloaded episode title, got ok=%v title=%q", ok, ep.Title)
		}
	})

	t.Run("healthz, static, status video assets", func(t *testing.T) {
		e := newTestEnv(t, "", "", "", false, 60)

		// Unloaded store must return 503 unavailable.
		emptyStore := catalog.NewStore()
		emptyHandler := &addon.Handler{
			Service: &addon.Service{
				Store:   emptyStore,
				Debrid:  e.reg,
				Cache:   e.cache,
				Codec:   e.codec,
				Logger:  logging.New("error", "json", io.Discard),
				Version: "1.0.0",
			},
			DataDir: e.dataDir,
		}
		emptyRouter := chi.NewRouter()
		emptyHandler.Mount(emptyRouter)

		rrUnloaded := doReq(emptyRouter, http.MethodGet, "/healthz", nil)
		if rrUnloaded.Code != http.StatusServiceUnavailable {
			t.Fatalf("unloaded healthz status = %d, want 503 (%s)", rrUnloaded.Code, rrUnloaded.Body.String())
		}
		if !strings.Contains(rrUnloaded.Body.String(), `"status":"unavailable"`) {
			t.Fatalf("unloaded healthz body = %s, want status:unavailable", rrUnloaded.Body.String())
		}

		// Nil store must also return 503 unavailable.
		emptyHandler.Service.Store = nil
		rrNil := doReq(emptyRouter, http.MethodGet, "/healthz", nil)
		if rrNil.Code != http.StatusServiceUnavailable {
			t.Fatalf("nil store healthz status = %d, want 503 (%s)", rrNil.Code, rrNil.Body.String())
		}
		if !strings.Contains(rrNil.Body.String(), `"status":"unavailable"`) {
			t.Fatalf("nil store healthz body = %s, want status:unavailable", rrNil.Body.String())
		}

		rr := doReq(e.router, http.MethodGet, "/healthz", nil)
		if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"episodes":2`) || !strings.Contains(rr.Body.String(), `"status":"ok"`) {
			t.Fatalf("healthz = %d %s", rr.Code, rr.Body.String())
		}

		rr = doReq(e.router, http.MethodGet, "/static/subs/ep1.srt", nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("static status = %d", rr.Code)
		}
		if rr.Header().Get("Cache-Control") != "public, max-age=86400" {
			t.Fatalf("unexpected cache-control: %q", rr.Header().Get("Cache-Control"))
		}

		rr = doReq(e.router, http.MethodGet, "/static/subs", nil)
		if rr.Code != http.StatusNotFound {
			t.Fatalf("dir listing status = %d, want 404", rr.Code)
		}

		rr = doReq(e.router, http.MethodGet, "/static/../data/index.json", nil)
		if rr.Code != http.StatusNotFound {
			t.Fatalf("traversal status = %d, want 404", rr.Code)
		}

		// Symlink escaping static/ must be rejected with 404.
		outsideFile := filepath.Join(e.dataDir, "secret.txt")
		if err := os.WriteFile(outsideFile, []byte("top-secret"), 0o644); err != nil {
			t.Fatalf("write outside file: %v", err)
		}
		escapeLink := filepath.Join(e.dataDir, "static", "escape.txt")
		if err := os.Symlink(outsideFile, escapeLink); err != nil {
			t.Fatalf("symlink escape: %v", err)
		}
		rrEscape := doReq(e.router, http.MethodGet, "/static/escape.txt", nil)
		if rrEscape.Code != http.StatusNotFound {
			t.Fatalf("symlink escape status = %d, want 404 (body=%q)", rrEscape.Code, rrEscape.Body.String())
		}

		// Symlink staying strictly inside static/ is permitted.
		insideLink := filepath.Join(e.dataDir, "static", "ep1_alias.srt")
		if err := os.Symlink(filepath.Join(e.dataDir, "static", "subs", "ep1.srt"), insideLink); err != nil {
			t.Fatalf("symlink inside: %v", err)
		}
		rrInside := doReq(e.router, http.MethodGet, "/static/ep1_alias.srt", nil)
		if rrInside.Code != http.StatusOK {
			t.Fatalf("inside symlink status = %d, want 200", rrInside.Code)
		}

		for _, name := range assets.StatusVideoNames() {
			wantBytes, ok := assets.StatusVideo(name)
			if !ok {
				t.Fatalf("StatusVideo(%q) missing", name)
			}

			rrFull := doReq(e.router, http.MethodGet, "/assets/"+name, nil)
			if rrFull.Code != http.StatusOK {
				t.Fatalf("GET /assets/%s status = %d, want 200", name, rrFull.Code)
			}
			if rrFull.Header().Get("Content-Type") != "video/mp4" {
				t.Fatalf("/assets/%s content-type = %q, want video/mp4", name, rrFull.Header().Get("Content-Type"))
			}
			if rrFull.Header().Get("Access-Control-Allow-Origin") != "*" {
				t.Fatalf("/assets/%s CORS = %q, want *", name, rrFull.Header().Get("Access-Control-Allow-Origin"))
			}
			if rrFull.Header().Get("Cache-Control") != "public, max-age=3600" {
				t.Fatalf("/assets/%s Cache-Control = %q, want public, max-age=3600", name, rrFull.Header().Get("Cache-Control"))
			}
			if !bytes.Equal(rrFull.Body.Bytes(), wantBytes) {
				t.Fatalf("/assets/%s body mismatch", name)
			}

			rrRange := doReq(e.router, http.MethodGet, "/assets/"+name, map[string]string{
				"Range": "bytes=0-15",
			})
			if rrRange.Code != http.StatusPartialContent {
				t.Fatalf("range /assets/%s status = %d, want 206", name, rrRange.Code)
			}
			if rrRange.Header().Get("Content-Type") != "video/mp4" {
				t.Fatalf("range /assets/%s content-type = %q, want video/mp4", name, rrRange.Header().Get("Content-Type"))
			}
			body, _ := io.ReadAll(rrRange.Body)
			if !bytes.Equal(body, wantBytes[:16]) {
				t.Fatalf("range /assets/%s body mismatch", name)
			}
		}

		for _, badPath := range []string{
			"/assets/../secret",
			"/assets/..%2Fsecret",
			"/assets/unknown.mp4",
			"/assets/caching",
			"/assets/auth_error",
		} {
			rrBad := doReq(e.router, http.MethodGet, badPath, nil)
			if rrBad.Code != http.StatusNotFound {
				t.Fatalf("GET %s status = %d, want 404", badPath, rrBad.Code)
			}
		}
	})
}

func TestSubtitleBaseURLAndReloadFunc(t *testing.T) {
	const apiKey = "tb_sub_cdn_key_12345"
	e := newTestEnv(t, "", "https://addon.example", "reload-secret", false, 60)
	e.handler.Service.SubtitleBaseURL = "https://cdn.example.pages.dev/"
	e.debrid.cachedMap = map[string]debrid.CachedResult{
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa": {InfoHash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Cached: true},
	}

	tok, err := e.codec.Encode(security.UserConfig{
		Version:       2,
		Providers:     []security.ProviderConfig{{Provider: debrid.ProviderTorBox, APIKey: apiKey}},
		AllowUncached: false,
		P2PFallback:   true,
		Seed:          security.SeedAuto,
	})
	if err != nil {
		t.Fatalf("encode: %v", err)
	}

	rr := doReq(e.router, http.MethodGet, "/c/"+tok+"/stream/series/onepace:1:1.json", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("stream status = %d, want 200", rr.Code)
	}
	var resp addon.StreamResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode stream: %v", err)
	}
	if len(resp.Streams) < 2 {
		t.Fatalf("expected TorBox and P2P streams, got %d", len(resp.Streams))
	}
	if !strings.HasPrefix(resp.Streams[0].URL, "https://addon.example/c/"+tok+"/play/") {
		t.Fatalf("play URL = %q, want addon.example host", resp.Streams[0].URL)
	}
	wantSub := "https://cdn.example.pages.dev/static/subs/ep1.srt"
	if len(resp.Streams[0].Subtitles) != 1 || resp.Streams[0].Subtitles[0].URL != wantSub {
		t.Fatalf("torbox subtitle URL = %+v, want %q", resp.Streams[0].Subtitles, wantSub)
	}
	if len(resp.Streams[1].Subtitles) != 1 || resp.Streams[1].Subtitles[0].URL != wantSub {
		t.Fatalf("p2p subtitle URL = %+v, want %q", resp.Streams[1].Subtitles, wantSub)
	}

	called := false
	e.handler.ReloadFunc = func(context.Context) error {
		called = true
		return nil
	}
	rr = doReq(e.router, http.MethodPost, "/admin/reload", map[string]string{
		"Authorization": "Bearer reload-secret",
	})
	if rr.Code != http.StatusOK || !called {
		t.Fatalf("admin reload: status=%d called=%v, want 200 true", rr.Code, called)
	}

	e.handler.ReloadFunc = func(context.Context) error {
		return errors.New("sync boom")
	}
	rr = doReq(e.router, http.MethodPost, "/admin/reload", map[string]string{
		"Authorization": "Bearer reload-secret",
	})
	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("admin reload error status = %d, want 500", rr.Code)
	}
}

func TestPixeldrainStreamsAndModes(t *testing.T) {
	const apiKey = "tb_pd_test_key_999"
	e := newTestEnv(t, "", "https://addon.example", "", false, 60)

	idxPath := filepath.Join(e.dataDir, "data", "index.json")
	idx := catalog.Index{
		SchemaVersion: 1,
		GeneratedAt:   "2026-01-01T00:00:00Z",
		Episodes: map[string]catalog.EpisodeEntry{
			"RO_1": {
				ID:            "RO_1",
				Season:        1,
				Episode:       1,
				Arc:           "Romance Dawn",
				Title:         "Romance Dawn 01",
				MangaChapters: "1-2",
				Variants: []catalog.StreamVariant{
					{
						Variant:      "regular",
						Source:       "onepace",
						InfoHash:     "1111111111111111111111111111111111111111",
						FileIdx:      intPtr(0),
						FileName:     "RO_01.mkv",
						FileSize:     500 * 1024 * 1024,
						Resolution:   "1080p",
						AudioTracks:  []string{"ja", "en"},
						PixeldrainID: "AbC123xy",
						Subtitles: []catalog.SubtitleRef{
							{ID: "en-1", Lang: "eng", Path: "static/subs/ep1.srt"},
						},
					},
					{
						Variant:      "extended",
						Source:       "onepace",
						InfoHash:     "2222222222222222222222222222222222222222",
						FileIdx:      intPtr(0),
						FileName:     "RO_01_ext.mkv",
						Resolution:   "1080p",
						PixeldrainID: "../bad?token=x",
					},
				},
			},
		},
	}
	b, err := json.Marshal(idx)
	if err != nil {
		t.Fatalf("marshal index: %v", err)
	}
	if err := os.WriteFile(idxPath, b, 0o644); err != nil {
		t.Fatalf("write index: %v", err)
	}
	if err := e.store.Load(e.dataDir); err != nil {
		t.Fatalf("reload store: %v", err)
	}

	e.debrid.cachedMap = map[string]debrid.CachedResult{
		"1111111111111111111111111111111111111111": {InfoHash: "1111111111111111111111111111111111111111", Cached: true},
		"2222222222222222222222222222222222222222": {InfoHash: "2222222222222222222222222222222222222222", Cached: false},
	}

	// Mode: always -> [TB+], [PD], [P2P], [P2P]
	tokAlways, _ := e.codec.Encode(security.UserConfig{
		Version:        2,
		Providers:      []security.ProviderConfig{{Provider: debrid.ProviderTorBox, APIKey: apiKey}},
		AllowUncached:  false,
		P2PFallback:    true,
		Seed:           security.SeedAuto,
		PixeldrainMode: security.PixeldrainAlways,
	})
	rr := doReq(e.router, http.MethodGet, "/c/"+tokAlways+"/stream/series/RO_1.json", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	var resp addon.StreamResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Streams) != 4 {
		t.Fatalf("len(streams) = %d, want 4: %+v", len(resp.Streams), resp.Streams)
	}
	if !strings.HasPrefix(resp.Streams[0].Name, "[TB+]") {
		t.Fatalf("stream[0] = %q, want [TB+]", resp.Streams[0].Name)
	}
	pd := resp.Streams[1]
	if pd.Name != "[PD] One Pace 1080p" || pd.URL != "https://pixeldrain.net/api/file/AbC123xy" {
		t.Fatalf("unexpected pd stream: %+v", pd)
	}
	if !strings.Contains(pd.Title, "Dual Audio") || !strings.Contains(pd.Title, "Direct HTTPS (Pixeldrain)") {
		t.Fatalf("pd.Title missing badges: %q", pd.Title)
	}
	if len(pd.Subtitles) != 1 || pd.Subtitles[0].URL != "https://addon.example/static/subs/ep1.srt" {
		t.Fatalf("pd.Subtitles = %+v", pd.Subtitles)
	}
	if pd.BehaviorHints == nil || pd.BehaviorHints.BingeGroup != "onepace-debrid-pd-onepace-regular" || pd.BehaviorHints.Filename != "RO_01.mkv" {
		t.Fatalf("pd.BehaviorHints = %+v", pd.BehaviorHints)
	}

	// Mode: fallback with cached debrid -> [PD] omitted!
	tokFallback, _ := e.codec.Encode(security.UserConfig{
		Version:        2,
		Providers:      []security.ProviderConfig{{Provider: debrid.ProviderTorBox, APIKey: apiKey}},
		AllowUncached:  false,
		P2PFallback:    false,
		Seed:           security.SeedAuto,
		PixeldrainMode: security.PixeldrainFallback,
	})
	rr = doReq(e.router, http.MethodGet, "/c/"+tokFallback+"/stream/series/RO_1.json", nil)
	_ = json.Unmarshal(rr.Body.Bytes(), &resp)
	for _, st := range resp.Streams {
		if strings.HasPrefix(st.Name, "[PD]") {
			t.Fatalf("fallback mode must omit [PD] when cached debrid exists: %+v", resp.Streams)
		}
	}

	// Mode: fallback WITHOUT cached debrid -> [PD] emitted!
	e.debrid.cachedMap["1111111111111111111111111111111111111111"] = debrid.CachedResult{InfoHash: "1111111111111111111111111111111111111111", Cached: false}
	e.cache.Set(debrid.ProviderTorBox, "1111111111111111111111111111111111111111", false)
	rr = doReq(e.router, http.MethodGet, "/c/"+tokFallback+"/stream/series/RO_1.json", nil)
	_ = json.Unmarshal(rr.Body.Bytes(), &resp)
	if len(resp.Streams) != 1 || !strings.HasPrefix(resp.Streams[0].Name, "[PD]") {
		t.Fatalf("expected [PD] stream in fallback mode when uncached, got %+v", resp.Streams)
	}

	// Mode: off -> [PD] never emitted!
	tokOff, _ := e.codec.Encode(security.UserConfig{
		Version:        2,
		Providers:      []security.ProviderConfig{{Provider: debrid.ProviderTorBox, APIKey: apiKey}},
		AllowUncached:  false,
		P2PFallback:    true,
		Seed:           security.SeedAuto,
		PixeldrainMode: security.PixeldrainOff,
	})
	rr = doReq(e.router, http.MethodGet, "/c/"+tokOff+"/stream/series/RO_1.json", nil)
	_ = json.Unmarshal(rr.Body.Bytes(), &resp)
	for _, st := range resp.Streams {
		if strings.HasPrefix(st.Name, "[PD]") {
			t.Fatalf("off mode must never emit [PD]: %+v", resp.Streams)
		}
	}

	// Verify invalid PixeldrainID variants (empty, whitespace, traversal, query).
	for _, bad := range []string{"", "abc 123", "abc/def", "abc?x=1", "abc-123"} {
		idx.Episodes["RO_1"].Variants[0].PixeldrainID = bad
		idx.Episodes["RO_1"].Variants[1].PixeldrainID = ""
		b, _ := json.Marshal(idx)
		_ = os.WriteFile(idxPath, b, 0o644)
		_ = e.store.Load(e.dataDir)
		rr = doReq(e.router, http.MethodGet, "/stream/series/RO_1.json", nil)
		if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode bad=%q: %v", bad, err)
		}
		for _, st := range resp.Streams {
			if strings.HasPrefix(st.Name, "[PD]") {
				t.Fatalf("bad pixeldrainId=%q should be skipped, got stream %+v", bad, st)
			}
		}
	}
}

func TestMultiSeriesAddonRoutingAndManifest(t *testing.T) {
	e := newTestEnv(t, "", "https://addon.example", "", false, 60)

	catJSON, _ := json.Marshal(catalog.CatalogResponse{
		Metas: []catalog.CatalogItem{
			{Type: "series", ID: "onepace", Name: "One Pace", Genres: []string{"One Pace"}},
			{Type: "series", ID: "muhnpace", Name: "Muhn Pace", Genres: []string{"Alternative Edits"}},
			{Type: "series", ID: "onigashima", Name: "Onigashima Paced", Genres: []string{"Alternative Edits"}},
			{Type: "series", ID: "kumashaved", Name: "Shaved Egghead & Kuma Cut", Genres: []string{"Alternative Edits"}},
		},
	})
	onePaceMeta, _ := json.Marshal(catalog.MetaResponse{
		Meta: catalog.Meta{
			ID:     "onepace",
			Type:   "series",
			Name:   "One Pace",
			Videos: []catalog.Video{{Season: 0, Episode: 1, ID: "SPEC_1", Title: "Special 1", IsSpecial: true}},
		},
	})
	muhnMeta, _ := json.Marshal(catalog.MetaResponse{
		Meta: catalog.Meta{
			ID:     "muhnpace",
			Type:   "series",
			Name:   "Muhn Pace",
			Videos: []catalog.Video{{Season: 1, Episode: 1, ID: "MUHN_1", Title: "Muhn Ep 1"}},
		},
	})
	onigMeta, _ := json.Marshal(catalog.MetaResponse{
		Meta: catalog.Meta{
			ID:     "onigashima",
			Type:   "series",
			Name:   "Onigashima Paced",
			Videos: []catalog.Video{{Season: 1, Episode: 1, ID: "ONIG_1", Title: "Onigashima 1"}},
		},
	})
	kumaMeta, _ := json.Marshal(catalog.MetaResponse{
		Meta: catalog.Meta{
			ID:     "kumashaved",
			Type:   "series",
			Name:   "Shaved Egghead & Kuma Cut",
			Videos: []catalog.Video{{Season: 1, Episode: 1, ID: "KUMA_1", Title: "Kuma Cut 1"}},
		},
	})
	idxJSON, _ := json.Marshal(catalog.Index{
		SchemaVersion: 1,
		GeneratedAt:   "2026-01-01T00:00:00Z",
		Episodes: map[string]catalog.EpisodeEntry{
			"RO_1":   {ID: "RO_1", Season: 1, Episode: 1, Arc: "Romance Dawn", Title: "RD 1"},
			"SPEC_1": {ID: "SPEC_1", Season: 0, Episode: 1, Arc: "Specials", Title: "Special 1"},
			"COV_1":  {ID: "COV_1", Season: 7, Episode: 2, Arc: "Cover Stories", Title: "[Cover Story] Buggy"},
			"MUHN_1": {ID: "MUHN_1", SeriesID: "muhnpace", Season: 1, Episode: 1, Arc: "Romance Dawn", Title: "Muhn Ep 1"},
			"ONIG_1": {ID: "ONIG_1", SeriesID: "onigashima", Season: 1, Episode: 1, Arc: "Wano", Title: "Onigashima 1"},
			"KUMA_1": {ID: "KUMA_1", SeriesID: "kumashaved", Season: 1, Episode: 1, Arc: "Egghead", Title: "Kuma Cut 1"},
		},
	})

	err := e.store.LoadBytesMulti(catJSON, map[string][]byte{
		"onepace":    onePaceMeta,
		"muhnpace":   muhnMeta,
		"onigashima": onigMeta,
		"kumashaved": kumaMeta,
	}, idxJSON)
	if err != nil {
		t.Fatalf("LoadBytesMulti: %v", err)
	}

	// 1. Dynamic manifest check: meta.IDPrefixes, genre extra Options, streamIDPrefixes.
	rr := doReq(e.router, http.MethodGet, "/manifest.json", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("manifest status = %d", rr.Code)
	}
	var m addon.Manifest
	if err := json.Unmarshal(rr.Body.Bytes(), &m); err != nil {
		t.Fatalf("decode manifest: %v", err)
	}
	if len(m.Catalogs) != 1 || len(m.Catalogs[0].Extra) != 2 {
		t.Fatalf("unexpected catalog extras: %+v", m.Catalogs)
	}
	if m.Catalogs[0].Extra[0].Name != "search" || m.Catalogs[0].Extra[1].Name != "genre" {
		t.Fatalf("expected search + genre extras, got %+v", m.Catalogs[0].Extra)
	}
	if !slices.Equal(m.Catalogs[0].Extra[1].Options, []string{"One Pace", "Alternative Edits"}) {
		t.Fatalf("genre options = %v, want [One Pace Alternative Edits]", m.Catalogs[0].Extra[1].Options)
	}

	resBytes, _ := json.Marshal(m.Resources)
	var rawRes []json.RawMessage
	_ = json.Unmarshal(resBytes, &rawRes)
	var gotMeta, gotStream addon.ManifestResource
	for _, rm := range rawRes {
		var r addon.ManifestResource
		if json.Unmarshal(rm, &r) == nil {
			switch r.Name {
			case "meta":
				gotMeta = r
			case "stream":
				gotStream = r
			}
		}
	}
	wantMetaPrefixes := []string{"kumashaved", "muhnpace", "onepace", "onigashima"}
	if !slices.Equal(gotMeta.IDPrefixes, wantMetaPrefixes) {
		t.Fatalf("meta.IDPrefixes = %v, want %v", gotMeta.IDPrefixes, wantMetaPrefixes)
	}
	wantStreamPrefixes := []string{"COV_", "KUMA_", "MUHN_", "ONIG_", "RO_", "SPEC_"}
	if !slices.Equal(gotStream.IDPrefixes, wantStreamPrefixes) {
		t.Fatalf("stream.IDPrefixes = %v, want %v", gotStream.IDPrefixes, wantStreamPrefixes)
	}

	// 2. Genre + search catalog filtering (both keyless and tokenized).
	tok, err := e.codec.Encode(security.DefaultUserConfig())
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	for _, path := range []string{
		"/catalog/series/seriesCatalog/genre=Alternative%20Edits.json",
		"/c/" + tok + "/catalog/series/seriesCatalog/genre=Alternative%20Edits.json",
	} {
		rr = doReq(e.router, http.MethodGet, path, nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d", path, rr.Code)
		}
		var cat catalog.CatalogResponse
		if err := json.Unmarshal(rr.Body.Bytes(), &cat); err != nil {
			t.Fatalf("decode catalog: %v", err)
		}
		if len(cat.Metas) != 3 {
			t.Fatalf("GET %s len(metas) = %d, want 3: %+v", path, len(cat.Metas), cat.Metas)
		}
	}

	rr = doReq(e.router, http.MethodGet, "/catalog/series/seriesCatalog/genre=Alternative%20Edits&search=muhn.json", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("combined filter status = %d", rr.Code)
	}
	var filtered catalog.CatalogResponse
	_ = json.Unmarshal(rr.Body.Bytes(), &filtered)
	if len(filtered.Metas) != 1 || filtered.Metas[0].ID != "muhnpace" {
		t.Fatalf("combined filter got %+v, want [muhnpace]", filtered.Metas)
	}

	// 3. /meta/series/{id} routing (200 for known edits, 404 for unknown / unsafe).
	for _, tc := range []struct {
		path     string
		wantCode int
		wantID   string
	}{
		{"/meta/series/onepace.json", http.StatusOK, "onepace"},
		{"/meta/series/muhnpace.json", http.StatusOK, "muhnpace"},
		{"/c/" + tok + "/meta/series/onigashima.json", http.StatusOK, "onigashima"},
		{"/meta/series/unknown.json", http.StatusNotFound, ""},
		{"/c/" + tok + "/meta/series/unknown.json", http.StatusNotFound, ""},
		{"/meta/series/bad.id.json", http.StatusNotFound, ""},
	} {
		rr = doReq(e.router, http.MethodGet, tc.path, nil)
		if rr.Code != tc.wantCode {
			t.Fatalf("GET %s status = %d, want %d (body=%s)", tc.path, rr.Code, tc.wantCode, rr.Body.String())
		}
		if tc.wantCode == http.StatusOK {
			var mr catalog.MetaResponse
			if err := json.Unmarshal(rr.Body.Bytes(), &mr); err != nil {
				t.Fatalf("decode meta %s: %v", tc.path, err)
			}
			if mr.Meta.ID != tc.wantID {
				t.Fatalf("GET %s Meta.ID = %q, want %q", tc.path, mr.Meta.ID, tc.wantID)
			}
		}
	}
}
