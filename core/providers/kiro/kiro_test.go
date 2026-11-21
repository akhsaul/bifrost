package kiro

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream"
	"github.com/bytedance/sonic"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type testLogger struct{}

func (testLogger) Debug(string, ...any)                   {}
func (testLogger) Info(string, ...any)                    {}
func (testLogger) Warn(string, ...any)                    {}
func (testLogger) Error(string, ...any)                   {}
func (testLogger) Fatal(string, ...any)                   {}
func (testLogger) SetLevel(schemas.LogLevel)              {}
func (testLogger) SetOutputType(schemas.LoggerOutputType) {}
func (testLogger) LogHTTPRequest(schemas.LogLevel, string) schemas.LogEventBuilder {
	return schemas.NoopLogEvent
}

func encodeEventStreamFrame(t *testing.T, msgType, eventOrErrType string, payload interface{}) []byte {
	t.Helper()
	raw, err := sonic.Marshal(payload)
	require.NoError(t, err)

	var headers eventstream.Headers
	headers.Set(":message-type", eventstream.StringValue(msgType))
	if msgType == "exception" {
		headers.Set(":exception-type", eventstream.StringValue(eventOrErrType))
	} else {
		headers.Set(":event-type", eventstream.StringValue(eventOrErrType))
	}
	headers.Set(":content-type", eventstream.StringValue("application/json"))

	var buf bytes.Buffer
	enc := eventstream.NewEncoder()
	require.NoError(t, enc.Encode(&buf, eventstream.Message{
		Headers: headers,
		Payload: raw,
	}))
	return buf.Bytes()
}

