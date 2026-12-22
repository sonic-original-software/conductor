//revive:disable:package-comments
package github

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/go-chi/chi/v5/middleware"
	go_github "github.com/google/go-github/v93/github"
	"go.opentelemetry.io/otel/trace"

	"git.sonicoriginal.software/conductor/internal/crypto"
	"git.sonicoriginal.software/conductor/internal/installation"
	"git.sonicoriginal.software/conductor/internal/push"
	"git.sonicoriginal.software/conductor/internal/system"
)

// RegisterHandler registers the handler and returns its handler for assigning to routes
func RegisterHandler(
	ctx context.Context,
	cfg *Config,
	wg *sync.WaitGroup,
	installAction installation.Action,
	deleteAction installation.Action,
	pushAction push.Action,
) (http.HandlerFunc, error) {
	privateKey, err := crypto.ParsePrivateKey([]byte(cfg.AppPrivateKey))
	if err != nil {
		return nil, err
	}

	ghClient, err := go_github.NewClient(go_github.WithTimeout(10 * time.Second))
	if err != nil {
		return nil, err
	}

	appAuth := &AppAuth{GHClient: ghClient, ClientID: cfg.AppClientID, PrivateKey: privateKey}

	onInstall := OnInstallation(installAction, deleteAction)
	onPush := OnPush(appAuth, pushAction)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		payload, err := io.ReadAll(r.Body)
		if err != nil {
			slog.ErrorContext(r.Context(), "failed to read body", "error", err)
			http.Error(w, "failed to read body", http.StatusBadRequest)
			return
		}

		ghEvent := go_github.WebHookType(r)
		slog.InfoContext(
			r.Context(), "received github event",
			"event", ghEvent,
			"delivery", go_github.DeliveryID(r))

		event, err := go_github.ParseWebHook(ghEvent, payload)
		if err != nil {
			slog.ErrorContext(r.Context(), "unable to parse event", "error", err)
			http.Error(w, "unable to parse event", http.StatusBadRequest)
			return
		}

		ctx := context.WithValue(ctx, middleware.LogEntryCtxKey, middleware.GetLogEntry(r))
		ctx = trace.ContextWithSpanContext(ctx, trace.SpanContextFromContext(r.Context()))
		var push *push.Event

		switch event := event.(type) {
		case *go_github.InstallationEvent:
			change := InstallationEventFromEvent(event)
			system.Dispatch(ctx, wg, func(ctx context.Context) error { return onInstall(ctx, change) })
		case *go_github.PushEvent:
			push = PushEventFromPush(event)
			system.Dispatch(ctx, wg, func(ctx context.Context) error { return onPush(ctx, push) })
		default:
			w.WriteHeader(http.StatusOK)
			return
		}

		w.WriteHeader(http.StatusAccepted)
	}), nil
}
