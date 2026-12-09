// Command fathom runs the Fathom analytics HTTP server.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/crueber/fathom/internal/config"
	"github.com/crueber/fathom/internal/detect"
	"github.com/crueber/fathom/internal/ingest"
	"github.com/crueber/fathom/internal/oidc"
	"github.com/crueber/fathom/internal/server"
	"github.com/crueber/fathom/internal/service"
	"github.com/crueber/fathom/internal/store/postgres"
)

var version = "dev"

type phase7Pruner interface {
	PruneExpiredPhase7Data(ctx context.Context, cutoff time.Time) (int64, error)
}

func main() {
	cfg, err := config.LoadFromEnv()
	if err != nil {
		slog.New(slog.NewJSONHandler(os.Stdout, nil)).Error("invalid configuration", "error", err)
		os.Exit(1)
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: parseLogLevel(cfg.LogLevel),
	}))

	if _, err := ingest.ValidateCollectEndpoint(cfg.CollectAPIEndpoint); err != nil {
		logger.Error("invalid FATHOM_COLLECT_API_ENDPOINT", "endpoint", cfg.CollectAPIEndpoint, "error", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var handler http.Handler
	var pgStore *postgres.Store
	var detector *detect.Detector
	var ing *ingest.Ingestor
	var retWG sync.WaitGroup

	if cfg.DatabaseURL != "" {
		dbCtx, dbCancel := context.WithTimeout(ctx, 30*time.Second)
		st, err := postgres.NewWithTimeout(dbCtx, cfg.DatabaseURL, cfg.DBStatementTimeoutMS)
		dbCancel()
		if err != nil {
			logger.Error("failed to initialize postgresql store", "error", err)
			os.Exit(1)
		}
		pgStore = st
		defer pgStore.Close()

		det, err := detect.New(cfg)
		if err != nil {
			logger.Error("failed to initialize detection engine", "error", err)
			os.Exit(1)
		}
		detector = det
		defer func() { _ = detector.Close() }()

		logger.Info("detection engine initialized",
			"geoip_city_loaded", detector.HasGeoCity(),
			"geoip_city_path", cfg.GeoLiteCityPath,
			"geoip_asn_loaded", detector.HasGeoASN(),
			"trusted_proxies", detector.TrustedProxyCount(),
			"client_ip_header", cfg.ClientIPHeader,
		)
		if detector.TrustedProxyCount() == 0 && strings.HasPrefix(strings.ToLower(cfg.BaseURL), "https://") {
			logger.Warn("FATHOM_TRUSTED_PROXIES is empty while FATHOM_BASE_URL uses https; reverse-proxy X-Forwarded-For and CDN GeoIP headers will be ignored — set FATHOM_TRUSTED_PROXIES=private,loopback behind a local reverse proxy")
		}

		svc := service.New(pgStore, cfg)
		prov := oidc.NewCoreOSProvider(svc.ResolveOIDCClientConfig, &http.Client{Timeout: 15 * time.Second})
		ing = ingest.NewIngestor(pgStore, pgStore, detector, cfg)
		ing.SetPhase7Service(svc)
		handler = server.NewAppWithIngest(version, svc, prov, ing, cfg)

		if cfg.RetentionDays > 0 {
			if pruner, ok := any(pgStore).(phase7Pruner); ok {
				retWG.Add(1)
				go func() {
					defer retWG.Done()
					runRetention := func() {
						retCtx, retCancel := context.WithTimeout(ctx, 2*time.Minute)
						defer retCancel()
						cutoff := time.Now().UTC().Add(-time.Duration(cfg.RetentionDays) * 24 * time.Hour)
						deleted, err := pruner.PruneExpiredPhase7Data(retCtx, cutoff)
						if err != nil {
							if !errors.Is(err, context.Canceled) {
								logger.Warn("phase 7 retention prune failed", "error", err)
							}
							return
						}
						if deleted > 0 {
							logger.Info("phase 7 retention prune completed", "deleted", deleted, "cutoff", cutoff)
						}
					}
					runRetention()
					ticker := time.NewTicker(6 * time.Hour)
					defer ticker.Stop()
					for {
						select {
						case <-ctx.Done():
							return
						case <-ticker.C:
							runRetention()
						}
					}
				}()
			}
		}
	} else {
		logger.Warn("FATHOM_DATABASE_URL is not set; starting in minimal /healthz-only mode")
		handler = server.New(version)
	}

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		logger.Info("fathom server starting", "addr", cfg.Addr, "version", version)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("server exited unexpectedly", "error", err)
			stop()
		}
	}()

	<-ctx.Done()
	logger.Info("shutdown signal received")

	if ing != nil {
		ing.BeginShutdown()
	}

	httpCtx, httpCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer httpCancel()
	if err := srv.Shutdown(httpCtx); err != nil {
		logger.Error("graceful HTTP shutdown failed", "error", err)
	}

	if ing != nil {
		drainCtx, drainCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer drainCancel()
		if err := ing.Close(drainCtx); err != nil {
			logger.Error("ingest worker pool shutdown failed", "error", err)
		}
		if dropped := ing.DroppedChunks(); dropped > 0 {
			logger.Warn("dropped replay chunks during shutdown", "droppedChunks", dropped)
		}
	}

	retWG.Wait()
	logger.Info("fathom server stopped")
}

func parseLogLevel(raw string) slog.Level {
	switch raw {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
