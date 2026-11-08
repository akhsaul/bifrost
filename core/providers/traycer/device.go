package traycer

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/sonic"
	schemas "github.com/maximhq/bifrost/core/schemas"
	"github.com/tidwall/gjson"
	"github.com/valyala/fasthttp"
)

var (
	deviceClientOnce sync.Once
	deviceClient     *fasthttp.Client
)

// DeviceFlowClient returns a shared fasthttp.Client configured for device flow calls.
func DeviceFlowClient() *fasthttp.Client {
	deviceClientOnce.Do(func() {
		deviceClient = &fasthttp.Client{
			ReadTimeout:         30 * time.Second,
			WriteTimeout:        30 * time.Second,
			MaxConnsPerHost:     50,
			MaxIdleConnDuration: 30 * time.Second,
		}
	})
	return deviceClient
}

// StartDeviceAuth initiates a Traycer device-code authorization flow.
func StartDeviceAuth(ctx context.Context, client *fasthttp.Client, clientID, hostLabel, authnBase string) (*TraycerDeviceChallenge, *schemas.BifrostError) {
	if client == nil {
		client = DeviceFlowClient()
	}
	if clientID == "" {
		clientID = DefaultClientID
	}
	if hostLabel == "" {
		if h, err := os.Hostname(); err == nil {
			hostLabel = h
		} else {
			hostLabel = "bifrost"
		}
	}
	if authnBase == "" {
		authnBase = DefaultAuthnBaseURL
	}
	authnBase = strings.TrimRight(authnBase, "/")

	reqURL := authnBase + "/api/v3/auth/device/authorize"
	payload := map[string]string{
		"client_id":  clientID,
		"host_label": hostLabel,
	}
	body, err := sonic.Marshal(payload)
	if err != nil {
		return nil, &schemas.BifrostError{
			StatusCode: &[]int{fasthttp.StatusBadRequest}[0],
			Error:      &schemas.ErrorField{Message: fmt.Sprintf("failed to marshal device authorize payload: %v", err)},
		}
	}

	req := fasthttp.AcquireRequest()
	resp := fasthttp.AcquireResponse()
	defer fasthttp.ReleaseRequest(req)
	defer fasthttp.ReleaseResponse(resp)

	req.SetRequestURI(reqURL)
	req.Header.SetMethod(fasthttp.MethodPost)
	req.Header.SetContentType("application/json")
	req.Header.Set("Accept", "application/json")
	req.SetBody(body)

	if err := client.Do(req, resp); err != nil {
		return nil, &schemas.BifrostError{
			StatusCode: &[]int{fasthttp.StatusBadGateway}[0],
			Error:      &schemas.ErrorField{Message: fmt.Sprintf("failed to reach Traycer authn service: %v", err)},
		}
	}

	if resp.StatusCode() != fasthttp.StatusOK {
		return nil, parseTraycerErrorWithMetadata(resp, schemas.RequestType("device_auth"), "")
	}

	var challenge TraycerDeviceChallenge
	if err := sonic.Unmarshal(resp.Body(), &challenge); err != nil {
		return nil, &schemas.BifrostError{
			StatusCode: &[]int{fasthttp.StatusBadGateway}[0],
			Error:      &schemas.ErrorField{Message: fmt.Sprintf("failed to parse Traycer device authorize response: %v", err)},
		}
	}

	if challenge.Interval <= 0 {
		challenge.Interval = 5
	}
	if challenge.ExpiresIn <= 0 {
		challenge.ExpiresIn = 900
	}

	return &challenge, nil
}

// PollDeviceAuth performs a single poll attempt against Traycer's device token endpoint.
func PollDeviceAuth(ctx context.Context, client *fasthttp.Client, clientID, deviceCode, authnBase string) (*TraycerDevicePollResult, *schemas.BifrostError) {
	if client == nil {
		client = DeviceFlowClient()
	}
	if clientID == "" {
		clientID = DefaultClientID
	}
	if authnBase == "" {
		authnBase = DefaultAuthnBaseURL
	}
	authnBase = strings.TrimRight(authnBase, "/")

	reqURL := authnBase + "/api/v3/auth/device/token"
	payload := map[string]string{
		"device_code": deviceCode,
		"client_id":   clientID,
	}
	body, err := sonic.Marshal(payload)
	if err != nil {
		return nil, &schemas.BifrostError{
			StatusCode: &[]int{fasthttp.StatusBadRequest}[0],
			Error:      &schemas.ErrorField{Message: fmt.Sprintf("failed to marshal device token payload: %v", err)},
		}
	}

	req := fasthttp.AcquireRequest()
	resp := fasthttp.AcquireResponse()
	defer fasthttp.ReleaseRequest(req)
	defer fasthttp.ReleaseResponse(resp)

	req.SetRequestURI(reqURL)
	req.Header.SetMethod(fasthttp.MethodPost)
	req.Header.SetContentType("application/json")
	req.Header.Set("Accept", "application/json")
	req.SetBody(body)

	if err := client.Do(req, resp); err != nil {
		return nil, &schemas.BifrostError{
			StatusCode: &[]int{fasthttp.StatusBadGateway}[0],
			Error:      &schemas.ErrorField{Message: fmt.Sprintf("failed to poll Traycer device token: %v", err)},
		}
	}

	statusCode := resp.StatusCode()
	switch statusCode {
	case fasthttp.StatusOK:
		var tokenResp TraycerRefreshResponse
		if err := sonic.Unmarshal(resp.Body(), &tokenResp); err != nil {
			return nil, &schemas.BifrostError{
				StatusCode: &[]int{fasthttp.StatusBadGateway}[0],
				Error:      &schemas.ErrorField{Message: fmt.Sprintf("failed to parse Traycer device token response: %v", err)},
			}
		}

		user, _ := ValidateUserToken(ctx, client, tokenResp.Token, authnBase)
		res := &TraycerDevicePollResult{
			Status:       DevicePollSuccess,
			Token:        tokenResp.Token,
			AccessToken:  tokenResp.Token,
			RefreshToken: tokenResp.RefreshToken,
			User:         user,
		}
		if user != nil {
			res.Email = user.Email
			res.UserID = user.ID
		}
		return res, nil

	case 428: // Precondition Required -> authorization pending
		return &TraycerDevicePollResult{
			Status: DevicePollPending,
		}, nil

	case fasthttp.StatusTooManyRequests: // 429 -> slow down
		retryAfter := 5
		if raHeader := string(resp.Header.Peek("Retry-After")); raHeader != "" {
			if s, err := strconv.Atoi(strings.TrimSpace(raHeader)); err == nil && s > 0 {
				retryAfter = s
			}
		}
		return &TraycerDevicePollResult{
			Status:     DevicePollSlowDown,
			RetryAfter: retryAfter,
		}, nil

	case fasthttp.StatusBadRequest: // 400 -> error, expired, or rejected
		errVal := gjson.GetBytes(resp.Body(), "error").String()
		if errVal == "expired_token" || strings.Contains(errVal, "expired") {
			return &TraycerDevicePollResult{
				Status:  DevicePollExpired,
				Message: "Sign-in request expired before it was approved.",
			}, nil
		}
		if errVal == "access_denied" || strings.Contains(errVal, "denied") {
			return &TraycerDevicePollResult{
				Status:  DevicePollDenied,
				Message: "Sign-in request was denied.",
			}, nil
		}
		return &TraycerDevicePollResult{
			Status:  DevicePollError,
			Message: fmt.Sprintf("Sign-in request rejected: %s", errVal),
		}, nil

	default:
		return nil, parseTraycerErrorWithMetadata(resp, schemas.RequestType("device_token"), "")
	}
}

