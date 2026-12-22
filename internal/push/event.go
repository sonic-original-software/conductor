//revive:disable:package-comments
package push

import (
	"git.sonicoriginal.software/conductor/internal/installation"
	"git.sonicoriginal.software/conductor/internal/repository"
)

// Event defines push event data
type Event struct {
	InstallationID installation.ID
	RepositoryID   repository.ID
	Repository     string
	Ref            string
	SHA            string
}
