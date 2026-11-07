package codebuddy

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/sonic"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/tidwall/gjson"
	"github.com/valyala/fasthttp"
)

const (
	tokenRefreshMargin  = 60 * time.Second
	maxTokenLifetime    = 365 * 24 * time.Hour
	maxRefreshBodyBytes = 64 * 1024
	refreshTimeout      = 20 * time.Second

	permanentBackoffBase = 2 * time.Second
	permanentBackoffCap  = 60 * time.Second
	transientBackoffBase = 500 * time.Millisecond
	transientBackoffCap  = 10 * time.Second

	cacheKeyVersion = "codebuddy-v1"
)

// codebuddyToken is one cached OAuth access token and associated user ID.
type codebuddyToken struct {
	accessToken string
	userID      string
	expiresAt   time.Time
}

// tokenFailure stores negative cache on failed refresh attempts.
type tokenFailure struct {
	err        *schemas.BifrostError
	retryAfter time.Time
	attempts   int
}

// codebuddyTokenEntry is one cache slot behind a single refresh lock.
type codebuddyTokenEntry struct {
	mu           sync.Mutex
	token        *codebuddyToken
	refreshToken string
	userID       string
	failure      *tokenFailure
}

// codebuddyTokenPool maps cache key to *codebuddyTokenEntry.
var codebuddyTokenPool sync.Map

// extractSubFromJWT decodes the payload of an unverified JWT and returns the "sub" claim.
func extractSubFromJWT(token string) string {
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return ""
	}
	payloadSegment := parts[1]
	// Pad base64 if needed
	if m := len(payloadSegment) % 4; m != 0 {
		payloadSegment += strings.Repeat("=", 4-m)
	}
	decoded, err := base64.URLEncoding.DecodeString(payloadSegment)
	if err != nil {
		decoded, err = base64.RawURLEncoding.DecodeString(parts[1])
		if err != nil {
			return ""
		}
	}
	return gjson.GetBytes(decoded, "sub").String()
}

// extractEmailFromJWT decodes the payload of an unverified JWT and returns the "email" claim.
func extractEmailFromJWT(token string) string {
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return ""
	}
	payloadSegment := parts[1]
	if m := len(payloadSegment) % 4; m != 0 {
		payloadSegment += strings.Repeat("=", 4-m)
	}
	decoded, err := base64.URLEncoding.DecodeString(payloadSegment)
	if err != nil {
		decoded, err = base64.RawURLEncoding.DecodeString(parts[1])
		if err != nil {
			return ""
		}
	}
	email := gjson.GetBytes(decoded, "email").String()
	if email == "" {
		email = gjson.GetBytes(decoded, "preferred_username").String()
	}
	return email
}

// resolveCredentials produces the Authorization header value, UserID, and auth mode for one request.
func resolveCredentials(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	client *fasthttp.Client,
	refreshURL string,
	updater schemas.KeyCredentialUpdater,
) (authHeader string, userID string, isOAuth bool, bErr *schemas.BifrostError) {
	// Mode 1: Static API key / Access token
	if token := strings.TrimSpace(key.Value.GetValue()); token != "" {
		uid := ""
		if key.CodeBuddyKeyConfig != nil {
			uid = strings.TrimSpace(key.CodeBuddyKeyConfig.UserID.GetValue())
		}
		if uid == "" {
			uid = extractSubFromJWT(token)
		}
		return "Bearer " + token, uid, false, nil
	}

	// Mode 2: OAuth refresh token
	if key.CodeBuddyKeyConfig == nil || strings.TrimSpace(key.CodeBuddyKeyConfig.RefreshToken.GetValue()) == "" {
		return "", "", false, configurationError(
			"codebuddy: no credentials on this key. Set either value (a static CodeBuddy access token) " +
				"or codebuddy_key_config.refresh_token (OAuth refresh token from the CLI flow).",
		)
	}

	tok, bErr := getAccessToken(ctx, key, client, refreshURL, updater)
	if bErr != nil {
		return "", "", false, bErr
	}
	return "Bearer " + tok.accessToken, tok.userID, true, nil
}

// codebuddyCacheKey derives a deterministic cache key for the credential.
func codebuddyCacheKey(key schemas.Key) string {
	h := sha256.New()
	field := func(s string) {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(s)))
		_, _ = h.Write(n[:])
		_, _ = h.Write([]byte(s))
	}
	field(cacheKeyVersion)
	field(key.ID)
	if key.CodeBuddyKeyConfig != nil {
		field(key.CodeBuddyKeyConfig.UserID.GetValue())
		field(key.CodeBuddyKeyConfig.RefreshToken.GetValue())
	}
	return hex.EncodeToString(h.Sum(nil))
}

