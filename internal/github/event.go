package github

import (
	"context"
	"errors"
	"sync"
	"time"

	go_github "github.com/google/go-github/v93/github"
)

const (
	systemDispatchTimeoutSeconds = 30
)

type BuildTrigger struct {
	InstallationID int64
	RepoID         int64
	RepoFullName   string
	Ref            string
	HeadSHA        string
}

func buildTriggerFromPush(e *go_github.PushEvent) (*BuildTrigger, error) {
	if e.GetDeleted() {
		return nil, nil
	}

	installationID, repoID := e.GetInstallation().GetID(), e.GetRepo().GetID()
	if installationID == 0 || repoID == 0 {
		return nil, errors.New("missing installation or repo ID")
	}

	return &BuildTrigger{
		InstallationID: installationID,
		RepoID:         repoID,
		RepoFullName:   e.GetRepo().GetFullName(),
		Ref:            e.GetRef(),
		HeadSHA:        e.GetAfter(),
	}, nil
}

type InstallationChange struct {
	Action         string
	InstallationID int64
	Account        string
}

func installationChangeFromEvent(e *go_github.InstallationEvent) InstallationChange {
	return InstallationChange{
		Action:         e.GetAction(),
		InstallationID: e.GetInstallation().GetID(),
		Account:        e.GetInstallation().GetAccount().GetLogin(),
	}
}

type EventMonitor struct {
	Auth           *AppAuth
	ServiceCtx     context.Context
	WG             *sync.WaitGroup
	OnInstallation func(ctx context.Context, change InstallationChange)
	OnBuild        func(ctx context.Context, ghc *go_github.Client, trigger *BuildTrigger)
}

func (m *EventMonitor) systemDispatch(fn func(ctx context.Context)) {
	m.WG.Go(func() {
		ctx, cancel := context.WithTimeout(m.ServiceCtx, systemDispatchTimeoutSeconds*time.Second)
		defer cancel()
		fn(ctx)
	})
}
