//revive:disable:package-comments
package system

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
)

const (
	systemDispatchTimeoutSeconds = 30
)

// Dispatch to a callback
func Dispatch(ctx context.Context, wg *sync.WaitGroup, fn func(ctx context.Context) error) {
	wg.Go(func() {
		dispatchCtx, cancel := context.WithTimeout(ctx, systemDispatchTimeoutSeconds*time.Second)
		defer cancel()

		dispatchCtx, span := otel.Tracer("conductor/system").Start(dispatchCtx, "dispatch")
		defer span.End()

		if err := fn(dispatchCtx); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			slog.ErrorContext(dispatchCtx, "dispatch failed", "error", err)
		}
	})
}