// getAccessToken returns a valid OAuth access token for the key, refreshing and caching as needed.
func getAccessToken(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	client *fasthttp.Client,
	refreshURL string,
	updater schemas.KeyCredentialUpdater,
) (*codebuddyToken, *schemas.BifrostError) {
	cacheKey := codebuddyCacheKey(key)
	entry := loadOrCreateEntry(cacheKey)
	now := time.Now()

	// Fast path: valid token cached, return without acquiring lock
	if tok := entry.token; tok != nil && now.Before(tok.expiresAt.Add(-tokenRefreshMargin)) {
		return tok, nil
	}
	if f := entry.failure; f != nil && now.Before(f.retryAfter) {
		return nil, f.err
	}

	entry.mu.Lock()
	defer entry.mu.Unlock()

	// Double check under lock
	now = time.Now()
	if tok := entry.token; tok != nil && now.Before(tok.expiresAt.Add(-tokenRefreshMargin)) {
		return tok, nil
	}
	if f := entry.failure; f != nil && now.Before(f.retryAfter) {
		return nil, f.err
	}

	// Prepare refresh context
	parent := context.Background()
	if ctx != nil {
		parent = context.WithoutCancel(ctx)
	}
	refreshCtx, cancel := context.WithTimeout(parent, refreshTimeout)
	defer cancel()

	currentAccessToken := ""
	if entry.token != nil {
		currentAccessToken = entry.token.accessToken
	} else if key.CodeBuddyKeyConfig != nil {
		currentAccessToken = key.CodeBuddyKeyConfig.AccessToken.GetValue()
	}

	configuredUserID := ""
	if key.CodeBuddyKeyConfig != nil {
		configuredUserID = key.CodeBuddyKeyConfig.UserID.GetValue()
	}
	if entry.userID != "" {
		configuredUserID = entry.userID
	}

	tok, rotatedRefreshToken, bErr := exchangeRefreshToken(
		refreshCtx,
		client,
		entry.liveRefreshToken(key),
		currentAccessToken,
		configuredUserID,
		refreshURL,
	)
	if bErr != nil {
		entry.failure = &tokenFailure{
			err:        bErr,
			retryAfter: time.Now().Add(backoffFor(failureAttempts(entry), isPermanentError(bErr))),
			attempts:   failureAttempts(entry) + 1,
		}
		return nil, bErr
	}

	entry.token = tok
	entry.userID = tok.userID
	entry.adoptRefreshToken(rotatedRefreshToken)
	entry.failure = nil

	if updater != nil && (rotatedRefreshToken != "" || tok.accessToken != "") {
		go func(kID, rTok, aTok string) {
			_ = updater(context.Background(), schemas.CodeBuddy, kID, schemas.KeyCredentialUpdate{
				RefreshToken: rTok,
				AccessToken:  aTok,
			})
		}(key.ID, rotatedRefreshToken, tok.accessToken)
	}

	return tok, nil
}

// liveRefreshToken returns the active refresh token: rotated if present, otherwise configured.
func (e *codebuddyTokenEntry) liveRefreshToken(key schemas.Key) string {
	if e.refreshToken != "" {
		return e.refreshToken
	}
	if key.CodeBuddyKeyConfig != nil {
		return strings.TrimSpace(key.CodeBuddyKeyConfig.RefreshToken.GetValue())
	}
	return ""
}

// adoptRefreshToken stores a rotated refresh token from a successful refresh.
func (e *codebuddyTokenEntry) adoptRefreshToken(rotated string) {
	if strings.TrimSpace(rotated) != "" {
		e.refreshToken = rotated
	}
}

func loadOrCreateEntry(cacheKey string) *codebuddyTokenEntry {
	if val, ok := codebuddyTokenPool.Load(cacheKey); ok {
		return val.(*codebuddyTokenEntry)
	}
	newEntry := &codebuddyTokenEntry{}
	actual, _ := codebuddyTokenPool.LoadOrStore(cacheKey, newEntry)
	return actual.(*codebuddyTokenEntry)
}

// invalidateCachedToken evicts any cached access token for the given key.
func invalidateCachedToken(key schemas.Key) {
	cacheKey := codebuddyCacheKey(key)
	if val, ok := codebuddyTokenPool.Load(cacheKey); ok {
		entry := val.(*codebuddyTokenEntry)
		entry.mu.Lock()
		entry.token = nil
		entry.mu.Unlock()
	}
}

