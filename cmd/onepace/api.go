package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"
	"github.com/vasujain275/onepace-debrid/internal/addon"
	"github.com/vasujain275/onepace-debrid/internal/catalog"
	"github.com/vasujain275/onepace-debrid/internal/configure"
	"github.com/vasujain275/onepace-debrid/internal/debrid"
	"github.com/vasujain275/onepace-debrid/internal/debrid/alldebrid"
	"github.com/vasujain275/onepace-debrid/internal/debrid/debridlink"
	"github.com/vasujain275/onepace-debrid/internal/debrid/premiumize"
	"github.com/vasujain275/onepace-debrid/internal/debrid/realdebrid"
	"github.com/vasujain275/onepace-debrid/internal/debrid/torbox"
	"github.com/vasujain275/onepace-debrid/internal/env"
	"github.com/vasujain275/onepace-debrid/internal/logging"
	"github.com/vasujain275/onepace-debrid/internal/middleware"
	"github.com/vasujain275/onepace-debrid/internal/security"
)

const (
	defaultPort                  = 8080
	defaultCachedTTL             = 5 * time.Minute
	defaultUncachedTTL           = time.Minute
	defaultConfigureRateLimitRPM = 20
	defaultPlayRateLimitRPM      = 60
	defaultCacheMaxEntries       = 4096
	defaultRemoteSyncInterval    = 6 * time.Hour
	remoteStartupSyncTimeout     = 30 * time.Second
	serverReadHeaderTimeout      = 10 * time.Second
	serverWriteTimeout           = 30 * time.Second
	serverIdleTimeout            = 120 * time.Second
	serverShutdownTimeout        = 30 * time.Second
)

// Application holds the wired runtime dependencies for `onepace serve`.
type Application struct {
	Addr             string
	DataDir          string
	Logger           *slog.Logger
	Store            *catalog.Store
	Syncer           *catalog.RemoteSyncer
	SyncInterval     time.Duration
	Codec            *security.ConfigCodec
	Debrid           *debrid.Registry
	TorBox           *torbox.Client
	Cache            *debrid.Cache
	ConfigureLimiter *middleware.RateLimiter
	PlayLimiter      *middleware.RateLimiter
	ConfigureHandler *configure.Handler
	Handler          *addon.Handler
	Router           chi.Router
}

