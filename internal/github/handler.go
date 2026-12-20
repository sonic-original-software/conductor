package github

import (
	"context"
	"io"
	"log/slog"
	"net/http"

	go_github "github.com/google/go-github/v93/github"
)

func (m *EventMonitor) ServeHTTP(
	w http.ResponseWriter,
	r *http.Request,
) {
	payload, err := io.ReadAll(r.Body)
	if err != nil {
		slog.ErrorContext(r.Context(), "failed to read body", "error", err)
		http.Error(w, "failed to read body", http.StatusBadRequest)
		return
	}

	ghEvent := go_github.WebHookType(r)
	slog.Info("received github event",
		"event", ghEvent,
		"delivery", go_github.DeliveryID(r),
	)

	event, err := go_github.ParseWebHook(ghEvent, payload)
	if err != nil {
		slog.ErrorContext(r.Context(), "unable to parse event", "error", err)
		http.Error(w, "unable to parse event", http.StatusBadRequest)
		return
	}

	var trigger *BuildTrigger

	switch event := event.(type) {
	case *go_github.InstallationEvent:
		if m.OnInstallation != nil {
			change := installationChangeFromEvent(event)
			m.systemDispatch(func(ctx context.Context) { m.OnInstallation(ctx, change) })
		}

		w.WriteHeader(http.StatusAccepted)
		return
	case *go_github.PushEvent:
		if trigger, err = buildTriggerFromPush(event); err != nil {
			slog.ErrorContext(r.Context(), "invalid push event", "error", err)
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		} else if trigger == nil {
			w.WriteHeader(http.StatusOK)
			return
		}
	default:
		w.WriteHeader(http.StatusOK)
		return
	}

	ghc, err := m.Auth.InstallationClient(r.Context(), trigger.InstallationID, trigger.RepoID)
	if err != nil {
		slog.ErrorContext(r.Context(), "unable to authenticate", "error", err)
		http.Error(w, "unable to authenticate", http.StatusBadGateway)
		return
	}

	if m.OnBuild != nil {
		m.systemDispatch(func(ctx context.Context) { m.OnBuild(ctx, ghc, trigger) })
	}

	w.WriteHeader(http.StatusAccepted)
}
