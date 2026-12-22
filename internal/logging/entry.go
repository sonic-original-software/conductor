//revive:disable:package-comments
package logging

import (
	"context"
	"log/slog"
	"net/http"
	"time"
)

// LogEntry is the data of a log entry
type LogEntry struct {
	ctx   context.Context
	attrs []slog.Attr
}

func (e LogEntry) Write(status, bytes int, _ http.Header, elapsed time.Duration, _ any) {
	slog.LogAttrs(e.ctx, slog.LevelDebug, "request completed",
		append(e.attrs,
			slog.Int("status", status),
			slog.Int("bytes", bytes),
			slog.Duration("elapsed", elapsed),
		)...,
	)
}

// Panic configures panic logging
func (e LogEntry) Panic(v any, stack []byte) {
	slog.LogAttrs(e.ctx, slog.LevelError, "request panicked",
		append(e.attrs,
			slog.Any("panic", v),
			slog.String("stack", string(stack)),
		)...,
	)
}
