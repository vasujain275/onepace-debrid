package addon_test

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"
	"github.com/vasujain275/onepace-debrid/internal/addon"
	"github.com/vasujain275/onepace-debrid/internal/assets"
	"github.com/vasujain275/onepace-debrid/internal/catalog"
	"github.com/vasujain275/onepace-debrid/internal/configure"
	"github.com/vasujain275/onepace-debrid/internal/debrid"
	"github.com/vasujain275/onepace-debrid/internal/debrid/realdebrid"
	"github.com/vasujain275/onepace-debrid/internal/debrid/torbox"
	"github.com/vasujain275/onepace-debrid/internal/logging"
	"github.com/vasujain275/onepace-debrid/internal/middleware"
	"github.com/vasujain275/onepace-debrid/internal/security"
)

const (
	e2eRegularHash  = "1111111111111111111111111111111111111111"
	e2eExtendedHash = "2222222222222222222222222222222222222222"
	e2eRegularFile  = "[One Pace][1-2] Romance Dawn 01 [1080p][CAFEBABE].mkv"
	e2eExtendedFile = "[One Pace][1-2] Romance Dawn 01 Extended [1080p][DEADBEEF].mkv"
	e2eAPIKey       = "tb_e2e_secret_key_9f8e7d6c5b4a"
	e2ePassword     = "e2e_addon_pw_s3cr3t!"
	e2eReloadToken  = "e2e_reload_bearer_token"
)

var e2eManifestTokenRe = regexp.MustCompile(`/c/([^/"'\s]+)/manifest\.json`)

type e2eSafeBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *e2eSafeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *e2eSafeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type e2eMockFile struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
}

type e2eMockTorrent struct {
	ID            int           `json:"id"`
	Hash          string        `json:"hash"`
	Name          string        `json:"name"`
	Progress      float64       `json:"progress"`
	DownloadState string        `json:"download_state"`
	Cached        bool          `json:"cached"`
	Files         []e2eMockFile `json:"files"`
}

type e2eMockTorBox struct {
	srv *httptest.Server

	mu             sync.Mutex
	expectedKey    string
	cachedHashes   map[string]bool
	filesByHash    map[string][]e2eMockFile
	torrentsByID   map[int]*e2eMockTorrent
	nextID         int
	createCalls    int
	requestDLCalls int
	lastRequestDL  url.Values
	dlTokenQuery   bool
}

func newE2EMockTorBox(t *testing.T, expectedKey string) *e2eMockTorBox {
	t.Helper()
	m := &e2eMockTorBox{
		expectedKey:  expectedKey,
		cachedHashes: make(map[string]bool),
		filesByHash: map[string][]e2eMockFile{
			e2eRegularHash: {
				{ID: 101, Name: e2eRegularFile, Size: 420 * 1024 * 1024},
			},
			e2eExtendedHash: {
				{ID: 202, Name: e2eExtendedFile, Size: 1500 * 1024 * 1024},
			},
		},
		torrentsByID: make(map[int]*e2eMockTorrent),
		nextID:       10,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/user/me", m.handleUserMe)
	mux.HandleFunc("/torrents/checkcached", m.handleCheckCached)
	mux.HandleFunc("/torrents/mylist", m.handleMyList)
	mux.HandleFunc("/torrents/createtorrent", m.handleCreateTorrent)
	mux.HandleFunc("/torrents/requestdl", m.handleRequestDL)

	m.srv = httptest.NewServer(mux)
	t.Cleanup(m.srv.Close)
	return m
}

func (m *e2eMockTorBox) setCached(hash string, cached bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cachedHashes[strings.ToLower(hash)] = cached
}

func (m *e2eMockTorBox) setTorrentReady(hash string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	h := strings.ToLower(hash)
	for _, tr := range m.torrentsByID {
		if tr.Hash == h {
			tr.Progress = 1.0
			tr.DownloadState = "completed"
			tr.Cached = true
			if len(tr.Files) == 0 {
				tr.Files = append([]e2eMockFile(nil), m.filesByHash[h]...)
			}
		}
	}
}

func (m *e2eMockTorBox) stats() (createCalls, dlCalls int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.createCalls, m.requestDLCalls
}

func (m *e2eMockTorBox) torrentIDByHash(hash string) (int, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	h := strings.ToLower(hash)
	for id, tr := range m.torrentsByID {
		if tr.Hash == h {
			return id, true
		}
	}
	return 0, false
}

func (m *e2eMockTorBox) authorizeBearer(r *http.Request) bool {
	auth := r.Header.Get("Authorization")
	return auth == "Bearer "+m.expectedKey
}

func e2eWriteJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func (m *e2eMockTorBox) handleUserMe(w http.ResponseWriter, r *http.Request) {
	if !m.authorizeBearer(r) {
		e2eWriteJSON(w, http.StatusUnauthorized, map[string]any{"success": false, "error": "AUTH_ERROR"})
		return
	}
	e2eWriteJSON(w, http.StatusOK, map[string]any{"success": true, "data": map[string]any{"id": 1}})
}

func (m *e2eMockTorBox) handleCheckCached(w http.ResponseWriter, r *http.Request) {
	if !m.authorizeBearer(r) {
		e2eWriteJSON(w, http.StatusUnauthorized, map[string]any{"success": false, "error": "AUTH_ERROR"})
		return
	}
	hashes := strings.Split(r.URL.Query().Get("hash"), ",")
	data := make(map[string]any)
	m.mu.Lock()
	for _, raw := range hashes {
		h := strings.ToLower(strings.TrimSpace(raw))
		if h == "" {
			continue
		}
		if m.cachedHashes[h] {
			data[h] = map[string]any{"hash": h, "name": h, "files": m.filesByHash[h]}
		}
	}
	m.mu.Unlock()
	e2eWriteJSON(w, http.StatusOK, map[string]any{"success": true, "data": data})
}

func (m *e2eMockTorBox) handleMyList(w http.ResponseWriter, r *http.Request) {
	if !m.authorizeBearer(r) {
		e2eWriteJSON(w, http.StatusUnauthorized, map[string]any{"success": false, "error": "AUTH_ERROR"})
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if idStr := strings.TrimSpace(r.URL.Query().Get("id")); idStr != "" {
		id, err := strconv.Atoi(idStr)
		if err != nil {
			e2eWriteJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": "BAD_ID"})
			return
		}
		tr, ok := m.torrentsByID[id]
		if !ok {
			e2eWriteJSON(w, http.StatusOK, map[string]any{"success": true, "data": nil})
			return
		}
		cp := *tr
		cp.Files = append([]e2eMockFile(nil), tr.Files...)
		e2eWriteJSON(w, http.StatusOK, map[string]any{"success": true, "data": cp})
		return
	}

	out := make([]e2eMockTorrent, 0, len(m.torrentsByID))
	for _, tr := range m.torrentsByID {
		cp := *tr
		cp.Files = append([]e2eMockFile(nil), tr.Files...)
		out = append(out, cp)
	}
	e2eWriteJSON(w, http.StatusOK, map[string]any{"success": true, "data": out})
}

func (m *e2eMockTorBox) handleCreateTorrent(w http.ResponseWriter, r *http.Request) {
	if !m.authorizeBearer(r) {
		e2eWriteJSON(w, http.StatusUnauthorized, map[string]any{"success": false, "error": "AUTH_ERROR"})
		return
	}
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		e2eWriteJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": "BAD_FORM"})
		return
	}
	magnet := r.FormValue("magnet")
	cachedOnly := r.FormValue("add_only_if_cached") == "true"
	hash := e2eExtractBTIH(magnet)

	m.mu.Lock()
	defer m.mu.Unlock()
	m.createCalls++

	isCached := m.cachedHashes[hash]
	if cachedOnly && !isCached {
		e2eWriteJSON(w, http.StatusNotFound, map[string]any{"success": false, "error": "DOWNLOAD_NOT_CACHED"})
		return
	}

	id := m.nextID
	m.nextID++
	tr := &e2eMockTorrent{
		ID:            id,
		Hash:          hash,
		Name:          "torrent-" + strconv.Itoa(id),
		Progress:      0.25,
		DownloadState: "downloading",
		Cached:        isCached,
	}
	if isCached {
		tr.Progress = 1.0
		tr.DownloadState = "completed"
		tr.Files = append([]e2eMockFile(nil), m.filesByHash[hash]...)
	}
	m.torrentsByID[id] = tr
	e2eWriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"torrent_id": id,
			"hash":       hash,
		},
	})
}

