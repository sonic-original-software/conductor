//revive:disable:package-comments
package github

// Config holds GitHub Config data
type Config struct {
	WebhookSecret string `env:"GITHUB_WEBHOOK_SECRET,notEmpty"`
	AppClientID   string `env:"GITHUB_APP_CLIENT_ID,notEmpty"`
	AppPrivateKey string `env:"GITHUB_APP_PRIVATE_KEY,notEmpty"`
}
