//revive:disable:package-comments
package tenant

import (
	"context"
	"log/slog"

	"git.sonicoriginal.software/conductor/internal/build"
)

// Build handles generating a build Job
func Build(ctx context.Context, spec *build.Spec) error {
	slog.InfoContext(ctx, "build triggered")
	_ = spec

	return nil
}
