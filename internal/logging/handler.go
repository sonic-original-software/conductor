//revive:disable:package-comments
package logging

import (
	"context"
	"log/slog"

	"github.com/go-chi/chi/v5/middleware"
	"go.opentelemetry.io/otel/trace"
)

// Handler defines a structured log handler
type Handler struct {
	slog.Handler
}

// Handle structured logging
func (h Handler) Handle(ctx context.Context, record slog.Record) error {
	if entry, ok := ctx.Value(middleware.LogEntryCtxKey).(LogEntry); ok {
		record.AddAttrs(entry.attrs...)
	}

	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		record.AddAttrs(
			slog.String("traceID", sc.TraceID().String()),
			slog.String("spanID", sc.SpanID().String()),
		)
	}

	return h.Handler.Handle(ctx, record)
}

// WithAttrs configures a handler with attributes
func (h Handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return Handler{Handler: h.Handler.WithAttrs(attrs)}
}

// WithGroup configures a handler for a group
func (h Handler) WithGroup(name string) slog.Handler {
	return Handler{Handler: h.Handler.WithGroup(name)}
}
