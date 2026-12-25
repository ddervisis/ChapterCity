// Package app is Chapter City's samber/do/v2 composition root, wiring concrete services,
// interface consumers, /readyz health checks, and ordered graceful shutdown.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/samber/do/v2"

	"github.com/ddervisis/ChapterCity/internal/acquisition"
	"github.com/ddervisis/ChapterCity/internal/auth"
	"github.com/ddervisis/ChapterCity/internal/config"
	ccrypto "github.com/ddervisis/ChapterCity/internal/crypto"
	"github.com/ddervisis/ChapterCity/internal/db"
	"github.com/ddervisis/ChapterCity/internal/importer"
	"github.com/ddervisis/ChapterCity/internal/jobs"
	"github.com/ddervisis/ChapterCity/internal/library"
	"github.com/ddervisis/ChapterCity/internal/media"
	"github.com/ddervisis/ChapterCity/internal/metadata"
	"github.com/ddervisis/ChapterCity/internal/netutil"
	"github.com/ddervisis/ChapterCity/internal/notify"
	"github.com/ddervisis/ChapterCity/internal/web"
)

const httpClientTimeout = 20 * time.Second

// App holds the root samber/do/v2 injector and resolved entrypoints.
type App struct {
	injector do.Injector
	cfg      *config.Config
	logger   *slog.Logger
	server   *web.Server
}

var (
	_ do.HealthcheckerWithContext      = (*db.Store)(nil)
	_ do.ShutdownerWithContextAndError = (*db.Store)(nil)
	_ do.ShutdownerWithContextAndError = (*media.CoverCache)(nil)
	_ do.ShutdownerWithContextAndError = (*jobs.Queue)(nil)
	_ do.ShutdownerWithContextAndError = (*acquisition.Service)(nil)
	_ do.ShutdownerWithContextAndError = (*web.Server)(nil)
)

type injectorHealthChecker struct {
	injector do.Injector
}

func (h *injectorHealthChecker) CheckReadiness(ctx context.Context) error {
	report := h.injector.HealthCheckWithContext(ctx)
	var errs []error
	for name, err := range report {
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		}
	}

	return errors.Join(errs...)
}

// New constructs and wires the complete Chapter City application container.
func New(ctx context.Context, getenv func(string) string) (*App, error) {
	if getenv == nil {
		getenv = os.Getenv
	}

	injector := do.New()
	provideCoreServices(ctx, injector, getenv)
	provideAppServices(ctx, injector)

	cfg, err := do.Invoke[*config.Config](injector)
	if err != nil {
		return nil, fmt.Errorf("init config: %w", err)
	}

	logger, err := do.Invoke[*slog.Logger](injector)
	if err != nil {
		return nil, fmt.Errorf("init logger: %w", err)
	}

	server, err := do.Invoke[*web.Server](injector)
	if err != nil {
		_ = injector.ShutdownWithContext(ctx)
		return nil, fmt.Errorf("init server: %w", err)
	}

	return &App{
		injector: injector,
		cfg:      cfg,
		logger:   logger,
		server:   server,
	}, nil
}

func provideCoreServices(ctx context.Context, injector do.Injector, getenv func(string) string) {
	do.Provide(injector, func(_ do.Injector) (*config.Config, error) {
		return config.Load(getenv)
	})

	do.Provide(injector, func(i do.Injector) (*slog.Logger, error) {
		cfg := do.MustInvoke[*config.Config](i)
		return newLogger(cfg), nil
	})

	do.Provide(injector, func(i do.Injector) (*ccrypto.Cipher, error) {
		cfg := do.MustInvoke[*config.Config](i)
		key, err := ccrypto.LoadOrGenerateKey(cfg.ConfigDir, cfg.MasterKeyEnv)
		if err != nil {
			return nil, err
		}

		return ccrypto.NewCipher(key)
	})

	do.ProvideNamed(injector, "http-public", func(_ do.Injector) (*http.Client, error) {
		return netutil.NewPublicHTTPClient(httpClientTimeout), nil
	})

	do.ProvideNamed(injector, "http-local", func(_ do.Injector) (*http.Client, error) {
		return netutil.NewLocalIntegrationHTTPClient(httpClientTimeout), nil
	})

	do.Provide(injector, func(i do.Injector) (*db.Store, error) {
		cfg := do.MustInvoke[*config.Config](i)
		return db.Open(ctx, cfg.DBPath())
	})
}

