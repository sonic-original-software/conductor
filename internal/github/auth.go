package github

import (
	"context"
	"crypto/rsa"
	"errors"
	"fmt"
	"net/http"

	go_github "github.com/google/go-github/v93/github"
)

type AppAuth struct {
	GHClient   *go_github.Client
	ClientID   string
	PrivateKey *rsa.PrivateKey
}

func (app AppAuth) InstallationClient(
	ctx context.Context,
	installationID int64,
	repoID int64,
) (*go_github.Client, error) {
	appJWT, err := signAppJWT(app.ClientID, app.PrivateKey)
	if err != nil {
		return nil, fmt.Errorf("sign app jwt: %w", err)
	}

	appClient, err := app.GHClient.Clone(go_github.WithAuthToken(appJWT))
	if err != nil {
		return nil, fmt.Errorf("clone app client: %w", err)
	}

	var opts *go_github.InstallationTokenOptions
	if repoID > 0 {
		opts = &go_github.InstallationTokenOptions{RepositoryIDs: []int64{repoID}}
	}

	token, resp, err := appClient.Apps.CreateInstallationToken(ctx, installationID, opts)
	if err != nil {
		return nil, fmt.Errorf("create installation token: %w", err)
	} else if resp == nil || resp.StatusCode != http.StatusCreated {
		return nil, errors.New("unexpected response creating installation token")
	}

	return app.GHClient.Clone(go_github.WithAuthToken(token.GetToken()))
}
