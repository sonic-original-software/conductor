//revive:disable:package-comments
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/caarlos0/env/v11"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"git.sonicoriginal.software/conductor/internal/github"
	"git.sonicoriginal.software/conductor/internal/logging"
	"git.sonicoriginal.software/conductor/internal/tenant"
	"git.sonicoriginal.software/conductor/internal/tracing"
)

type config struct {
	Port string `env:"PORT" envDefault:"8080"`
}

func main() {
	serviceCtx := context.Background()
	slog.SetDefault(slog.New(logging.Handler{
		Handler: slog.NewJSONHandler(os.Stdout, nil),
	}))

	shutdownTracing, err := tracing.Init(serviceCtx)
	if err != nil {
		slog.Error("failed to initialize tracing", "error", err)
		os.Exit(1)
	}

	cfg, err := env.ParseAs[config]()
	if err != nil {
		slog.Error("invalid service configuration", "error", err)
		os.Exit(1)
	}

	ghcfg, err := env.ParseAs[github.Config]()
	if err != nil {
		slog.Error("invalid github configuration", "error", err)
		os.Exit(1)
	}

	var wg sync.WaitGroup

	githubEventHandler, err := github.RegisterHandler(
		serviceCtx, &ghcfg, &wg, tenant.Provision, tenant.Deprovision, tenant.Build)
	if err != nil {
		slog.Error("could not create github service", "error", err)
		os.Exit(1)
	}

	r := chi.NewRouter()
	r.Use(middleware.Heartbeat("/healthz"))
	r.Use(middleware.Heartbeat("/readyz"))
	r.Use(middleware.RequestID)
	r.Use(otelhttp.NewMiddleware("", otelhttp.WithRouteTracking()))
	r.Use(middleware.RequestLogger(logging.LogFormatter{}))
	r.Use(middleware.Recoverer)
	r.Use(middleware.ClientIPFromHeader("CF-Connecting-IP"))
	r.Use(middleware.Timeout(60 * time.Second))
	r.Use(otelhttp.RouteMiddleware)

	r.With(
		github.VerifyWebhook([]byte(ghcfg.WebhookSecret)),
	).Post("/github/events", githubEventHandler)

	ctx, stop := signal.NotifyContext(serviceCtx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	srv := &http.Server{
		Addr: "0.0.0.0" + ":" + cfg.Port, Handler: r,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	go func() {
		slog.Info("conductor listening", "addr", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("server failed", "err", err)
			os.Exit(1)
		}
	}()

	<-ctx.Done()
	slog.Info("shutting down")

	shutdownCtx, cancel := context.WithTimeout(serviceCtx, 10*time.Second)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.Error("shutdown error", "err", err)
		os.Exit(1)
	}

	wg.Wait()

	tracingCtx, cancel := context.WithTimeout(serviceCtx, 5*time.Second)
	defer cancel()

	if err := shutdownTracing(tracingCtx); err != nil {
		slog.Error("failed to shut down tracing", "error", err)
	}
}