func provideAppServices(ctx context.Context, injector do.Injector) {
	do.Provide(injector, func(i do.Injector) (*auth.Service, error) {
		cfg := do.MustInvoke[*config.Config](i)
		store := do.MustInvoke[*db.Store](i)
		return auth.NewService(cfg, store)
	})

	do.Provide(injector, func(i do.Injector) (*media.CoverCache, error) {
		cfg := do.MustInvoke[*config.Config](i)
		pubClient := do.MustInvokeNamed[*http.Client](i, "http-public")
		return media.NewCoverCache(cfg.ConfigDir, pubClient)
	})

	do.Provide(injector, func(i do.Injector) (*metadata.Aggregator, error) {
		cfg := do.MustInvoke[*config.Config](i)
		logger := do.MustInvoke[*slog.Logger](i)
		pubClient := do.MustInvokeNamed[*http.Client](i, "http-public")

		return metadata.NewAggregator(
			metadata.NewAniListClient("", cfg.Metadata.AniListRPMLimit, pubClient),
			metadata.NewMangaDexClient("", pubClient),
			metadata.NewMangaUpdatesClient("", pubClient),
			logger,
		), nil
	})

	do.Provide(injector, func(i do.Injector) (*library.Service, error) {
		store := do.MustInvoke[*db.Store](i)
		metaSvc := do.MustInvokeAs[metadata.Service](i)
		covers := do.MustInvokeAs[library.CoverCacher](i)
		logger := do.MustInvoke[*slog.Logger](i)

		return library.NewService(ctx, store, metaSvc, covers, logger)
	})

	do.Provide(injector, func(i do.Injector) (*db.ConnectionRepository, error) {
		return db.NewConnectionRepository(do.MustInvoke[*db.Store](i)), nil
	})

	do.Provide(injector, func(i do.Injector) (*notify.Service, error) {
		repo := do.MustInvokeAs[notify.Repository](i)
		cipher := do.MustInvoke[*ccrypto.Cipher](i)
		pubClient := do.MustInvokeNamed[*http.Client](i, "http-public")
		localClient := do.MustInvokeNamed[*http.Client](i, "http-local")
		logger := do.MustInvoke[*slog.Logger](i)

		return notify.NewService(repo, cipher, pubClient, localClient, logger), nil
	})

	do.Provide(injector, func(i do.Injector) (*importer.Service, error) {
		store := do.MustInvoke[*db.Store](i)
		libSvc := do.MustInvokeAs[importer.LibraryAccess](i)
		notifier := do.MustInvokeAs[notify.Dispatcher](i)
		logger := do.MustInvoke[*slog.Logger](i)

		return importer.NewService(store, libSvc, notifier, logger), nil
	})

	do.Provide(injector, func(i do.Injector) (*acquisition.Service, error) {
		cfg := do.MustInvoke[*config.Config](i)
		store := do.MustInvoke[*db.Store](i)
		cipher := do.MustInvoke[*ccrypto.Cipher](i)
		impSvc := do.MustInvokeAs[acquisition.DownloadImporter](i)
		notifier := do.MustInvokeAs[notify.Dispatcher](i)
		pubClient := do.MustInvokeNamed[*http.Client](i, "http-public")
		localClient := do.MustInvokeNamed[*http.Client](i, "http-local")
		logger := do.MustInvoke[*slog.Logger](i)

		svc, err := acquisition.NewService(store, cipher, cfg.ConfigDir, pubClient, localClient, impSvc, notifier, logger)
		if err != nil {
			return nil, err
		}
		if err := svc.StartDownloadManager(context.Background()); err != nil { //nolint:contextcheck // manager lifecycle is owned by svc.Shutdown.
			return nil, err
		}
		return svc, nil
	})

	do.Provide(injector, func(i do.Injector) (*jobs.Queue, error) {
		store := do.MustInvoke[*db.Store](i)
		libSvc := do.MustInvoke[*library.Service](i)
		acqSvc := do.MustInvoke[*acquisition.Service](i)
		notifier := do.MustInvokeAs[notify.Dispatcher](i)
		logger := do.MustInvoke[*slog.Logger](i)

		q, err := jobs.NewQueue(ctx, store, logger)
		if err != nil {
			return nil, err
		}
		registerCommandHandlers(q, store, libSvc, acqSvc, notifier)
		q.Start(context.Background()) //nolint:contextcheck // worker lifecycle is owned by q.Shutdown during graceful app shutdown.
		return q, nil
	})

	do.ProvideValue(injector, &injectorHealthChecker{injector: injector})

	do.Provide(injector, func(i do.Injector) (*web.Server, error) {
		_ = do.MustInvoke[*ccrypto.Cipher](i)
		return web.NewServer(web.ServerDeps{
			Config:      do.MustInvoke[*config.Config](i),
			Logger:      do.MustInvoke[*slog.Logger](i),
			Auth:        do.MustInvokeAs[web.AuthService](i),
			Health:      do.MustInvokeAs[web.HealthChecker](i),
			Library:     do.MustInvokeAs[web.LibraryService](i),
			Covers:      do.MustInvokeAs[web.CoverReader](i),
			Tasks:       do.MustInvokeAs[web.TaskQueueService](i),
			Acquisition: do.MustInvokeAs[web.AcquisitionService](i),
			Notify:      do.MustInvokeAs[web.NotifyService](i),
		}), nil
	})
}

// Config returns the resolved bootstrap configuration.
func (a *App) Config() *config.Config {
	return a.cfg
}

// Logger returns the configured structured logger.
func (a *App) Logger() *slog.Logger {
	return a.logger
}

// Server returns the wired HTTP server.
func (a *App) Server() *web.Server {
	return a.server
}

// Run starts the HTTP server until ctx is canceled, then executes ordered graceful shutdown.
func (a *App) Run(ctx context.Context) error {
	errCh := make(chan error, 1)
	go func() {
		errCh <- a.server.Start()
	}()

	select {
	case err := <-errCh:
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = a.Shutdown(shutdownCtx)
		return err
	case <-ctx.Done():
		a.logger.Info("shutdown signal received")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()

		if err := a.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("graceful shutdown: %w", err)
		}

		return <-errCh
	}
}

// Shutdown triggers samber/do/v2 ordered reverse-dependency shutdown (HTTP -> DB WAL checkpoint).
func (a *App) Shutdown(ctx context.Context) error {
	report := a.injector.ShutdownWithContext(ctx)
	if report != nil && !report.Succeed {
		var errs []error
		for name, err := range report.Errors {
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", name, err))
			}
		}
		return errors.Join(errs...)
	}

	return nil
}

func newLogger(cfg *config.Config) *slog.Logger {
	opts := &slog.HandlerOptions{
		Level:       cfg.LogLevel(),
		ReplaceAttr: web.RedactAttr,
	}

	var handler slog.Handler
	if cfg.IsDev() {
		handler = slog.NewTextHandler(os.Stdout, opts)
	} else {
		handler = slog.NewJSONHandler(os.Stdout, opts)
	}

	return slog.New(handler)
}