func (m *e2eMockTorBox) handleRequestDL(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("token") != m.expectedKey {
		e2eWriteJSON(w, http.StatusUnauthorized, map[string]any{"success": false, "error": "AUTH_ERROR"})
		return
	}
	if q.Get("redirect") != "false" {
		e2eWriteJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": "EXPECTED_REDIRECT_FALSE"})
		return
	}
	torrentID := q.Get("torrent_id")
	fileID := q.Get("file_id")

	m.mu.Lock()
	m.requestDLCalls++
	m.lastRequestDL = q
	withToken := m.dlTokenQuery
	m.mu.Unlock()

	signed := fmt.Sprintf("https://cdn.mock-torbox.test/dl/%s/%s?exp=9999999999&sig=mock_sig_ok", torrentID, fileID)
	if withToken {
		signed = fmt.Sprintf("https://nexus-078.indi.tb-cdn.pw/%s/%s?token=%s", torrentID, fileID, url.QueryEscape(m.expectedKey))
	}
	e2eWriteJSON(w, http.StatusOK, map[string]any{"success": true, "data": signed})
}

func e2eExtractBTIH(magnet string) string {
	u, err := url.Parse(magnet)
	if err != nil {
		return ""
	}
	xt := strings.ToLower(u.Query().Get("xt"))
	return strings.TrimPrefix(xt, "urn:btih:")
}

type e2eEnv struct {
	dataDir  string
	store    *catalog.Store
	codec    *security.ConfigCodec
	torbox   *e2eMockTorBox
	registry *debrid.Registry
	logBuf   *e2eSafeBuffer
	router   chi.Router
	public   string
}

func e2eWriteFixture(t *testing.T, dataDir, epTitle string) {
	t.Helper()
	writeAtomic := func(rel string, v any) {
		p := filepath.Join(dataDir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", p, err)
		}
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("marshal %s: %v", rel, err)
		}
		tmp := p + ".tmp"
		if err := os.WriteFile(tmp, b, 0o644); err != nil {
			t.Fatalf("write tmp %s: %v", tmp, err)
		}
		if err := os.Rename(tmp, p); err != nil {
			t.Fatalf("rename %s -> %s: %v", tmp, p, err)
		}
	}

	writeAtomic("catalog/series/seriesCatalog.json", catalog.CatalogResponse{
		Metas: []catalog.CatalogItem{
			{Type: "series", ID: "onepace", Name: "One Pace", Genres: []string{"Anime", "Adventure"}},
		},
	})
	writeAtomic("meta/series/onepace.json", catalog.MetaResponse{
		Meta: catalog.Meta{
			ID:   "onepace",
			Type: "series",
			Name: "One Pace",
			Videos: []catalog.Video{
				{Season: 1, Episode: 1, ID: "RO_1", Title: epTitle},
			},
		},
	})
	writeAtomic("data/index.json", catalog.Index{
		SchemaVersion: 1,
		GeneratedAt:   "2026-01-01T00:00:00Z",
		Episodes: map[string]catalog.EpisodeEntry{
			"RO_1": {
				ID:            "RO_1",
				Season:        1,
				Episode:       1,
				Arc:           "Romance Dawn",
				Title:         epTitle,
				MangaChapters: "1-2",
				Variants: []catalog.StreamVariant{
					{
						Variant:     "extended",
						Source:      "onepace",
						InfoHash:    strings.ToUpper(e2eExtendedHash),
						FileIdx:     intPtr(1),
						FileName:    e2eExtendedFile,
						CRC32:       "DEADBEEF",
						FileSize:    1500 * 1024 * 1024,
						Resolution:  "1080p",
						AudioTracks: []string{"ja"},
						Trackers:    []string{"udp://tracker.e2e.example:6969/announce"},
					},
					{
						Variant:     "regular",
						Source:      "onepace",
						InfoHash:    strings.ToUpper(e2eRegularHash),
						FileIdx:     intPtr(0),
						FileName:    e2eRegularFile,
						CRC32:       "CAFEBABE",
						FileSize:    420 * 1024 * 1024,
						Resolution:  "1080p",
						AudioTracks: []string{"ja", "en"},
						Trackers:    []string{"udp://tracker.e2e.example:6969/announce"},
						Subtitles: []catalog.SubtitleRef{
							{ID: "en-1", Lang: "eng", Path: "static/subs/ro1.srt"},
						},
					},
				},
			},
		},
	})

	subPath := filepath.Join(dataDir, "static", "subs", "ro1.srt")
	if err := os.MkdirAll(filepath.Dir(subPath), 0o755); err != nil {
		t.Fatalf("mkdir subs: %v", err)
	}
	if err := os.WriteFile(subPath, []byte("1\n00:00:00,000 --> 00:00:02,000\nAhoy\n"), 0o644); err != nil {
		t.Fatalf("write sub: %v", err)
	}
}

