//revive:disable:package-comments
package github

import (
	"context"
	"log/slog"

	go_github "github.com/google/go-github/v93/github"

	"git.sonicoriginal.software/conductor/internal/installation"
)

// InstallationEventFromEvent generates an installation event from github installation event data
func InstallationEventFromEvent(e *go_github.InstallationEvent) installation.Event {
	return installation.Event{
		Action:         e.GetAction(),
		InstallationID: e.GetInstallation().GetID(),
		Account:        e.GetInstallation().GetAccount().GetLogin(),
	}
}

// OnInstallation handles installation events
func OnInstallation(created, deleted installation.Action) installation.Handler {
	return func(ctx context.Context, event installation.Event) error {
		if event.InstallationID == 0 {
			slog.WarnContext(ctx, "missing installation")
			return nil
		}

		logger := slog.With("installationID", event.InstallationID)
		logger.InfoContext(ctx, "installation event", "action", event.Action)

		switch event.Action {
		case "created":
			return created(ctx, event.InstallationID)
		case "deleted":
			return deleted(ctx, event.InstallationID)
		}

		return nil
	}
}
