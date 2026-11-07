package codebuddy

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/bytedance/sonic"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/valyala/fasthttp"
)

const oauthHTTPTimeout = 15 * time.Second

// resolveBaseURL returns the configured base URL, defaulting to production.
func resolveBaseURL(baseURL string) string {
	if s := strings.TrimSpace(baseURL); s != "" {
		return strings.TrimRight(s, "/")
	}
	return DefaultBaseURL
}

// StartOAuthFlow initiates a CodeBuddy CLI OAuth flow and returns the challenge.
func StartOAuthFlow(
	ctx context.Context,
	client *fasthttp.Client,
	customBaseURL string,
) (*CodeBuddyOAuthChallenge, *schemas.BifrostError) {
	baseURL := resolveBaseURL(customBaseURL)
	url := baseURL + AuthStatePath + "?platform=CLI"

	req := fasthttp.AcquireRequest()
	resp := fasthttp.AcquireResponse()
	defer fasthttp.ReleaseRequest(req)
	defer fasthttp.ReleaseResponse(resp)

	req.Header.SetMethod(fasthttp.MethodPost)
	req.SetRequestURI(url)
	req.Header.Set("User-Agent", DefaultUserAgent)
	req.Header.Set("x-domain", DefaultDomain)
	req.Header.Set("x-product", DefaultProduct)
	req.Header.Set("x-request-id", GenerateUUID())
	req.Header.Set("x-requested-with", "XMLHttpRequest")
	req.Header.Set("x-no-authorization", "true")
	req.Header.Set("x-no-department-info", "true")
	req.Header.Set("x-no-enterprise-id", "true")
	req.Header.Set("x-no-user-id", "true")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.SetBody([]byte("{}"))

	var err error
	if client != nil {
		err = client.DoTimeout(req, resp, oauthHTTPTimeout)
	} else {
		err = fasthttp.DoTimeout(req, resp, oauthHTTPTimeout)
	}
	if err != nil {
		return nil, &schemas.BifrostError{
			StatusCode: schemas.Ptr(http.StatusBadGateway),
			Error: &schemas.ErrorField{
				Message: fmt.Sprintf("codebuddy: failed to initiate oauth state: %v", err),
			},
		}
	}

	if resp.StatusCode() != http.StatusOK {
		bErr := parseCodeBuddyError(resp)
		bErr.StatusCode = schemas.Ptr(resp.StatusCode())
		return nil, bErr
	}

	var stateResp CodeBuddyOAuthStateResponse
	if err := sonic.Unmarshal(resp.Body(), &stateResp); err != nil {
		return nil, &schemas.BifrostError{
			StatusCode: schemas.Ptr(http.StatusBadGateway),
			Error: &schemas.ErrorField{
				Message: fmt.Sprintf("codebuddy: failed to parse oauth state response: %v", err),
			},
		}
	}

	if stateResp.Code != CodeBuddyCodeSuccess || strings.TrimSpace(stateResp.Data.State) == "" {
		msg := stateResp.Msg
		if msg == "" {
			msg = "failed to obtain OAuth state"
		}
		return nil, &schemas.BifrostError{
			StatusCode: schemas.Ptr(http.StatusBadRequest),
			Error: &schemas.ErrorField{
				Message: fmt.Sprintf("codebuddy: %s (code %d)", msg, stateResp.Code),
			},
		}
	}

	return &CodeBuddyOAuthChallenge{
		State:   stateResp.Data.State,
		AuthURL: stateResp.Data.AuthURL,
	}, nil
}

