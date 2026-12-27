package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/joho/godotenv"
	"github.com/vasujain275/onepace-debrid/internal/env"
	"github.com/vasujain275/onepace-debrid/internal/logging"
	"github.com/vasujain275/onepace-debrid/internal/scraper"
)

var version = "dev"

const usage = "usage: onepace <serve|scrape|version>"

func main() {
	if err := godotenv.Load(); err != nil && !errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(os.Stderr, "onepace: failed to load .env: %v\n", err)
		os.Exit(1)
	}

	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(1)
	}

	switch os.Args[1] {
	case "version":
		fmt.Printf("onepace %s\n", version)
	case "serve":
		if err := runServe(); err != nil {
			fmt.Fprintf(os.Stderr, "onepace serve: %v\n", err)
			os.Exit(1)
		}
	case "scrape":
		if err := runScrape(); err != nil {
			fmt.Fprintf(os.Stderr, "onepace scrape: %v\n", err)
			os.Exit(1)
		}
	default:
		fmt.Fprintf(os.Stderr, "onepace: unknown command %q\n%s\n", os.Args[1], usage)
		os.Exit(1)
	}
}

func runServe() error {
	app, err := NewApplication(version)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	return app.Run(ctx)
}

func runScrape() error {
	apiKey, err := env.RequireString("GOOGLE_API_KEY")
	if err != nil {
		return err
	}

	dataDir := env.GetString("DATA_DIR", ".")
	subtitlesDir := env.GetString("SUBTITLES_DIR", "./scripts/subtitles/main/Release/Final Subs")
	rssURL := env.GetString("RSS_URL", scraper.DefaultRSSURL)
	rssEnabled := env.GetBool("RSS_ENABLED", true)
	releaseWindowDays := env.GetInt("RELEASE_WINDOW_DAYS", scraper.DefaultReleaseWindowDays)
	if rawWindow, ok := os.LookupEnv("RELEASE_WINDOW_DAYS"); ok && strings.TrimSpace(rawWindow) != "" && releaseWindowDays <= 0 {
		releaseWindowDays = -1
	}
	watchURL := env.GetString("WATCH_URL", scraper.DefaultWatchURL)
	watchEnabled := env.GetBool("WATCH_ENABLED", true)
	subtitleFormat, err := scraper.ValidateSubtitleFormat(env.GetString("SUBTITLE_FORMAT", "srt"))
	if err != nil {
		return err
	}
	subtitleWorkers := env.GetInt("SUBTITLE_WORKERS", 0)
	logLevel := env.GetString("LOG_LEVEL", "info")
	logFormat := env.GetString("LOG_FORMAT", "json")
	logger := logging.New(logLevel, logFormat, os.Stderr)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	opts := scraper.ScrapeOptions{
		DataDir:           dataDir,
		CacheDir:          filepath.Join(dataDir, "cache"),
		SubtitlesDir:      subtitlesDir,
		ArcsPath:          filepath.Join("config", "arcs.json"),
		KaiPath:           filepath.Join("config", "kai.json"),
		RSSEnabled:        rssEnabled,
		RSSURL:            rssURL,
		ReleaseWindowDays: releaseWindowDays,
		WatchEnabled:      watchEnabled,
		WatchURL:          watchURL,
		APIKey:            apiKey,
		SubtitleFormat:    subtitleFormat,
		SubtitleWorkers:   subtitleWorkers,
		Logger:            logger,
	}
	if editsPath := filepath.Join("config", "edits.json"); fileExists(editsPath) {
		opts.EditsPath = editsPath
	}
	if specialsPath := filepath.Join("config", "specials.json"); fileExists(specialsPath) {
		opts.SpecialsPath = specialsPath
	}
	if seasonsPath := filepath.Join("config", "seasons.json"); fileExists(seasonsPath) {
		opts.SeasonsPath = seasonsPath
	}
	if ratingsPath := filepath.Join("config", "ratings.json"); fileExists(ratingsPath) {
		opts.RatingsPath = ratingsPath
	}

	_, err = scraper.Run(ctx, opts)
	return err
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