func newE2EEnv(t *testing.T, withSecret bool, password, adminToken string) *e2eEnv {
	t.Helper()
	dataDir := t.TempDir()
	e2eWriteFixture(t, dataDir, "Romance Dawn 01")

	var secret []byte
	if withSecret {
		secret = make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			t.Fatalf("rand secret: %v", err)
		}
	}
	codec, err := security.NewConfigCodec(secret, password)
	if err != nil {
		t.Fatalf("new codec: %v", err)
	}

	store := catalog.NewStore()
	if err := store.Load(dataDir); err != nil {
		t.Fatalf("load store: %v", err)
	}

	mockTB := newE2EMockTorBox(t, e2eAPIKey)
	tbClient := torbox.NewClient(mockTB.srv.URL)
	registry := debrid.NewRegistry(tbClient)
	cache := debrid.NewCache(5*time.Minute, time.Minute, 128)
	logBuf := &e2eSafeBuffer{}
	logger := logging.New("debug", "json", logBuf)

	configureLimiter := middleware.NewRateLimiter(1000, true)
	playLimiter := middleware.NewRateLimiter(1000, true)
	t.Cleanup(configureLimiter.Stop)
	t.Cleanup(playLimiter.Stop)

	const publicURL = "https://addon.e2e.example"

	cfgSvc := &configure.Service{
		Debrid:  registry,
		Codec:   codec,
		Version: "1.2.3",
	}
	cfgHandler := &configure.Handler{
		Service:    cfgSvc,
		PublicURL:  publicURL,
		TrustProxy: true,
		Limiter:    configureLimiter,
	}

	svc := &addon.Service{
		Store:   store,
		Debrid:  registry,
		Cache:   cache,
		Codec:   codec,
		Logger:  logger,
		Version: "1.2.3",
	}
	handler := &addon.Handler{
		Service:          svc,
		PublicURL:        publicURL,
		TrustProxy:       true,
		AdminReloadToken: adminToken,
		DataDir:          dataDir,
		PlayLimiter:      playLimiter,
	}

	router := chi.NewRouter()
	router.Use(chimw.Recoverer)
	router.Use(middleware.CORS)
	router.Use(middleware.RequestLogger(logger))
	cfgHandler.Mount(router)
	handler.Mount(router)

	return &e2eEnv{
		dataDir:  dataDir,
		store:    store,
		codec:    codec,
		torbox:   mockTB,
		registry: registry,
		logBuf:   logBuf,
		router:   router,
		public:   publicURL,
	}
}

func e2eGenerateToken(t *testing.T, r http.Handler, form url.Values) (int, string, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/configure/generate", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	r.ServeHTTP(rr, req)
	body := rr.Body.String()
	m := e2eManifestTokenRe.FindStringSubmatch(body)
	tok := ""
	if len(m) == 2 {
		tok = m[1]
	}
	return rr.Code, tok, body
}

func TestE2EKeylessMode(t *testing.T) {
	e := newE2EEnv(t, false, "", "")

	rr := doReq(e.router, http.MethodGet, "/manifest.json", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("manifest status = %d, want 200", rr.Code)
	}
	var m addon.Manifest
	if err := json.Unmarshal(rr.Body.Bytes(), &m); err != nil {
		t.Fatalf("decode manifest: %v", err)
	}
	if m.BehaviorHints.ConfigurationRequired {
		t.Fatalf("expected configurationRequired=false in keyless mode")
	}

	rr = doReq(e.router, http.MethodGet, "/stream/series/RO_1.json", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("stream status = %d, want 200", rr.Code)
	}
	var resp addon.StreamResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode streams: %v", err)
	}
	if len(resp.Streams) == 0 {
		t.Fatalf("expected P2P streams, got none")
	}
	st := resp.Streams[0]
	if st.InfoHash == "" || len(st.Sources) == 0 {
		t.Fatalf("expected P2P infoHash and tracker sources, got %+v", st)
	}
	if len(st.Subtitles) != 1 || st.Subtitles[0].URL != e.public+"/static/subs/ro1.srt" {
		t.Fatalf("unexpected subtitles: %+v", st.Subtitles)
	}
}