// RefreshAccessToken refreshes the JWT access token using a refresh token.
func RefreshAccessToken(ctx context.Context, client *fasthttp.Client, refreshToken, lastToken, authnBase string) (string, string, *schemas.BifrostError) {
	if client == nil {
		client = DeviceFlowClient()
	}
	if authnBase == "" {
		authnBase = DefaultAuthnBaseURL
	}
	authnBase = strings.TrimRight(authnBase, "/")

	reqURL := authnBase + "/api/v3/auth/refresh"
	payload := map[string]string{
		"refreshToken": refreshToken,
	}
	body, err := sonic.Marshal(payload)
	if err != nil {
		return "", "", &schemas.BifrostError{
			StatusCode: &[]int{fasthttp.StatusBadRequest}[0],
			Error:      &schemas.ErrorField{Message: fmt.Sprintf("failed to marshal refresh payload: %v", err)},
		}
	}

	req := fasthttp.AcquireRequest()
	resp := fasthttp.AcquireResponse()
	defer fasthttp.ReleaseRequest(req)
	defer fasthttp.ReleaseResponse(resp)

	req.SetRequestURI(reqURL)
	req.Header.SetMethod(fasthttp.MethodPost)
	req.Header.SetContentType("application/json")
	req.Header.Set("Accept", "application/json")
	if lastToken != "" {
		req.Header.Set("Authorization", "Bearer "+lastToken)
	} else {
		// If lastToken is empty, check ~/.traycer/cli/credentials
		if creds, err := ReadSavedCredentials(); err == nil && creds != nil && creds.Token != "" {
			req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(creds.Token))
		}
	}
	req.SetBody(body)

	if err := client.Do(req, resp); err != nil {
		return "", "", &schemas.BifrostError{
			StatusCode: &[]int{fasthttp.StatusBadGateway}[0],
			Error:      &schemas.ErrorField{Message: fmt.Sprintf("failed to reach Traycer token refresh endpoint: %v", err)},
		}
	}

	if resp.StatusCode() != fasthttp.StatusOK {
		return "", "", parseTraycerErrorWithMetadata(resp, schemas.RequestType("token_refresh"), "")
	}

	var rotResp TraycerRefreshResponse
	if err := sonic.Unmarshal(resp.Body(), &rotResp); err != nil {
		return "", "", &schemas.BifrostError{
			StatusCode: &[]int{fasthttp.StatusBadGateway}[0],
			Error:      &schemas.ErrorField{Message: fmt.Sprintf("failed to parse token refresh response: %v", err)},
		}
	}

	return rotResp.Token, rotResp.RefreshToken, nil
}

// ValidateUserToken validates an access token by querying GET /api/v3/user.
func ValidateUserToken(ctx context.Context, client *fasthttp.Client, token, authnBase string) (*TraycerUserIdentity, error) {
	if client == nil {
		client = DeviceFlowClient()
	}
	if authnBase == "" {
		authnBase = DefaultAuthnBaseURL
	}
	authnBase = strings.TrimRight(authnBase, "/")

	reqURL := authnBase + "/api/v3/user"

	req := fasthttp.AcquireRequest()
	resp := fasthttp.AcquireResponse()
	defer fasthttp.ReleaseRequest(req)
	defer fasthttp.ReleaseResponse(resp)

	req.SetRequestURI(reqURL)
	req.Header.SetMethod(fasthttp.MethodGet)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")

	if err := client.Do(req, resp); err != nil {
		return nil, err
	}

	if resp.StatusCode() != http.StatusOK {
		return nil, fmt.Errorf("user validation failed with status %d", resp.StatusCode())
	}

	var userResp TraycerUserResponse
	if err := sonic.Unmarshal(resp.Body(), &userResp); err != nil {
		return nil, err
	}

	return &userResp.User, nil
}
