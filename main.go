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

	go_github "github.com/google/go-github/v93/github"

	"git.sonicoriginal.software/conductor/internal/github"
	"git.sonicoriginal.software/conductor/internal/health"
)

func main() {
	serviceCtx := context.Background()
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	webhookSecret := []byte(os.Getenv("GITHUB_WEBHOOK_SECRET"))
	clientID := os.Getenv("GITHUB_APP_CLIENT_ID")
	rawKey := os.Getenv("GITHUB_APP_PRIVATE_KEY")
	if len(webhookSecret) == 0 || clientID == "" || rawKey == "" {
		slog.Error("GITHUB_WEBHOOK_SECRET, GITHUB_APP_CLIENT_ID, and GITHUB_APP_PRIVATE_KEY are required")
		os.Exit(1)
	}

	privateKey, err := github.ParsePrivateKey([]byte(rawKey))
	if err != nil {
		slog.Error("invalid GITHUB_APP_PRIVATE_KEY", "err", err)
		os.Exit(1)
	}

	ghClient, err := go_github.NewClient(go_github.WithTimeout(10 * time.Second))
	if err != nil {
		slog.Error("unable to create github client", "err", err)
		os.Exit(1)
	}

	appAuth := &github.AppAuth{GHClient: ghClient, ClientID: clientID, PrivateKey: privateKey}
	var wg sync.WaitGroup
	ghEventMonitor := github.EventMonitor{
		Auth:       appAuth,
		ServiceCtx: serviceCtx,
		WG:         &wg,
		OnInstallation: func(ctx context.Context, change github.InstallationChange) {
			slog.InfoContext(ctx, "installation change", "action", change.Action, "id", change.InstallationID, "account", change.Account)
		},
		OnBuild: func(ctx context.Context, _ *go_github.Client, trigger *github.BuildTrigger) {
			slog.InfoContext(ctx, "build triggered", "repo", trigger.RepoFullName, "ref", trigger.Ref, "sha", trigger.HeadSHA)
		},
	}

	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", health.ServeHTTP)
	mux.HandleFunc("GET /readyz", health.ServeHTTP)

	mux.Handle("POST /github/events", &github.WebhookVerifier{
		Secret: webhookSecret,
		Next:   &ghEventMonitor,
	})

	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	ctx, stop := signal.NotifyContext(serviceCtx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()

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
}