func TestE2ETorBoxCached(t *testing.T) {
	e := newE2EEnv(t, true, "", "")
	e.torbox.setCached(e2eRegularHash, true)

	form := url.Values{
		"torbox_key":     {e2eAPIKey},
		"allow_uncached": {"on"},
		"p2p_fallback":   {"on"},
		"seed":           {"1"},
	}
	status, tok, body := e2eGenerateToken(t, e.router, form)
	if status != http.StatusOK || tok == "" {
		t.Fatalf("generate status=%d tok=%q body=%s", status, tok, body)
	}

	rr := doReq(e.router, http.MethodGet, "/c/"+tok+"/stream/series/RO_1.json", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("stream status = %d, want 200", rr.Code)
	}
	var resp addon.StreamResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode streams: %v", err)
	}
	if len(resp.Streams) == 0 || !strings.HasPrefix(resp.Streams[0].Name, "[TB+]") {
		t.Fatalf("expected [TB+] stream first, got %+v", resp.Streams)
	}

	// First /play creates torrent and redirects to signed CDN URL.
	rr1 := doReq(e.router, http.MethodGet, "/c/"+tok+"/play/RO_1?variant=regular", nil)
	if rr1.Code != http.StatusFound {
		t.Fatalf("play1 status = %d, want 302", rr1.Code)
	}
	loc1 := rr1.Header().Get("Location")
	if !strings.HasPrefix(loc1, "https://cdn.mock-torbox.test/dl/") {
		t.Fatalf("play1 unexpected Location = %q", loc1)
	}
	if rr1.Header().Get("Cache-Control") != "no-store" || rr1.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("missing headers: cc=%q rp=%q", rr1.Header().Get("Cache-Control"), rr1.Header().Get("Referrer-Policy"))
	}
	if strings.Contains(loc1, e2eAPIKey) || strings.Contains(loc1, url.QueryEscape(e2eAPIKey)) {
		t.Fatalf("API key leaked in Location: %q", loc1)
	}
	create1, dl1 := e.torbox.stats()
	if create1 != 1 || dl1 != 1 {
		t.Fatalf("after play1 stats=(%d,%d), want (1,1)", create1, dl1)
	}

	// Second /play reuses existing torrent.
	rr2 := doReq(e.router, http.MethodGet, "/c/"+tok+"/play/RO_1?variant=regular", nil)
	if rr2.Code != http.StatusFound {
		t.Fatalf("play2 status = %d, want 302", rr2.Code)
	}
	create2, dl2 := e.torbox.stats()
	if create2 != 1 || dl2 != 2 {
		t.Fatalf("after play2 stats=(%d,%d), want (1,2)", create2, dl2)
	}

	// Third /play simulates live TorBox CDN URL carrying ?token=<key> and asserts logs stay clean.
	e.torbox.mu.Lock()
	e.torbox.dlTokenQuery = true
	e.torbox.mu.Unlock()
	rr3 := doReq(e.router, http.MethodGet, "/c/"+tok+"/play/RO_1?variant=regular", nil)
	if rr3.Code != http.StatusFound {
		t.Fatalf("play3 status = %d, want 302", rr3.Code)
	}
	if loc3 := rr3.Header().Get("Location"); !strings.HasPrefix(loc3, "https://nexus-078.indi.tb-cdn.pw/") || !strings.Contains(loc3, "token="+url.QueryEscape(e2eAPIKey)) {
		t.Fatalf("play3 unexpected Location = %q", loc3)
	}
	if rr3.Header().Get("Cache-Control") != "no-store" || rr3.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("play3 missing headers: cc=%q rp=%q", rr3.Header().Get("Cache-Control"), rr3.Header().Get("Referrer-Policy"))
	}

	logs := e.logBuf.String()
	if strings.Contains(logs, e2eAPIKey) || strings.Contains(logs, url.QueryEscape(e2eAPIKey)) {
		t.Fatalf("API key leaked in logs: %s", logs)
	}
}

func TestE2ETorBoxUncachedFlows(t *testing.T) {
	t.Run("AllowUncached=true queues then completes", func(t *testing.T) {
		e := newE2EEnv(t, true, "", "")

		form := url.Values{
			"torbox_key":     {e2eAPIKey},
			"allow_uncached": {"on"},
			"p2p_fallback":   {"off"},
			"seed":           {"1"},
		}
		status, tok, _ := e2eGenerateToken(t, e.router, form)
		if status != http.StatusOK || tok == "" {
			t.Fatalf("generate failed: %d", status)
		}

		rr := doReq(e.router, http.MethodGet, "/c/"+tok+"/stream/series/RO_1.json", nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("stream status = %d, want 200", rr.Code)
		}
		var resp addon.StreamResponse
		if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(resp.Streams) == 0 || !strings.HasPrefix(resp.Streams[0].Name, "[TB DL]") {
			t.Fatalf("expected [TB DL] stream, got %+v", resp.Streams)
		}

		rr1 := doReq(e.router, http.MethodGet, "/c/"+tok+"/play/RO_1?variant=regular", nil)
		if rr1.Code != http.StatusFound || rr1.Header().Get("Location") != "/assets/caching.mp4" {
			t.Fatalf("play1 = %d loc=%q, want 302 /assets/caching.mp4", rr1.Code, rr1.Header().Get("Location"))
		}

		// Transition torrent to completed in mock TorBox.
		e.torbox.setTorrentReady(e2eRegularHash)

		rr2 := doReq(e.router, http.MethodGet, "/c/"+tok+"/play/RO_1?variant=regular", nil)
		if rr2.Code != http.StatusFound || !strings.HasPrefix(rr2.Header().Get("Location"), "https://cdn.mock-torbox.test/dl/") {
			t.Fatalf("play2 = %d loc=%q, want 302 signed CDN URL", rr2.Code, rr2.Header().Get("Location"))
		}
		createCalls, _ := e.torbox.stats()
		if createCalls != 1 {
			t.Fatalf("createCalls = %d, want 1", createCalls)
		}
	})

	t.Run("AllowUncached=false omits TorBox and falls back to P2P", func(t *testing.T) {
		e := newE2EEnv(t, true, "", "")

		form := url.Values{
			"torbox_key":   {e2eAPIKey},
			"p2p_fallback": {"on"},
			"seed":         {"1"},
		}
		status, tok, _ := e2eGenerateToken(t, e.router, form)
		if status != http.StatusOK || tok == "" {
			t.Fatalf("generate failed: %d", status)
		}

		rr := doReq(e.router, http.MethodGet, "/c/"+tok+"/stream/series/RO_1.json", nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("stream status = %d, want 200", rr.Code)
		}
		var resp addon.StreamResponse
		if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(resp.Streams) == 0 {
			t.Fatalf("expected P2P fallback streams")
		}
		for _, st := range resp.Streams {
			if strings.HasPrefix(st.Name, "[TB") {
				t.Fatalf("unexpected TorBox stream when AllowUncached=false: %+v", st)
			}
			if st.InfoHash == "" {
				t.Fatalf("expected P2P stream infoHash, got %+v", st)
			}
		}
	})
}

