package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"articlesvc-kd7/internal/cache"
	"articlesvc-kd7/internal/config"
	"articlesvc-kd7/internal/database"
	"articlesvc-kd7/internal/handler"
	"articlesvc-kd7/internal/metrics"
	"articlesvc-kd7/internal/middleware"
	"articlesvc-kd7/internal/repository"
	"articlesvc-kd7/internal/service"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		slog.New(slog.NewJSONHandler(os.Stdout, nil)).Error("failed to load configuration", "error", err)
		os.Exit(1)
	}

	logger := newLogger(cfg.LogLevel)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	db, err := database.OpenMySQL(ctx, cfg.Database)
	if err != nil {
		logger.Error("failed to connect to mysql", "error", err)
		os.Exit(1)
	}
	defer func() {
		if cerr := db.Close(); cerr != nil {
			logger.Error("error closing mysql connection pool", "error", cerr)
		}
	}()

	reg := metrics.NewRegistry()
	authorRepo := repository.NewMySQLAuthorRepository(db)
	articleRepo := repository.NewMySQLArticleRepository(db)
	articleCache := cache.NewBoundedArticleCache(
		cfg.Cache.Enabled,
		cfg.Cache.MaxEntries,
		cfg.Cache.TTL,
		cfg.Database.QueryTimeout,
		reg,
	)
	articleSvc := service.NewArticleService(articleRepo, authorRepo, articleCache, reg, cfg.Database.QueryTimeout)

	mux := http.NewServeMux()
	handler.NewArticleHandler(articleSvc, logger, cfg.Server.MaxBodyBytes).RegisterRoutes(mux)
	handler.NewHealthHandler(db).RegisterRoutes(mux)
	mux.Handle("GET /metrics", reg.Handler())

	rootHandler := middleware.Recover(logger, middleware.Observability(logger, reg, mux))

	srv := &http.Server{
		Addr:         ":" + cfg.Server.Port,
		Handler:      rootHandler,
		ReadTimeout:  cfg.Server.ReadTimeout,
		WriteTimeout: cfg.Server.WriteTimeout,
		IdleTimeout:  cfg.Server.IdleTimeout,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("starting articlesvc-kd7 server", "addr", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		if err != nil {
			logger.Error("http server stopped unexpectedly", "error", err)
			os.Exit(1)
		}
	case <-ctx.Done():
		logger.Info("shutdown signal received")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.Server.ShutdownTimeout)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Error("graceful shutdown failed", "error", err)
		os.Exit(1)
	}

	logger.Info("server stopped cleanly")
}

func newLogger(levelStr string) *slog.Logger {
	var level slog.Level
	switch strings.ToLower(strings.TrimSpace(levelStr)) {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	default:
		level = slog.LevelInfo
	}

	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: level,
	}))
}