// PollOAuthToken performs one token poll attempt for the given state.
func PollOAuthToken(
	ctx context.Context,
	client *fasthttp.Client,
	state string,
	customBaseURL string,
) (*CodeBuddyOAuthPollResult, *schemas.BifrostError) {
	if strings.TrimSpace(state) == "" {
		return nil, &schemas.BifrostError{
			StatusCode: schemas.Ptr(http.StatusBadRequest),
			Error: &schemas.ErrorField{
				Message: "codebuddy: state is required for token poll",
			},
		}
	}

	baseURL := resolveBaseURL(customBaseURL)
	url := fmt.Sprintf("%s%s?state=%s", baseURL, AuthTokenPath, state)

	req := fasthttp.AcquireRequest()
	resp := fasthttp.AcquireResponse()
	defer fasthttp.ReleaseRequest(req)
	defer fasthttp.ReleaseResponse(resp)

	req.Header.SetMethod(fasthttp.MethodGet)
	req.SetRequestURI(url)
	req.Header.Set("User-Agent", DefaultUserAgent)
	req.Header.Set("x-domain", DefaultDomain)
	req.Header.Set("x-product", DefaultProduct)
	req.Header.Set("x-request-id", GenerateUUID())
	req.Header.Set("x-requested-with", "XMLHttpRequest")
	req.Header.Set("x-no-authorization", "true")
	req.Header.Set("x-no-department-info", "true")
	req.Header.Set("x-no-enterprise-id", "true")
	req.Header.Set("x-no-user-id", "true")
	req.Header.Set("Accept", "application/json, text/plain, */*")

	var err error
	if client != nil {
		err = client.DoTimeout(req, resp, oauthHTTPTimeout)
	} else {
		err = fasthttp.DoTimeout(req, resp, oauthHTTPTimeout)
	}
	if err != nil {
		return nil, &schemas.BifrostError{
			StatusCode: schemas.Ptr(http.StatusBadGateway),
			Error: &schemas.ErrorField{
				Message: fmt.Sprintf("codebuddy: token poll request failed: %v", err),
			},
		}
	}

	if resp.StatusCode() != http.StatusOK {
		bErr := parseCodeBuddyError(resp)
		bErr.StatusCode = schemas.Ptr(resp.StatusCode())
		return nil, bErr
	}

	var tokenResp CodeBuddyOAuthTokenResponse
	if err := sonic.Unmarshal(resp.Body(), &tokenResp); err != nil {
		return nil, &schemas.BifrostError{
			StatusCode: schemas.Ptr(http.StatusBadGateway),
			Error: &schemas.ErrorField{
				Message: fmt.Sprintf("codebuddy: failed to decode token poll response: %v", err),
			},
		}
	}

	// Status 1: Login pending (still waiting for operator approval in browser)
	if tokenResp.Code == CodeBuddyCodeLoginPending || strings.Contains(strings.ToLower(tokenResp.Msg), "login ing") {
		return &CodeBuddyOAuthPollResult{
			Status:  PollStatusPending,
			Message: "login pending",
		}, nil
	}

	// Status 2: Success
	if tokenResp.Code == CodeBuddyCodeSuccess && tokenResp.Data != nil && tokenResp.Data.AccessToken != "" {
		accessToken := tokenResp.Data.AccessToken
		refreshToken := tokenResp.Data.RefreshToken

		// Resolve account info (uid + nickname/email)
		uid := ""
		email := ""
		accountResp, accErr := FetchAccountProfile(ctx, client, state, accessToken, baseURL)
		if accErr == nil && accountResp != nil && accountResp.Data.UID != "" {
			uid = accountResp.Data.UID
			email = accountResp.Data.Nickname
		}
		if uid == "" {
			uid = extractSubFromJWT(accessToken)
		}
		if uid == "" && refreshToken != "" {
			uid = extractSubFromJWT(refreshToken)
		}
		if email == "" {
			email = extractEmailFromJWT(accessToken)
		}

		return &CodeBuddyOAuthPollResult{
			Status:       PollStatusSuccess,
			AccessToken:  accessToken,
			RefreshToken: refreshToken,
			UserID:       uid,
			Email:        email,
		}, nil
	}

	// Status 3: Error / Expired
	status := PollStatusError
	if strings.Contains(strings.ToLower(tokenResp.Msg), "expire") {
		status = PollStatusExpired
	}
	return &CodeBuddyOAuthPollResult{
		Status:  status,
		Message: tokenResp.Msg,
	}, nil
}

// FetchAccountProfile retrieves user account metadata via GET /v2/plugin/login/account?state=<state>.
func FetchAccountProfile(
	ctx context.Context,
	client *fasthttp.Client,
	state string,
	accessToken string,
	baseURL string,
) (*CodeBuddyAccountResponse, error) {
	url := fmt.Sprintf("%s%s?state=%s", baseURL, AccountPath, state)

	req := fasthttp.AcquireRequest()
	resp := fasthttp.AcquireResponse()
	defer fasthttp.ReleaseRequest(req)
	defer fasthttp.ReleaseResponse(resp)

	req.Header.SetMethod(fasthttp.MethodGet)
	req.SetRequestURI(url)
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(accessToken))
	req.Header.Set("User-Agent", DefaultUserAgent)
	req.Header.Set("x-domain", DefaultDomain)
	req.Header.Set("x-product", DefaultProduct)
	req.Header.Set("x-request-id", GenerateUUID())
	req.Header.Set("x-requested-with", "XMLHttpRequest")
	req.Header.Set("Accept", "application/json, text/plain, */*")

	var err error
	if client != nil {
		err = client.DoTimeout(req, resp, oauthHTTPTimeout)
	} else {
		err = fasthttp.DoTimeout(req, resp, oauthHTTPTimeout)
	}
	if err != nil {
		return nil, err
	}

	if resp.StatusCode() != http.StatusOK {
		return nil, fmt.Errorf("account profile request failed with status %d", resp.StatusCode())
	}

	var accountResp CodeBuddyAccountResponse
	if err := sonic.Unmarshal(resp.Body(), &accountResp); err != nil {
		return nil, err
	}
	return &accountResp, nil
}
