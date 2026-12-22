//revive:disable:package-comments
package github

import (
	"context"
	"log/slog"

	go_github "github.com/google/go-github/v93/github"

	"git.sonicoriginal.software/conductor/internal/build"
	"git.sonicoriginal.software/conductor/internal/push"
)

// PushEventFromPush generates a push event from github push event data
func PushEventFromPush(e *go_github.PushEvent) *push.Event {
	if e.GetDeleted() {
		return nil
	}

	installationID := e.GetInstallation().GetID()
	repoID := e.GetRepo().GetID()

	return &push.Event{
		InstallationID: installationID,
		RepositoryID:   repoID,
		Repository:     e.GetRepo().GetFullName(),
		Ref:            e.GetRef(),
		SHA:            e.GetAfter(),
	}
}

// OnPush handles push events
func OnPush(appAuth *AppAuth, action push.Action) push.Handler {
	return func(ctx context.Context, event *push.Event) error {
		if event == nil {
			return nil
		}

		if event.InstallationID == 0 || event.RepositoryID == 0 {
			slog.WarnContext(ctx, "missing installation or repo ID")
			return nil
		}

		logger := slog.With("installationID", event.InstallationID, "repoID", event.RepositoryID)
		_ = logger

		ghc, err := appAuth.InstallationClient(ctx, event.InstallationID, event.RepositoryID)
		if err != nil {
			return err
		}

		_ = ghc

		// TODO Use ghc to fetch files and generate spec

		spec := &build.Spec{
			Pipeline: []byte{},
			Services: []byte{},
		}
		return action(ctx, spec)
	}
}