// exchangeRefreshToken exchanges a CodeBuddy refresh token for an access token via POST /v2/plugin/auth/token/refresh.
func exchangeRefreshToken(
	ctx context.Context,
	client *fasthttp.Client,
	refreshToken string,
	currentAccessToken string,
	currentUserID string,
	refreshURL string,
) (*codebuddyToken, string, *schemas.BifrostError) {
	if strings.TrimSpace(refreshToken) == "" {
		return nil, "", configurationError("codebuddy: refresh token is empty")
	}

	req := fasthttp.AcquireRequest()
	resp := fasthttp.AcquireResponse()
	defer fasthttp.ReleaseRequest(req)
	defer fasthttp.ReleaseResponse(resp)

	req.Header.SetMethod(fasthttp.MethodPost)
	req.SetRequestURI(refreshURL)
	req.Header.Set("User-Agent", DefaultUserAgent)
	req.Header.Set("x-domain", DefaultDomain)
	req.Header.Set("x-product", DefaultProduct)
	req.Header.Set("x-auth-refresh-source", "plugin")
	req.Header.Set("x-refresh-token", refreshToken)
	req.Header.Set("x-requested-with", "XMLHttpRequest")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("x-request-id", GenerateUUID())

	if strings.TrimSpace(currentUserID) != "" {
		req.Header.Set("x-user-id", strings.TrimSpace(currentUserID))
	}
	if strings.TrimSpace(currentAccessToken) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(currentAccessToken))
	}

	req.SetBody([]byte("{}"))

	var err error
	if client != nil {
		err = client.DoTimeout(req, resp, refreshTimeout)
	} else {
		err = fasthttp.DoTimeout(req, resp, refreshTimeout)
	}
	if err != nil {
		return nil, "", &schemas.BifrostError{
			StatusCode: schemas.Ptr(http.StatusBadGateway),
			Error: &schemas.ErrorField{
				Message: fmt.Sprintf("codebuddy: token refresh request failed: %v", err),
			},
		}
	}

	statusCode := resp.StatusCode()
	if statusCode != http.StatusOK {
		bErr := parseCodeBuddyError(resp)
		bErr.StatusCode = schemas.Ptr(statusCode)
		return nil, "", bErr
	}

	var tokenResp CodeBuddyOAuthTokenResponse
	if err := sonic.Unmarshal(resp.Body(), &tokenResp); err != nil {
		return nil, "", &schemas.BifrostError{
			StatusCode: schemas.Ptr(http.StatusBadGateway),
			Error: &schemas.ErrorField{
				Message: fmt.Sprintf("codebuddy: failed to decode token refresh response: %v", err),
			},
		}
	}

	if tokenResp.Code != CodeBuddyCodeSuccess || tokenResp.Data == nil {
		msg := tokenResp.Msg
		if msg == "" {
			msg = "token refresh rejected by CodeBuddy"
		}
		return nil, "", &schemas.BifrostError{
			StatusCode: schemas.Ptr(http.StatusUnauthorized),
			Error: &schemas.ErrorField{
				Message: fmt.Sprintf("codebuddy: %s (code %d)", msg, tokenResp.Code),
			},
		}
	}

	data := tokenResp.Data
	if strings.TrimSpace(data.AccessToken) == "" {
		return nil, "", &schemas.BifrostError{
			StatusCode: schemas.Ptr(http.StatusBadGateway),
			Error: &schemas.ErrorField{
				Message: "codebuddy: token refresh succeeded but accessToken is missing",
			},
		}
	}

	// Compute expiration
	expiresIn := data.ExpiresIn
	if expiresIn <= 0 {
		expiresIn = 3600 // default 1 hour
	}
	lifetime := time.Duration(expiresIn) * time.Second
	if lifetime > maxTokenLifetime {
		lifetime = maxTokenLifetime
	}

	// Resolve user ID
	uid := strings.TrimSpace(currentUserID)
	if uid == "" {
		uid = extractSubFromJWT(data.AccessToken)
	}
	if uid == "" && data.RefreshToken != "" {
		uid = extractSubFromJWT(data.RefreshToken)
	}

	tok := &codebuddyToken{
		accessToken: data.AccessToken,
		userID:      uid,
		expiresAt:   time.Now().Add(lifetime),
	}

	return tok, data.RefreshToken, nil
}

func configurationError(msg string) *schemas.BifrostError {
	allowFallbacks := false
	return &schemas.BifrostError{
		StatusCode:     schemas.Ptr(http.StatusBadRequest),
		AllowFallbacks: &allowFallbacks,
		Error: &schemas.ErrorField{
			Message: msg,
			Type:    schemas.Ptr("configuration_error"),
		},
	}
}

func failureAttempts(entry *codebuddyTokenEntry) int {
	if entry.failure == nil {
		return 0
	}
	return entry.failure.attempts
}

func isPermanentError(bErr *schemas.BifrostError) bool {
	if bErr == nil || bErr.StatusCode == nil {
		return false
	}
	code := *bErr.StatusCode
	return code == http.StatusBadRequest || code == http.StatusUnauthorized || code == http.StatusForbidden
}

func backoffFor(attempts int, permanent bool) time.Duration {
	base := transientBackoffBase
	capDuration := transientBackoffCap
	if permanent {
		base = permanentBackoffBase
		capDuration = permanentBackoffCap
	}
	shift := min(uint(attempts), 6)
	backoff := base * (1 << shift)
	return min(backoff, capDuration)
}
