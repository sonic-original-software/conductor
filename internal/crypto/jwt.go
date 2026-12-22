//revive:disable:package-comments
package crypto

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"time"
)

// SignJWT creates a signed JWT
func SignJWT(appID string, key *rsa.PrivateKey) (string, error) {
	now := time.Now().Unix()

	headerJSON := `{"alg":"RS256","typ":"JWT"}`
	payloadJSON, err := json.Marshal(map[string]any{
		"iat": now - 60,  // 60s back for clock drift (per GitHub docs)
		"exp": now + 540, // 9m expiry (GitHub max is 10m)
		"iss": appID,     // GitHub App ID or Client ID
	})
	if err != nil {
		return "", err
	}

	signingInput := base64.RawURLEncoding.EncodeToString([]byte(headerJSON)) + "." +
		base64.RawURLEncoding.EncodeToString(payloadJSON)

	sum := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}

	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}