// NewApplication reads environment configuration and wires the addon HTTP server.
func NewApplication(version string) (*Application, error) {
	logLevel := env.GetString("LOG_LEVEL", "info")
	logFormat := env.GetString("LOG_FORMAT", "json")
	logger := logging.New(logLevel, logFormat, os.Stderr)

	dataDir := env.GetString("DATA_DIR", ".")
	port := env.GetInt("PORT", defaultPort)
	host := env.GetString("HOST", "")
	addr := fmt.Sprintf("%s:%d", host, port)

	publicURL := env.GetString("PUBLIC_URL", "")
	trustProxy := env.GetBool("TRUST_PROXY", true)
	addonPassword := env.GetString("ADDON_PASSWORD", "")
	adminReloadToken := env.GetString("ADMIN_RELOAD_TOKEN", "")
	torboxBase := env.GetString("TORBOX_API_BASE", torbox.DefaultBaseURL)
	realDebridBase := env.GetString("REALDEBRID_API_BASE", realdebrid.DefaultBaseURL)
	allDebridBase := env.GetString("ALLDEBRID_API_BASE", alldebrid.DefaultBaseURL)
	premiumizeBase := env.GetString("PREMIUMIZE_API_BASE", premiumize.DefaultBaseURL)
	debridLinkBase := env.GetString("DEBRIDLINK_API_BASE", debridlink.DefaultBaseURL)
	cachedTTL := env.GetDuration("TORBOX_CACHE_TTL_CACHED", defaultCachedTTL)
	uncachedTTL := env.GetDuration("TORBOX_CACHE_TTL_UNCACHED", defaultUncachedTTL)
	configureRPM := env.GetInt("RATE_LIMIT_CONFIGURE_RPM", defaultConfigureRateLimitRPM)
	playRPM := env.GetInt("RATE_LIMIT_PLAY_RPM", defaultPlayRateLimitRPM)
	remoteDataURL := strings.TrimRight(strings.TrimSpace(env.GetString("REMOTE_DATA_URL", "")), "/")
	syncInterval := env.GetDuration("REMOTE_SYNC_INTERVAL", defaultRemoteSyncInterval)

	secret, err := security.ParseSecret(env.GetString("CONFIG_SECRET", ""))
	if err != nil {
		return nil, fmt.Errorf("parse CONFIG_SECRET: %w", err)
	}
	if len(secret) == 0 {
		logger.Warn("CONFIG_SECRET is not set; using unencrypted v2p dev fallback for config tokens (do not use in production)")
	}

	codec, err := security.NewConfigCodec(secret, addonPassword)
	if err != nil {
		return nil, fmt.Errorf("init config codec: %w", err)
	}

	store := catalog.NewStore()
	var (
		syncer   *catalog.RemoteSyncer
		reloadFn func(context.Context) error
	)
	if remoteDataURL != "" {
		if err := store.Load(dataDir); err == nil {
			epCount, loadedAt := store.Stats()
			logger.Info("catalog warm-loaded from local cache", "dataDir", dataDir, "episodes", epCount, "loadedAt", loadedAt.UTC().Format(time.RFC3339))
		} else {
			logger.Debug("no local catalog fallback loaded", "dataDir", dataDir, "error", err.Error())
		}

		syncer = catalog.NewRemoteSyncer(remoteDataURL, dataDir, store, logger)
		startupCtx, cancel := context.WithTimeout(context.Background(), remoteStartupSyncTimeout)
		updated, err := syncer.Sync(startupCtx)
		cancel()
		if err != nil {
			if !store.Loaded() {
				return nil, fmt.Errorf("initial remote catalog sync from %s: %w", remoteDataURL, err)
			}
			logger.Warn("initial remote catalog sync failed; keeping local snapshot", "remoteURL", remoteDataURL, "error", err.Error())
		} else if updated {
			epCount, loadedAt := store.Stats()
			logger.Info("remote catalog loaded", "remoteURL", remoteDataURL, "episodes", epCount, "loadedAt", loadedAt.UTC().Format(time.RFC3339))
		}

		reloadFn = func(ctx context.Context) error {
			_, err := syncer.Sync(ctx)
			return err
		}
	} else {
		if err := store.Load(dataDir); err != nil {
			return nil, fmt.Errorf("load catalog from %s: %w", dataDir, err)
		}
		epCount, loadedAt := store.Stats()
		logger.Info("catalog loaded", "dataDir", dataDir, "episodes", epCount, "loadedAt", loadedAt.UTC().Format(time.RFC3339))
		reloadFn = func(context.Context) error {
			return store.Load(dataDir)
		}
	}

	tbClient := torbox.NewClient(torboxBase)
	registry := debrid.NewRegistry(
		tbClient,
		realdebrid.NewClient(realDebridBase),
		alldebrid.NewClient(allDebridBase),
		premiumize.NewClient(premiumizeBase),
		debridlink.NewClient(debridLinkBase),
	)
	cache := debrid.NewCache(cachedTTL, uncachedTTL, defaultCacheMaxEntries)
	configureLimiter := middleware.NewRateLimiter(configureRPM, trustProxy)
	playLimiter := middleware.NewRateLimiter(playRPM, trustProxy)

	cfgSvc := &configure.Service{
		Debrid:  registry,
		Codec:   codec,
		Version: version,
	}

	configureHandler := &configure.Handler{
		Service:    cfgSvc,
		PublicURL:  publicURL,
		TrustProxy: trustProxy,
		Limiter:    configureLimiter,
	}

	svc := &addon.Service{
		Store:           store,
		Debrid:          registry,
		Cache:           cache,
		Codec:           codec,
		Logger:          logger,
		Version:         version,
		SubtitleBaseURL: remoteDataURL,
	}

	handler := &addon.Handler{
		Service:          svc,
		PublicURL:        publicURL,
		TrustProxy:       trustProxy,
		AdminReloadToken: adminReloadToken,
		DataDir:          dataDir,
		PlayLimiter:      playLimiter,
		ReloadFunc:       reloadFn,
	}

	router := chi.NewRouter()
	router.Use(chimw.Recoverer)
	router.Use(middleware.CORS)
	router.Use(middleware.RequestLogger(logger))
	configureHandler.Mount(router)
	handler.Mount(router)

	return &Application{
		Addr:             addr,
		DataDir:          dataDir,
		Logger:           logger,
		Store:            store,
		Syncer:           syncer,
		SyncInterval:     syncInterval,
		Codec:            codec,
		Debrid:           registry,
		TorBox:           tbClient,
		Cache:            cache,
		ConfigureLimiter: configureLimiter,
		PlayLimiter:      playLimiter,
		ConfigureHandler: configureHandler,
		Handler:          handler,
		Router:           router,
	}, nil
}

// Run starts the HTTP server and handles SIGHUP catalog reloads and graceful shutdown.
func (a *Application) Run(ctx context.Context) error {
	if a.ConfigureLimiter != nil {
		defer a.ConfigureLimiter.Stop()
	}
	if a.PlayLimiter != nil {
		defer a.PlayLimiter.Stop()
	}

	srv := &http.Server{
		Addr:              a.Addr,
		Handler:           a.Router,
		ReadHeaderTimeout: serverReadHeaderTimeout,
		WriteTimeout:      serverWriteTimeout,
		IdleTimeout:       serverIdleTimeout,
	}

	runCtx, stopRun := context.WithCancel(ctx)
	defer stopRun()

	if a.Syncer != nil && a.SyncInterval > 0 {
		go a.Syncer.Start(runCtx, a.SyncInterval)
	}

	sighupCh := make(chan os.Signal, 1)
	signal.Notify(sighupCh, syscall.SIGHUP)
	defer signal.Stop(sighupCh)

	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			select {
			case <-sighupCh:
				var err error
				if a.Handler != nil && a.Handler.ReloadFunc != nil {
					err = a.Handler.ReloadFunc(runCtx)
				} else {
					err = a.Store.Load(a.DataDir)
				}
				if err != nil {
					a.Logger.Error("SIGHUP catalog reload failed", "error", err.Error())
					continue
				}
				epCount, loadedAt := a.Store.Stats()
				a.Logger.Info("SIGHUP catalog reloaded", "episodes", epCount, "loadedAt", loadedAt.UTC().Format(time.RFC3339))
			case <-done:
				return
			}
		}
	}()

	errCh := make(chan error, 1)
	go func() {
		a.Logger.Info("server listening", "addr", a.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		a.Logger.Info("shutting down server")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), serverShutdownTimeout)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("graceful shutdown: %w", err)
		}
		return nil
	}
}