func TestE2EExtendedCut(t *testing.T) {
	e := newE2EEnv(t, true, "", "")
	e.torbox.setCached(e2eRegularHash, true)
	e.torbox.setCached(e2eExtendedHash, true)

	form := url.Values{
		"torbox_key":     {e2eAPIKey},
		"allow_uncached": {"on"},
		"seed":           {"1"},
	}
	status, tok, _ := e2eGenerateToken(t, e.router, form)
	if status != http.StatusOK || tok == "" {
		t.Fatalf("generate failed: %d", status)
	}

	rr := doReq(e.router, http.MethodGet, "/c/"+tok+"/stream/series/RO_1.json", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("stream status = %d, want 200", rr.Code)
	}
	var resp addon.StreamResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Streams) != 2 {
		t.Fatalf("len(streams) = %d, want 2", len(resp.Streams))
	}
	if !strings.Contains(resp.Streams[1].Title, "Extended Cut") {
		t.Fatalf("second stream missing Extended Cut badge: %q", resp.Streams[1].Title)
	}

	rrPlay := doReq(e.router, http.MethodGet, "/c/"+tok+"/play/RO_1?variant=extended", nil)
	if rrPlay.Code != http.StatusFound {
		t.Fatalf("extended play status = %d, want 302", rrPlay.Code)
	}
	extID, ok := e.torbox.torrentIDByHash(e2eExtendedHash)
	if !ok {
		t.Fatalf("extended torrent not created in mock TorBox")
	}
	wantPrefix := fmt.Sprintf("https://cdn.mock-torbox.test/dl/%d/202?", extID)
	if loc := rrPlay.Header().Get("Location"); !strings.HasPrefix(loc, wantPrefix) {
		t.Fatalf("extended Location = %q, want prefix %q", loc, wantPrefix)
	}
}

func TestE2EPasswordAndEncryptionAndRedaction(t *testing.T) {
	e := newE2EEnv(t, true, e2ePassword, "")
	e.torbox.setCached(e2eRegularHash, true)

	// Bare manifest requires configuration.
	rr := doReq(e.router, http.MethodGet, "/manifest.json", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("bare manifest status = %d, want 200", rr.Code)
	}
	var bare addon.Manifest
	if err := json.Unmarshal(rr.Body.Bytes(), &bare); err != nil {
		t.Fatalf("decode bare manifest: %v", err)
	}
	if !bare.BehaviorHints.ConfigurationRequired {
		t.Fatalf("expected configurationRequired=true when ADDON_PASSWORD is set")
	}

	// Bare protected routes return 403.
	for _, p := range []string{
		"/stream/series/RO_1.json",
		"/catalog/series/seriesCatalog.json",
		"/meta/series/onepace.json",
	} {
		if r := doReq(e.router, http.MethodGet, p, nil); r.Code != http.StatusForbidden {
			t.Fatalf("GET %s status = %d, want 403", p, r.Code)
		}
	}

	// Missing or wrong password returns 401.
	for _, pw := range []string{"", "wrong-password"} {
		st, _, _ := e2eGenerateToken(t, e.router, url.Values{
			"torbox_key":     {e2eAPIKey},
			"addon_password": {pw},
			"seed":           {"1"},
		})
		if st != http.StatusUnauthorized {
			t.Fatalf("generate with pw=%q status = %d, want 401", pw, st)
		}
	}

	// Valid password mints encrypted v2e.* signed token.
	st, tok, _ := e2eGenerateToken(t, e.router, url.Values{
		"torbox_key":     {e2eAPIKey},
		"addon_password": {e2ePassword},
		"allow_uncached": {"on"},
		"seed":           {"1"},
	})
	if st != http.StatusOK || tok == "" {
		t.Fatalf("generate valid failed: status=%d tok=%q", st, tok)
	}
	if !strings.HasPrefix(tok, "v2e.") {
		t.Fatalf("expected encrypted v2e. token, got %q", tok)
	}
	stdEnc := base64.StdEncoding.EncodeToString([]byte(e2eAPIKey))
	urlEnc := base64.RawURLEncoding.EncodeToString([]byte(e2eAPIKey))
	if strings.Contains(tok, e2eAPIKey) || strings.Contains(tok, stdEnc) || strings.Contains(tok, urlEnc) {
		t.Fatalf("token leaked raw or base64 API key")
	}

	// Signed token passes manifest/catalog/meta/stream/play.
	for _, p := range []string{
		"/c/" + tok + "/manifest.json",
		"/c/" + tok + "/catalog/series/seriesCatalog.json",
		"/c/" + tok + "/meta/series/onepace.json",
		"/c/" + tok + "/stream/series/RO_1.json",
	} {
		r := doReq(e.router, http.MethodGet, p, nil)
		if r.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", p, r.Code)
		}
	}
	if r := doReq(e.router, http.MethodGet, "/c/"+tok+"/play/RO_1?variant=regular", nil); r.Code != http.StatusFound {
		t.Fatalf("signed play status = %d, want 302", r.Code)
	}

	// Tampered and unsigned tokens return 403.
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		t.Fatalf("expected 3-part signed v2e token, got %d parts", len(parts))
	}
	unsigned := parts[0] + "." + parts[1]
	sigLast := parts[2][len(parts[2])-1]
	flipped := "A"
	if sigLast == 'A' {
		flipped = "B"
	}
	tampered := unsigned + "." + parts[2][:len(parts[2])-1] + flipped
	for _, bad := range []string{unsigned, tampered} {
		if r := doReq(e.router, http.MethodGet, "/c/"+bad+"/manifest.json", nil); r.Code != http.StatusForbidden {
			t.Fatalf("bad token %q status = %d, want 403", bad, r.Code)
		}
	}

	// Edit configure view masks key and never leaks secrets.
	editRR := doReq(e.router, http.MethodGet, "/c/"+tok+"/configure", nil)
	if editRR.Code != http.StatusOK {
		t.Fatalf("edit configure status = %d, want 200", editRR.Code)
	}
	editHTML := editRR.Body.String()
	if !strings.Contains(editHTML, "tb_••••"+e2eAPIKey[len(e2eAPIKey)-4:]) {
		t.Fatalf("expected masked key in edit configure page")
	}
	if strings.Contains(editHTML, e2eAPIKey) || strings.Contains(editHTML, e2ePassword) {
		t.Fatalf("secret leaked in edit configure page")
	}

	// Verify slog JSON redaction.
	logs := e.logBuf.String()
	if !strings.Contains(logs, "/c/[REDACTED]/") {
		t.Fatalf("expected redacted /c/[REDACTED]/ path in logs, got: %s", logs)
	}
	for _, secret := range []string{e2eAPIKey, url.QueryEscape(e2eAPIKey), e2ePassword, tok} {
		if strings.Contains(logs, secret) {
			t.Fatalf("secret leaked in slog output: %s", secret)
		}
	}
}

