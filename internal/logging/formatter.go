//revive:disable:package-comments
package logging

import (
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5/middleware"
)

// LogFormatter defines a formatted log
type LogFormatter struct{}

// NewLogEntry creates a formatted new log entry
func (LogFormatter) NewLogEntry(r *http.Request) middleware.LogEntry {
	return LogEntry{
		ctx: r.Context(),
		attrs: []slog.Attr{
			slog.String("method", r.Method),
			slog.String("path", r.URL.Path),
			slog.String("requestID", middleware.GetReqID(r.Context())),
		},
	}
}
