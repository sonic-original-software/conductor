//revive:disable:package-comments
package github

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"net/http"

	go_github "github.com/google/go-github/v93/github"
)

const maxWebhookBodyBytes = 25 << 20

// VerifyWebhook handles verifying github webhook secrets
func VerifyWebhook(webhookSecret []byte) func(next http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, maxWebhookBodyBytes)

			payload, err := go_github.ValidatePayload(r, webhookSecret)
			if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
				http.Error(w, "payload too large", http.StatusRequestEntityTooLarge)
				return
			}

			if err != nil {
				slog.ErrorContext(r.Context(), "invalid signature", "error", err)
				http.Error(w, "invalid signature", http.StatusUnauthorized)
				return
			}

			r.Body = io.NopCloser(bytes.NewReader(payload))
			next.ServeHTTP(w, r)
		})
	}
}