func TestE2EConcurrentPlayAndAdminReload(t *testing.T) {
	e := newE2EEnv(t, true, "", e2eReloadToken)
	e.torbox.setCached(e2eRegularHash, true)

	_, tok, _ := e2eGenerateToken(t, e.router, url.Values{
		"torbox_key":     {e2eAPIKey},
		"allow_uncached": {"on"},
		"seed":           {"1"},
	})
	if tok == "" {
		t.Fatalf("failed to generate token")
	}

	// Bad bearer token rejected.
	badRR := doReq(e.router, http.MethodPost, "/admin/reload", map[string]string{
		"Authorization": "Bearer wrong-token",
	})
	if badRR.Code != http.StatusUnauthorized {
		t.Fatalf("bad reload auth status = %d, want 401", badRR.Code)
	}

	// Pre-seed torrent once so concurrent /play requests hit the steady read+dl path.
	warmRR := doReq(e.router, http.MethodGet, "/c/"+tok+"/play/RO_1?variant=regular", nil)
	if warmRR.Code != http.StatusFound {
		t.Fatalf("warmup play status = %d, want 302", warmRR.Code)
	}

	const workers = 8
	const iters = 10
	errCh := make(chan error, workers*iters)
	var wg sync.WaitGroup

	for i := range workers {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := range iters {
				if id%2 == 0 {
					rr := doReq(e.router, http.MethodGet, "/c/"+tok+"/play/RO_1?variant=regular", nil)
					if rr.Code != http.StatusFound {
						errCh <- fmt.Errorf("play worker %d iter %d status=%d", id, j, rr.Code)
					}
				} else {
					rr := doReq(e.router, http.MethodPost, "/admin/reload", map[string]string{
						"Authorization": "Bearer " + e2eReloadToken,
					})
					if rr.Code != http.StatusOK {
						errCh <- fmt.Errorf("reload worker %d iter %d status=%d", id, j, rr.Code)
					}
				}
			}
		}(i)
	}
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Error(err)
	}

	okRR := doReq(e.router, http.MethodPost, "/admin/reload", map[string]string{
		"Authorization": "Bearer " + e2eReloadToken,
	})
	if okRR.Code != http.StatusOK {
		t.Fatalf("final reload status = %d, want 200", okRR.Code)
	}
}

func TestE2ERoutesCoexistence(t *testing.T) {
	e := newE2EEnv(t, true, "", "")

	_, tok, _ := e2eGenerateToken(t, e.router, url.Values{
		"torbox_key": {e2eAPIKey},
		"seed":       {"1"},
	})
	if tok == "" {
		t.Fatalf("failed to generate token")
	}

	tests := []struct {
		path string
		want string
	}{
		{"/ui/styles.css", "text/css"},
		{"/ui/htmx.min.js", "javascript"},
		{"/configure", "text/html"},
		{"/healthz", "application/json"},
		{"/c/" + tok + "/manifest.json", "application/json"},
	}

	for _, tc := range tests {
		t.Run(tc.path, func(t *testing.T) {
			rr := doReq(e.router, http.MethodGet, tc.path, nil)
			if rr.Code != http.StatusOK {
				t.Fatalf("GET %s status = %d, want 200", tc.path, rr.Code)
			}
			body, _ := io.ReadAll(rr.Body)
			if len(body) == 0 {
				t.Fatalf("GET %s returned empty body", tc.path)
			}
			ct := strings.ToLower(rr.Header().Get("Content-Type"))
			if !strings.Contains(ct, tc.want) {
				t.Fatalf("GET %s Content-Type = %q, want substring %q", tc.path, ct, tc.want)
			}
		})
	}
}

