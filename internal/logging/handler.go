//revive:disable:package-comments
package logging

import (
	"context"
	"io"
	"log/slog"

	"github.com/go-chi/chi/v5/middleware"
	"go.opentelemetry.io/otel/trace"
)

// NewHandler returns conductor's log handler
func NewHandler(out io.Writer) slog.Handler {
	return handler{Handler: slog.NewJSONHandler(out, nil)}
}

// handler adds the attributes of the HTTP request being served and the current
// trace and span IDs
type handler struct {
	slog.Handler
}

func (h handler) Handle(ctx context.Context, record slog.Record) error {
	if entry, ok := ctx.Value(middleware.LogEntryCtxKey).(LogEntry); ok {
		record.AddAttrs(entry.attrs...)
	}

	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		record.AddAttrs(
			slog.String("trace_id", sc.TraceID().String()),
			slog.String("span_id", sc.SpanID().String()),
		)
	}

	return h.Handler.Handle(ctx, record)
}

func (h handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return handler{Handler: h.Handler.WithAttrs(attrs)}
}

func (h handler) WithGroup(name string) slog.Handler {
	return handler{Handler: h.Handler.WithGroup(name)}
}
