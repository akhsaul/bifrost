package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/maximhq/bifrost/core/providers/codebuddy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/valyala/fasthttp"
)

func TestCodeBuddyOAuth_PollMissingState(t *testing.T) {
	h := &ProviderHandler{}
	ctx := &fasthttp.RequestCtx{}
	ctx.Request.Header.SetMethod(fasthttp.MethodPost)
	ctx.Request.SetBody([]byte(`{}`))

	h.pollCodeBuddyOAuthToken(ctx)

	assert.Equal(t, fasthttp.StatusBadRequest, ctx.Response.StatusCode())
}

func TestCodeBuddyOAuth_PollInvalidJSON(t *testing.T) {
	h := &ProviderHandler{}
	ctx := &fasthttp.RequestCtx{}
	ctx.Request.Header.SetMethod(fasthttp.MethodPost)
	ctx.Request.SetBody([]byte(`not-json`))

	h.pollCodeBuddyOAuthToken(ctx)

	assert.Equal(t, fasthttp.StatusBadRequest, ctx.Response.StatusCode())
}

func TestCodeBuddyOAuth_MockServerFlow(t *testing.T) {
	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case codebuddy.AuthStatePath:
			_ = json.NewEncoder(w).Encode(codebuddy.CodeBuddyOAuthStateResponse{
				Code: 0,
				Data: struct {
					State   string `json:"state"`
					AuthURL string `json:"authUrl"`
				}{
					State:   "test-state-abc",
					AuthURL: "https://mock.codebuddy.ai/auth?state=test-state-abc",
				},
			})
		case codebuddy.AuthTokenPath:
			_ = json.NewEncoder(w).Encode(codebuddy.CodeBuddyOAuthTokenResponse{
				Code: 0,
				Data: &codebuddy.CodeBuddyTokenData{
					AccessToken:  "mock-access-token",
					RefreshToken: "mock-refresh-token",
					ExpiresIn:    3600,
				},
			})
		case codebuddy.AccountPath:
			_ = json.NewEncoder(w).Encode(codebuddy.CodeBuddyAccountResponse{
				Code: 0,
				Data: struct {
					UID      string `json:"uid"`
					Nickname string `json:"nickname"`
					UIN      string `json:"uin"`
					Type     string `json:"type"`
				}{
					UID:      "mock-user-123",
					Nickname: "buddy_user",
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockServer.Close()

	// Direct test of codebuddy oauth functions with mock server
	client := &fasthttp.Client{}
	bgCtx := context.Background()
	stateResp, bErr := codebuddy.StartOAuthFlow(bgCtx, client, mockServer.URL)
	require.Nil(t, bErr)
	assert.Equal(t, "test-state-abc", stateResp.State)
	assert.Equal(t, "https://mock.codebuddy.ai/auth?state=test-state-abc", stateResp.AuthURL)

	pollResp, bErr := codebuddy.PollOAuthToken(bgCtx, client, "test-state-abc", mockServer.URL)
	require.Nil(t, bErr)
	assert.Equal(t, "mock-access-token", pollResp.AccessToken)
	assert.Equal(t, "mock-refresh-token", pollResp.RefreshToken)
	assert.Equal(t, "mock-user-123", pollResp.UserID)
	assert.Equal(t, "buddy_user", pollResp.Email)
}
