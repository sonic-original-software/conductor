//revive:disable:package-comments
package tenant

import (
	"context"
	"log/slog"
)

// Provision a tenant
func Provision(ctx context.Context, tenantID int64) error {
	slog.InfoContext(ctx, "provisioning tenant", "tenantID", tenantID)

	return nil
}