func TestE2EMultiProviderStacking(t *testing.T) {
	const rdKey = "rd_e2e_secret_key_123456"

	var rdSelected bool
	rdSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+rdKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/torrents/instantAvailability/"):
			_, _ = w.Write([]byte(`{"` + e2eRegularHash + `":{"rd":[{"1":{"filename":"` + e2eRegularFile + `","filesize":100}}]}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/torrents":
			_, _ = w.Write([]byte(`[]`))
		case r.Method == http.MethodPost && r.URL.Path == "/torrents/addMagnet":
			_, _ = w.Write([]byte(`{"id":"RD77"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/torrents/selectFiles/RD77":
			rdSelected = true
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/torrents/info/RD77":
			if !rdSelected {
				_, _ = w.Write([]byte(`{"id":"RD77","hash":"` + e2eRegularHash + `","status":"waiting_files_selection","progress":0,"files":[{"id":1,"path":"/` + e2eRegularFile + `","bytes":440401920,"selected":0}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":"RD77","hash":"` + e2eRegularHash + `","status":"downloaded","progress":100,"files":[{"id":1,"path":"/` + e2eRegularFile + `","bytes":440401920,"selected":1}],"links":["https://real-debrid.com/d/RD77_F1"]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/unrestrict/link":
			_, _ = w.Write([]byte(`{"download":"https://cdn.mock-rd.test/dl/RD77/ep1.mkv"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer rdSrv.Close()

	e := newE2EEnv(t, true, "", "")
	rdClient := realdebrid.NewClient(rdSrv.URL)
	e.registry.Register(rdClient)
	e.torbox.setCached(e2eExtendedHash, true)

	form := url.Values{
		"provider_order":  {debrid.ProviderRealDebrid, debrid.ProviderTorBox},
		"key_realdebrid":  {rdKey},
		"key_torbox":      {e2eAPIKey},
		"allow_uncached":  {"off"},
		"p2p_fallback":    {"off"},
		"pixeldrain_mode": {security.PixeldrainOff},
		"seed":            {"1"},
	}
	st, tok, body := e2eGenerateToken(t, e.router, form)
	if st != http.StatusOK || tok == "" {
		t.Fatalf("generate failed: status=%d body=%s", st, body)
	}
	if !strings.Contains(body, "Real-Debrid → TorBox") {
		t.Fatalf("expected priority stamp in install card, got %s", body)
	}

	rr := doReq(e.router, http.MethodGet, "/c/"+tok+"/stream/series/RO_1.json", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("stream status = %d, want 200", rr.Code)
	}
	var resp addon.StreamResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Streams) != 2 {
		t.Fatalf("len(streams) = %d, want 2: %+v", len(resp.Streams), resp.Streams)
	}
	if !strings.HasPrefix(resp.Streams[0].Name, "[RD+]") {
		t.Fatalf("stream[0] = %q, want [RD+]", resp.Streams[0].Name)
	}
	if !strings.HasPrefix(resp.Streams[1].Name, "[TB+]") {
		t.Fatalf("stream[1] = %q, want [TB+]", resp.Streams[1].Name)
	}

	// Play RD stream -> triggers addMagnet -> waiting_files_selection -> selectFiles -> unrestrict/link -> 302.
	rrRD := doReq(e.router, http.MethodGet, "/c/"+tok+"/play/RO_1?variant=regular&provider=realdebrid", nil)
	if rrRD.Code != http.StatusFound || rrRD.Header().Get("Location") != "https://cdn.mock-rd.test/dl/RD77/ep1.mkv" {
		t.Fatalf("RD play = (%d, %q)", rrRD.Code, rrRD.Header().Get("Location"))
	}

	// Play TB stream -> redirects to TorBox CDN.
	rrTB := doReq(e.router, http.MethodGet, "/c/"+tok+"/play/RO_1?variant=extended&provider=torbox", nil)
	if rrTB.Code != http.StatusFound || !strings.HasPrefix(rrTB.Header().Get("Location"), "https://cdn.mock-torbox.test/dl/") {
		t.Fatalf("TB play = (%d, %q)", rrTB.Code, rrTB.Header().Get("Location"))
	}

	logs := e.logBuf.String()
	if strings.Contains(logs, rdKey) || strings.Contains(logs, e2eAPIKey) {
		t.Fatalf("secret leaked in logs: %s", logs)
	}
}

func TestE2EMultiSeriesCatalogMetaAndPlayback(t *testing.T) {
	const muhnHash = "3333333333333333333333333333333333333333"
	const muhnFile = "[Muhn Pace] Romance Dawn 01 [1080p].mkv"

	e := newE2EEnv(t, false, "", "")
	e.torbox.mu.Lock()
	e.torbox.filesByHash[muhnHash] = []e2eMockFile{{ID: 303, Name: muhnFile, Size: 512 * 1024 * 1024}}
	e.torbox.cachedHashes[muhnHash] = true
	e.torbox.mu.Unlock()

	catBytes, _ := json.Marshal(catalog.CatalogResponse{
		Metas: []catalog.CatalogItem{
			{Type: "series", ID: "onepace", Name: "One Pace", Genres: []string{"One Pace"}},
			{Type: "series", ID: "muhnpace", Name: "Muhn Pace", Genres: []string{"Alternative Edits"}},
		},
	})
	onePaceBytes, _ := json.Marshal(catalog.MetaResponse{
		Meta: catalog.Meta{
			ID:     "onepace",
			Type:   "series",
			Name:   "One Pace",
			Videos: []catalog.Video{{Season: 1, Episode: 1, ID: "RO_1", Title: "Romance Dawn 01"}},
		},
	})
	muhnBytes, _ := json.Marshal(catalog.MetaResponse{
		Meta: catalog.Meta{
			ID:     "muhnpace",
			Type:   "series",
			Name:   "Muhn Pace",
			Videos: []catalog.Video{{Season: 1, Episode: 1, ID: "MUHN_1", Title: "Muhn Romance Dawn 01"}},
		},
	})
	idxBytes, _ := json.Marshal(catalog.Index{
		SchemaVersion: 1,
		GeneratedAt:   "2026-01-01T00:00:00Z",
		Episodes: map[string]catalog.EpisodeEntry{
			"RO_1": {
				ID: "RO_1", Season: 1, Episode: 1, Arc: "Romance Dawn", Title: "Romance Dawn 01",
				Variants: []catalog.StreamVariant{{Variant: "regular", Source: "onepace", InfoHash: e2eRegularHash, FileIdx: intPtr(0), FileName: e2eRegularFile}},
			},
			"MUHN_1": {
				ID: "MUHN_1", SeriesID: "muhnpace", Season: 1, Episode: 1, Arc: "Romance Dawn", Title: "Muhn Romance Dawn 01",
				Variants: []catalog.StreamVariant{{Variant: "regular", Source: "muhnpace", InfoHash: muhnHash, FileIdx: intPtr(0), FileName: muhnFile, Resolution: "1080p", AudioTracks: []string{"en"}}},
			},
		},
	})
	if err := e.store.LoadBytesMulti(catBytes, map[string][]byte{"onepace": onePaceBytes, "muhnpace": muhnBytes}, idxBytes); err != nil {
		t.Fatalf("LoadBytesMulti: %v", err)
	}

	_, tok, body := e2eGenerateToken(t, e.router, url.Values{
		"provider_order":  {debrid.ProviderTorBox},
		"key_torbox":      {e2eAPIKey},
		"allow_uncached":  {"off"},
		"p2p_fallback":    {"off"},
		"pixeldrain_mode": {security.PixeldrainOff},
	})
	if tok == "" {
		t.Fatalf("failed to generate token: %s", body)
	}

	// Filter catalog by genre=Alternative Edits.
	rr := doReq(e.router, http.MethodGet, "/c/"+tok+"/catalog/series/seriesCatalog/genre=Alternative%20Edits.json", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("genre catalog status = %d", rr.Code)
	}
	var cat catalog.CatalogResponse
	_ = json.Unmarshal(rr.Body.Bytes(), &cat)
	if len(cat.Metas) != 1 || cat.Metas[0].ID != "muhnpace" {
		t.Fatalf("genre catalog = %+v, want [muhnpace]", cat.Metas)
	}

	// Fetch muhnpace meta and unknown meta 404.
	rr = doReq(e.router, http.MethodGet, "/c/"+tok+"/meta/series/muhnpace.json", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("muhnpace meta status = %d", rr.Code)
	}
	if rr404 := doReq(e.router, http.MethodGet, "/c/"+tok+"/meta/series/nonexistent.json", nil); rr404.Code != http.StatusNotFound {
		t.Fatalf("unknown meta status = %d, want 404", rr404.Code)
	}

	// Stream and play MUHN_1 through TorBox.
	rr = doReq(e.router, http.MethodGet, "/c/"+tok+"/stream/series/MUHN_1.json", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("MUHN_1 stream status = %d", rr.Code)
	}
	var streams addon.StreamResponse
	_ = json.Unmarshal(rr.Body.Bytes(), &streams)
	if len(streams.Streams) != 1 || !strings.HasPrefix(streams.Streams[0].Name, "[TB+]") {
		t.Fatalf("unexpected MUHN_1 streams: %+v", streams.Streams)
	}
	rrPlay := doReq(e.router, http.MethodGet, "/c/"+tok+"/play/MUHN_1?variant=regular&provider=torbox", nil)
	if rrPlay.Code != http.StatusFound || !strings.HasPrefix(rrPlay.Header().Get("Location"), "https://cdn.mock-torbox.test/dl/") {
		t.Fatalf("MUHN_1 play = (%d, %q)", rrPlay.Code, rrPlay.Header().Get("Location"))
	}
}

func TestE2EPlaybackStatusVideosAndNegotiation(t *testing.T) {
	e := newE2EEnv(t, true, "", "")

	// 1. Uncached stream with allow_uncached=off -> uncached_disabled.mp4 (404 JSON).
	_, tokNoUncached, _ := e2eGenerateToken(t, e.router, url.Values{
		"torbox_key":     {e2eAPIKey},
		"allow_uncached": {"off"},
		"p2p_fallback":   {"off"},
		"seed":           {"1"},
	})
	if tokNoUncached == "" {
		t.Fatalf("failed to generate token")
	}

	rr := doReq(e.router, http.MethodGet, "/c/"+tokNoUncached+"/play/RO_1?variant=regular", nil)
	if rr.Code != http.StatusFound || rr.Header().Get("Location") != "/assets/uncached_disabled.mp4" {
		t.Fatalf("uncached play = (%d, %q), want 302 /assets/uncached_disabled.mp4", rr.Code, rr.Header().Get("Location"))
	}
	if rr.Header().Get("X-OnePace-Error") != assets.StatusUncachedDisabled {
		t.Fatalf("X-OnePace-Error = %q, want %q", rr.Header().Get("X-OnePace-Error"), assets.StatusUncachedDisabled)
	}
	if rr.Header().Get("Cache-Control") != "no-store" || rr.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("missing security headers: cc=%q rp=%q", rr.Header().Get("Cache-Control"), rr.Header().Get("Referrer-Policy"))
	}

	// Follow redirect to /assets/uncached_disabled.mp4 (200 + 206 Range).
	rrAsset := doReq(e.router, http.MethodGet, rr.Header().Get("Location"), nil)
	if rrAsset.Code != http.StatusOK || rrAsset.Header().Get("Content-Type") != "video/mp4" {
		t.Fatalf("asset GET = (%d, %q)", rrAsset.Code, rrAsset.Header().Get("Content-Type"))
	}
	wantClip, _ := assets.StatusVideo("uncached_disabled.mp4")
	if !bytes.Equal(rrAsset.Body.Bytes(), wantClip) {
		t.Fatalf("uncached_disabled.mp4 bytes mismatch")
	}
	rrRange := doReq(e.router, http.MethodGet, rr.Header().Get("Location"), map[string]string{"Range": "bytes=0-15"})
	if rrRange.Code != http.StatusPartialContent || !bytes.Equal(rrRange.Body.Bytes(), wantClip[:16]) {
		t.Fatalf("asset range GET = %d, len=%d", rrRange.Code, rrRange.Body.Len())
	}

	// Negotiated HTTP/JSON response for uncached error.
	rrJSON := doReq(e.router, http.MethodGet, "/c/"+tokNoUncached+"/play/RO_1?variant=regular&errors=http", nil)
	if rrJSON.Code != http.StatusNotFound {
		t.Fatalf("errors=http status = %d, want 404", rrJSON.Code)
	}
	var errPayload map[string]string
	if err := json.Unmarshal(rrJSON.Body.Bytes(), &errPayload); err != nil {
		t.Fatalf("decode JSON: %v", err)
	}
	if errPayload["error"] != assets.StatusUncachedDisabled {
		t.Fatalf("JSON error = %q, want %q", errPayload["error"], assets.StatusUncachedDisabled)
	}

	// 2. Revoked/wrong API key -> auth_error.mp4 (401 JSON).
	const badKey = "tb_revoked_key_00000"
	tokBadKey, err := e.codec.Encode(security.UserConfig{
		Version:       2,
		Providers:     []security.ProviderConfig{{Provider: debrid.ProviderTorBox, APIKey: badKey}},
		AllowUncached: true,
		Seed:          security.SeedAuto,
	})
	if err != nil {
		t.Fatalf("encode badKey token: %v", err)
	}

	rrAuth := doReq(e.router, http.MethodGet, "/c/"+tokBadKey+"/play/RO_1?variant=regular", nil)
	if rrAuth.Code != http.StatusFound || rrAuth.Header().Get("Location") != "/assets/auth_error.mp4" {
		t.Fatalf("auth play = (%d, %q), want 302 /assets/auth_error.mp4", rrAuth.Code, rrAuth.Header().Get("Location"))
	}
	if rrAuth.Header().Get("X-OnePace-Error") != assets.StatusAuthError {
		t.Fatalf("X-OnePace-Error = %q, want %q", rrAuth.Header().Get("X-OnePace-Error"), assets.StatusAuthError)
	}

	rrAuthJSON := doReq(e.router, http.MethodGet, "/c/"+tokBadKey+"/play/RO_1?variant=regular", map[string]string{
		"Accept": "application/json",
	})
	if rrAuthJSON.Code != http.StatusUnauthorized {
		t.Fatalf("Accept JSON auth status = %d, want 401", rrAuthJSON.Code)
	}

	// 3. Unknown episode -> not_found.mp4 (404 JSON) and traversal /assets/../secret -> 404.
	rrMissing := doReq(e.router, http.MethodGet, "/c/"+tokNoUncached+"/play/RO_999", nil)
	if rrMissing.Code != http.StatusFound || rrMissing.Header().Get("Location") != "/assets/not_found.mp4" {
		t.Fatalf("missing episode = (%d, %q), want 302 /assets/not_found.mp4", rrMissing.Code, rrMissing.Header().Get("Location"))
	}
	if rrTrav := doReq(e.router, http.MethodGet, "/assets/../secret", nil); rrTrav.Code != http.StatusNotFound {
		t.Fatalf("traversal status = %d, want 404", rrTrav.Code)
	}

	// 4. Verify no API keys leaked in logs.
	logs := e.logBuf.String()
	if strings.Contains(logs, e2eAPIKey) || strings.Contains(logs, badKey) {
		t.Fatalf("API key leaked in logs: %s", logs)
	}
}