func TestStartOAuthFlowAndPollCallback(t *testing.T) {
	var tokenCalls atomic.Int32
	authSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth/token":
			tokenCalls.Add(1)
			assert.Equal(t, DefaultAuthUserAgent, r.Header.Get("User-Agent"))
			var req KiroOAuthTokenRequest
			require.NoError(t, sonic.ConfigDefault.NewDecoder(r.Body).Decode(&req))
			assert.Equal(t, "auth-code-123", req.Code)
			assert.NotEmpty(t, req.CodeVerifier)
			assert.Contains(t, req.RedirectURI, "login_option=github")
			w.Header().Set("Content-Type", "application/json")
			_ = sonic.ConfigDefault.NewEncoder(w).Encode(KiroOAuthTokenResponse{
				AccessToken:  "aoa-access-1",
				RefreshToken: "aor-refresh-1",
				ExpiresIn:    3600,
				ProfileARN:   "arn:aws:codewhisperer:us-east-1:123456789012:profile/test",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer authSrv.Close()

	mgmtSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" && r.Header.Get("X-Amz-Target") == TargetGetUsageLimits {
			assert.Equal(t, "true", r.URL.Query().Get("isEmailRequired"))
			assert.Equal(t, "Bearer aoa-access-1", r.Header.Get("Authorization"))
			w.Header().Set("Content-Type", "application/json")
			_ = sonic.ConfigDefault.NewEncoder(w).Encode(KiroGetUsageLimitsResponse{
				UserInfo: &struct {
					UserID string `json:"userId"`
					Email  string `json:"email,omitempty"`
				}{
					UserID: "usr-kiro-1",
					Email:  "dev@example.com",
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer mgmtSrv.Close()

	challenge, bErr := StartOAuthFlow(context.Background(), "", authSrv.URL, mgmtSrv.URL, "")
	require.Nil(t, bErr)
	require.NotNil(t, challenge)
	assert.Contains(t, challenge.AuthURL, "code_challenge_method=S256")
	assert.Contains(t, challenge.AuthURL, "redirect_from=kirocli")
	assert.Contains(t, challenge.RedirectURI, "http://localhost:")
	assert.True(t, strings.HasSuffix(challenge.RedirectURI, oauthCallbackPath))
	// Ensure the portal redirect_uri parameter has NO /oauth/callback to avoid Cognito duplicate path mismatch.
	assert.NotContains(t, challenge.AuthURL, "oauth%2Fcallback")
	assert.NotContains(t, challenge.AuthURL, "oauth/callback")

	// Verify custom redirect URI handling strips callback from portal AuthURL and retains it on RedirectURI.
	customChallenge, customErr := StartOAuthFlow(context.Background(), "", authSrv.URL, mgmtSrv.URL, "http://localhost:9999/oauth/callback")
	require.Nil(t, customErr)
	require.NotNil(t, customChallenge)
	assert.Contains(t, customChallenge.AuthURL, "redirect_uri=http%3A%2F%2Flocalhost%3A9999&")
	assert.Equal(t, "http://localhost:9999/oauth/callback", customChallenge.RedirectURI)

	// Simulate browser redirect back to the loopback listener.
	cbURL := challenge.RedirectURI + "?code=auth-code-123&state=" + url.QueryEscape(challenge.State) + "&login_option=github"
	resp, err := http.Get(cbURL)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	res, pollErr := PollOAuthFlow(context.Background(), challenge.State)
	require.Nil(t, pollErr)
	require.NotNil(t, res)
	assert.Equal(t, oauthPollSuccess, res.Status)
	assert.Equal(t, "aoa-access-1", res.AccessToken)
	assert.Equal(t, "aor-refresh-1", res.RefreshToken)
	assert.Equal(t, "arn:aws:codewhisperer:us-east-1:123456789012:profile/test", res.ProfileARN)
	assert.Equal(t, "usr-kiro-1", res.UserID)
	assert.Equal(t, "dev@example.com", res.Email)
	assert.Equal(t, int32(1), tokenCalls.Load())
}

func TestRefreshTokenRotationAndPersistence(t *testing.T) {
	var refreshCalls atomic.Int32
	authSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/refreshToken" {
			refreshCalls.Add(1)
			var req KiroRefreshTokenRequest
			require.NoError(t, sonic.ConfigDefault.NewDecoder(r.Body).Decode(&req))
			assert.Equal(t, "initial-refresh", req.RefreshToken)
			w.Header().Set("Content-Type", "application/json")
			_ = sonic.ConfigDefault.NewEncoder(w).Encode(KiroOAuthTokenResponse{
				AccessToken:  "fresh-access-2",
				RefreshToken: "rotated-refresh-2",
				ExpiresIn:    3600,
				ProfileARN:   "arn:aws:codewhisperer:us-east-1:123456789012:profile/rotated",
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer authSrv.Close()

	t.Setenv("KIRO_AUTH_BASE_URL", authSrv.URL)

	var persistedRefresh atomic.Value
	var persistedAccess atomic.Value
	doneCh := make(chan struct{}, 1)

	provider, err := NewKiroProvider(&schemas.ProviderConfig{
		NetworkConfig: schemas.DefaultNetworkConfig,
		KeyCredentialUpdater: func(_ context.Context, _ schemas.ModelProvider, keyID string, update schemas.KeyCredentialUpdate) error {
			assert.Equal(t, "key-1", keyID)
			persistedRefresh.Store(update.RefreshToken)
			persistedAccess.Store(update.AccessToken)
			select {
			case doneCh <- struct{}{}:
			default:
			}
			return nil
		},
	}, testLogger{})
	require.NoError(t, err)

	key := schemas.Key{
		ID: "key-1",
		KiroKeyConfig: &schemas.KiroKeyConfig{
			RefreshToken: *schemas.NewSecretVar("initial-refresh"),
		},
	}

	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	entry, bErr := provider.resolveCredentials(ctx, key)
	require.Nil(t, bErr)
	require.NotNil(t, entry)
	assert.Equal(t, "fresh-access-2", entry.AccessToken)
	assert.Equal(t, "arn:aws:codewhisperer:us-east-1:123456789012:profile/rotated", entry.ProfileARN)
	assert.Equal(t, int32(1), refreshCalls.Load())

	select {
	case <-doneCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for KeyCredentialUpdater")
	}
	assert.Equal(t, "rotated-refresh-2", persistedRefresh.Load())
	assert.Equal(t, "fresh-access-2", persistedAccess.Load())

	// Second lookup hits tokencache without another HTTP refresh.
	entry2, bErr2 := provider.resolveCredentials(ctx, key)
	require.Nil(t, bErr2)
	assert.Equal(t, "fresh-access-2", entry2.AccessToken)
	assert.Equal(t, int32(1), refreshCalls.Load())
}

func TestToKiroChatRequest(t *testing.T) {
	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	req := &schemas.BifrostChatRequest{
		Provider: schemas.Kiro,
		Model:    "claude-sonnet-4.5",
		Input: []schemas.ChatMessage{
			{
				Role:    schemas.ChatMessageRoleSystem,
				Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("Be concise.")},
			},
			{
				Role:    schemas.ChatMessageRoleUser,
				Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("Check weather in Jakarta")},
			},
			{
				Role: schemas.ChatMessageRoleAssistant,
				ChatAssistantMessage: &schemas.ChatAssistantMessage{
					ToolCalls: []schemas.ChatAssistantMessageToolCall{
						{
							ID: schemas.Ptr("call_1"),
							Function: schemas.ChatAssistantMessageToolCallFunction{
								Name:      schemas.Ptr("get_weather"),
								Arguments: `{"city":"Jakarta"}`,
							},
						},
					},
				},
			},
			{
				Role:    schemas.ChatMessageRoleTool,
				Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr(`{"temp":31}`)},
				ChatToolMessage: &schemas.ChatToolMessage{
					ToolCallID: schemas.Ptr("call_1"),
				},
			},
		},
		Params: &schemas.ChatParameters{
			Tools: []schemas.ChatTool{
				{
					Type: schemas.ChatToolTypeFunction,
					Function: &schemas.ChatToolFunction{
						Name:        "get_weather",
						Description: schemas.Ptr("Get weather"),
					},
				},
			},
		},
	}

	kiroReq, err := ToKiroChatRequest(ctx, req, "arn:aws:codewhisperer:us-east-1:123:profile/p1")
	require.NoError(t, err)
	assert.Equal(t, "arn:aws:codewhisperer:us-east-1:123:profile/p1", kiroReq.ProfileARN)
	// Approach B synthetic turn: history has synthetic user (0), synthetic assistant (1),
	// followed by user "Check weather in Jakarta" (2), and assistant tool call (3).
	require.Len(t, kiroReq.ConversationState.History, 4)
	require.NotNil(t, kiroReq.ConversationState.History[0].UserInputMessage)
	assert.Equal(t, "Be concise.", kiroReq.ConversationState.History[0].UserInputMessage.Content)
	require.NotNil(t, kiroReq.ConversationState.History[1].AssistantResponseMessage)
	assert.Equal(t, DefaultSyntheticAssistantResponse, kiroReq.ConversationState.History[1].AssistantResponseMessage.Content)

	require.NotNil(t, kiroReq.ConversationState.History[2].UserInputMessage)
	assert.Equal(t, "Check weather in Jakarta", kiroReq.ConversationState.History[2].UserInputMessage.Content)
	require.NotNil(t, kiroReq.ConversationState.History[3].AssistantResponseMessage)
	require.Len(t, kiroReq.ConversationState.History[3].AssistantResponseMessage.ToolUses, 1)
	assert.Equal(t, "get_weather", kiroReq.ConversationState.History[3].AssistantResponseMessage.ToolUses[0].Name)

	// Test default system prompt when client sends no system prompt
	reqNoSystem := &schemas.BifrostChatRequest{
		Provider: schemas.Kiro,
		Model:    "claude-sonnet-4.5",
		Input: []schemas.ChatMessage{
			{
				Role:    schemas.ChatMessageRoleUser,
				Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("Hello")},
			},
		},
	}
	kiroReqNoSys, err := ToKiroChatRequest(ctx, reqNoSystem, "")
	require.NoError(t, err)
	require.Len(t, kiroReqNoSys.ConversationState.History, 2)
	assert.Equal(t, DefaultSystemPrompt, kiroReqNoSys.ConversationState.History[0].UserInputMessage.Content)
	assert.Equal(t, DefaultSyntheticAssistantResponse, kiroReqNoSys.ConversationState.History[1].AssistantResponseMessage.Content)
	assert.Equal(t, "Hello", kiroReqNoSys.ConversationState.CurrentMessage.UserInputMessage.Content)

	// CurrentMessage should hold the pending tool result.
	cur := kiroReq.ConversationState.CurrentMessage.UserInputMessage
	require.NotNil(t, cur)
	require.NotNil(t, cur.UserInputMessageContext)
	require.Len(t, cur.UserInputMessageContext.ToolResults, 1)
	assert.Equal(t, "call_1", cur.UserInputMessageContext.ToolResults[0].ToolUseID)
	require.Len(t, cur.UserInputMessageContext.Tools, 1)
	assert.Equal(t, "get_weather", cur.UserInputMessageContext.Tools[0].ToolSpecification.Name)
}

func TestChatCompletionStreamAndUnaryAnd401Retry(t *testing.T) {
	var authCalls atomic.Int32
	authSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/refreshToken" {
			authCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = sonic.ConfigDefault.NewEncoder(w).Encode(KiroOAuthTokenResponse{
				AccessToken:  "refreshed-access",
				RefreshToken: "refreshed-refresh",
				ExpiresIn:    3600,
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer authSrv.Close()

	var runtimeCalls atomic.Int32
	runtimeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/", r.URL.Path)
		assert.Equal(t, TargetGenerateAssistantResponse, r.Header.Get("X-Amz-Target"))
		callNum := runtimeCalls.Add(1)
		if callNum == 1 {
			// First call with stale initial token returns 401 so provider invalidates & retries.
			assert.Equal(t, "Bearer stale-access", r.Header.Get("Authorization"))
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"expired token"}`))
			return
		}
		assert.Equal(t, "Bearer refreshed-access", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		_, _ = w.Write(encodeEventStreamFrame(t, "event", "reasoningContentEvent", map[string]interface{}{
			"text": "thinking...",
		}))
		_, _ = w.Write(encodeEventStreamFrame(t, "event", "assistantResponseEvent", map[string]interface{}{
			"content": "Hello ",
		}))
		_, _ = w.Write(encodeEventStreamFrame(t, "event", "assistantResponseEvent", map[string]interface{}{
			"content": "Kiro!",
		}))
		_, _ = w.Write(encodeEventStreamFrame(t, "event", "contextUsageEvent", map[string]interface{}{
			"contextUsagePercentage": 12.5,
		}))
	}))
	defer runtimeSrv.Close()

	t.Setenv("KIRO_AUTH_BASE_URL", authSrv.URL)

	provider, err := NewKiroProvider(&schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{
			BaseURL:                        runtimeSrv.URL,
			DefaultRequestTimeoutInSeconds: 10,
			MaxConnsPerHost:                10,
		},
	}, testLogger{})
	require.NoError(t, err)

	key := schemas.Key{
		ID: "key-retry",
		KiroKeyConfig: &schemas.KiroKeyConfig{
			AccessToken:  *schemas.NewSecretVar("stale-access"),
			RefreshToken: *schemas.NewSecretVar("refresh-1"),
		},
	}

	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	resp, bErr := provider.ChatCompletion(ctx, key, &schemas.BifrostChatRequest{
		Provider: schemas.Kiro,
		Model:    "claude-sonnet-4.5",
		Input: []schemas.ChatMessage{
			{
				Role:    schemas.ChatMessageRoleUser,
				Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("Hi")},
			},
		},
	})
	require.Nil(t, bErr)
	require.NotNil(t, resp)
	require.Len(t, resp.Choices, 1)
	require.NotNil(t, resp.Choices[0].Message)
	require.NotNil(t, resp.Choices[0].Message.Content)
	require.NotNil(t, resp.Choices[0].Message.Content.ContentStr)
	assert.Equal(t, "Hello Kiro!", *resp.Choices[0].Message.Content.ContentStr)
	assert.Equal(t, int32(2), runtimeCalls.Load())
	assert.Equal(t, int32(1), authCalls.Load())
}

func TestListModels(t *testing.T) {
	mgmtSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/", r.URL.Path)
		assert.Equal(t, TargetListAvailableModels, r.Header.Get("X-Amz-Target"))
		w.Header().Set("Content-Type", "application/x-amz-json-1.0")
		_ = sonic.ConfigDefault.NewEncoder(w).Encode(KiroListModelsResponse{
			Models: []KiroModelInfo{
				{
					ModelID:     "claude-sonnet-4.5",
					ModelName:   "Claude Sonnet 4.5",
					Description: "Sonnet 4.5",
					TokenLimits: &KiroTokenLimits{MaxInputTokens: 200000, MaxOutputTokens: 64000},
				},
			},
		})
	}))
	defer mgmtSrv.Close()

	t.Setenv("KIRO_MANAGEMENT_BASE_URL", mgmtSrv.URL)

	provider, err := NewKiroProvider(&schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{
			DefaultRequestTimeoutInSeconds: 10,
			MaxConnsPerHost:                10,
		},
	}, testLogger{})
	require.NoError(t, err)

	key := schemas.Key{
		ID:     "key-models",
		Value:  *schemas.NewSecretVar("static-access-token"),
		Models: schemas.WhiteList{"*"},
	}
	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	res, bErr := provider.ListModels(ctx, []schemas.Key{key}, &schemas.BifrostListModelsRequest{Provider: schemas.Kiro})
	require.Nil(t, bErr)
	require.NotNil(t, res)
	require.Len(t, res.Data, 1)
	assert.True(t, strings.HasSuffix(res.Data[0].ID, "claude-sonnet-4.5"))
	require.Len(t, res.KeyStatuses, 1)
	assert.Equal(t, "key-models", res.KeyStatuses[0].KeyID)
	assert.Equal(t, schemas.KeyStatusSuccess, res.KeyStatuses[0].Status)
	assert.Equal(t, schemas.Kiro, res.KeyStatuses[0].Provider)

	// Test failure KeyStatuses reporting
	badKey := schemas.Key{
		ID: "bad-key",
	}
	_, badErr := provider.ListModels(ctx, []schemas.Key{badKey}, &schemas.BifrostListModelsRequest{Provider: schemas.Kiro})
	require.NotNil(t, badErr)
	require.Len(t, badErr.ExtraFields.KeyStatuses, 1)
	assert.Equal(t, "bad-key", badErr.ExtraFields.KeyStatuses[0].KeyID)
	assert.Equal(t, schemas.KeyStatusListModelsFailed, badErr.ExtraFields.KeyStatuses[0].Status)
}

func BenchmarkToKiroChatRequest(b *testing.B) {
	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	req := &schemas.BifrostChatRequest{
		Provider: schemas.Kiro,
		Model:    "claude-sonnet-4.5",
		Input: []schemas.ChatMessage{
			{
				Role:    schemas.ChatMessageRoleSystem,
				Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("You are helpful.")},
			},
			{
				Role:    schemas.ChatMessageRoleUser,
				Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("Explain Go channels.")},
			},
		},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := ToKiroChatRequest(ctx, req, DefaultProfileARN)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkKiroResolveCredentials(b *testing.B) {
	provider, err := NewKiroProvider(&schemas.ProviderConfig{
		NetworkConfig: schemas.DefaultNetworkConfig,
	}, testLogger{})
	if err != nil {
		b.Fatal(err)
	}
	key := schemas.Key{
		ID: "bench-key",
		KiroKeyConfig: &schemas.KiroKeyConfig{
			AccessToken:  *schemas.NewSecretVar("cached-access"),
			RefreshToken: *schemas.NewSecretVar("cached-refresh"),
			ProfileARN:   *schemas.NewSecretVar(DefaultProfileARN),
		},
	}
	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	// Warm the tokencache.
	if _, bErr := provider.resolveCredentials(ctx, key); bErr != nil {
		b.Fatal(bErr)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, bErr := provider.resolveCredentials(ctx, key); bErr != nil {
			b.Fatal(bErr)
		}
	}
}
