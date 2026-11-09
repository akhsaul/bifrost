package traycer

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/bytedance/sonic"
	"github.com/valyala/fasthttp"
)

const (
	// DefaultAuthnBaseURL is the default Traycer authn domain.
	DefaultAuthnBaseURL = "https://authn.traycer.ai"
	// DefaultServerBaseURL is the default Traycer inference & models domain.
	DefaultServerBaseURL = "https://server.traycer.ai"
	// DefaultAccountContext is the default account context header value.
	DefaultAccountContext = "PERSONAL"
	// DefaultClientID is the client_id for the CLI device-code flow.
	DefaultClientID = "cli"
)

// GenerateMessageID generates a pseudo-unique message ID for Traycer headers (msg_<32 hex chars>).
func GenerateMessageID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("msg_%016x", os.Getpid())
	}
	return "msg_" + hex.EncodeToString(b)
}

// SetInferenceHeaders sets the required headers on a request to Traycer's inference gateway.
func SetInferenceHeaders(req *fasthttp.Request, token, accountContext, userQuery string) {
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if accountContext == "" {
		accountContext = DefaultAccountContext
	}
	req.Header.Set("x-traycer-account-context", accountContext)
	req.Header.Set("x-traycer-message-id", GenerateMessageID())
	if userQuery != "" {
		req.Header.Set("x-traycer-user-query", base64.StdEncoding.EncodeToString([]byte(userQuery)))
	}
	req.Header.Set("Accept", "*/*")
}

// ReadSavedCredentials tries to read Traycer credentials from ~/.traycer/cli/credentials.
func ReadSavedCredentials() (*TraycerCredentials, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	credPath := filepath.Join(home, ".traycer", "cli", "credentials")
	data, err := os.ReadFile(credPath)
	if err != nil {
		return nil, err
	}
	var creds TraycerCredentials
	if err := sonic.Unmarshal(data, &creds); err != nil {
		return nil, err
	}
	return &creds, nil
}

// ResolveInitialToken finds an access token or refresh token from:
// 1. Explicitly configured key/secret
// 2. Environment variables (TRAYCER_API_KEY, TRAYCER_TOKEN, TRAYCER_REFRESH_TOKEN)
// 3. ~/.traycer/cli/credentials
func ResolveInitialToken(explicitVal, explicitRefresh string) (token string, refreshToken string) {
	token = strings.TrimSpace(explicitVal)
	refreshToken = strings.TrimSpace(explicitRefresh)

	if token != "" || refreshToken != "" {
		return token, refreshToken
	}

	if token == "" {
		token = strings.TrimSpace(os.Getenv("TRAYCER_API_KEY"))
	}
	if token == "" {
		token = strings.TrimSpace(os.Getenv("TRAYCER_TOKEN"))
	}
	if refreshToken == "" {
		refreshToken = strings.TrimSpace(os.Getenv("TRAYCER_REFRESH_TOKEN"))
	}

	// If either token or refreshToken is still missing, check ~/.traycer/cli/credentials
	if token == "" || refreshToken == "" {
		if creds, err := ReadSavedCredentials(); err == nil && creds != nil {
			if token == "" {
				token = strings.TrimSpace(creds.Token)
			}
			if refreshToken == "" {
				refreshToken = strings.TrimSpace(creds.RefreshToken)
			}
		}
	}
	return token, refreshToken
}

// IsGeminiModel checks if a model should use Traycer's Gemini inference endpoint.
func IsGeminiModel(model, provider string) bool {
	p := strings.ToLower(provider)
	if p == "gemini" || p == "google" {
		return true
	}
	m := strings.ToLower(model)
	return strings.Contains(m, "gemini")
}
