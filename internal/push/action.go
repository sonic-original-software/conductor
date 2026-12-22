//revive:disable:package-comments
package push

import (
	"context"

	"git.sonicoriginal.software/conductor/internal/build"
)

// Action declares a push action
type Action func(context.Context, *build.Spec) error
